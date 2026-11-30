package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// testOpenAIGatewayAccountConnection shares the gateway's protocol policy while
// retaining account-test admission and SSE output. Forward does not acquire a
// second account request slot or run the user handler's billing path.
func (s *AccountTestService) testOpenAIGatewayAccountConnection(c *gin.Context, account *Account, model string, body []byte, requireWS bool) error {
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	if s.openaiGatewayService == nil {
		return s.sendErrorAndEnd(c, "OpenAI gateway test service is unavailable")
	}
	s.sendEvent(c, TestEvent{Type: "test_start", Model: model})

	probe := httptest.NewRecorder()
	probeCtx, _ := gin.CreateTestContext(probe)
	probeContext, firefoxDispatch := observeOpenAIFirefoxDispatch(c.Request.Context())
	probeCtx.Request = c.Request.Clone(probeContext)
	probeCtx.Request.Method = http.MethodPost
	probeCtx.Request.URL = &url.URL{Path: "/v1/responses"}
	probeCtx.Request.RequestURI = "/v1/responses"
	probeCtx.Request.Body = io.NopCloser(bytes.NewReader(body))
	probeCtx.Request.ContentLength = int64(len(body))
	if probeCtx.Request.Header == nil {
		probeCtx.Request.Header = make(http.Header)
	}
	probeCtx.Request.Header.Set("Content-Type", "application/json")
	SetOpenAIClientTransport(probeCtx, OpenAIClientTransportHTTP)
	if requireWS || account.IsOpenAIOAuthFirefoxUTLSEnabled() {
		// A manual protocol probe must not join or preempt a live user session,
		// even when the administrator's request happens to carry Codex headers.
		session := "account-test-" + uuid.NewString()
		probeCtx.Request.Header.Set("Session-Id", session)
		probeCtx.Request.Header.Set("session_id", session)
		probeCtx.Request.Header.Set(openAIWSThreadIDHeader, session)
		probeCtx.Request.Header.Del(openAIWSTurnMetadataHeader)
		probeCtx.Request.Header.Del("x-codex-turn-state")
		probeCtx.Request.Header.Del(openAIWSWindowIDHeader)
	} else if scope, _ := resolveOpenAIWSExecutionScope(probeCtx, body, 0); scope == "" {
		// Preserve explicit identities used by existing BPS load-test sessions.
		probeCtx.Request.Header.Set("Session-Id", "account-test-"+uuid.NewString())
	}
	result, err := s.openaiGatewayService.Forward(probeCtx.Request.Context(), probeCtx, account, body)
	recordPelicanTestSSE(c.Request.Context(), "openai", model, probe.Body.Bytes())
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	if result == nil || result.ClientDisconnect {
		return s.sendErrorAndEnd(c, "OpenAI gateway test response was interrupted")
	}
	if requireWS && !result.OpenAIWSMode {
		return s.sendErrorAndEnd(c, "Official OAuth account test did not use the required WebSocket v2 upstream")
	}
	if account.IsOpenAIOAuthFirefoxUTLSEnabled() && !parseNativeAttributionResponse(probe.Body.String()).Complete {
		return s.sendErrorAndEnd(c, "Firefox120 upstream stream did not complete")
	}
	if account.IsOpenAIOAuthFirefoxUTLSEnabled() && (result.OpenAIWSMode || !firefoxDispatch.used.Load()) {
		return s.sendErrorAndEnd(c, "Official OAuth account test did not use the required Firefox120 HTTP/SSE upstream")
	}
	// Validate terminal status before adapting the response: response.done is
	// also a terminal event for failed or incomplete upstream responses.
	hasText, streamErr := accountTestGatewayStreamResult(probe.Body.Bytes())
	if streamErr != nil {
		return s.sendErrorAndEnd(c, streamErr.Error())
	}
	if !hasText {
		return s.sendErrorAndEnd(c, "OpenAI gateway returned empty output")
	}
	if result.OpenAIWSMode {
		s.sendEvent(c, TestEvent{Type: "status", Code: "upstream_protocol", Text: "上游协议：WebSocket v2", Data: map[string]any{
			"transport": "responses_websocket_v2", "reason": probeCtx.GetString("openai_ws_transport_reason"), "endpoint": result.UpstreamEndpoint,
		}})
	}
	if account.IsOpenAIOAuthFirefoxUTLSEnabled() {
		s.sendEvent(c, TestEvent{Type: "status", Code: "upstream_protocol", Text: "上游协议：Firefox120 uTLS · HTTP/SSE（HTTP/1.1）", Data: map[string]any{
			"transport": "firefox120_http_sse", "tls_profile": "firefox120", "alpn": "http/1.1", "endpoint": result.UpstreamEndpoint,
		}})
	}
	// The shared adapter handles final-only text without duplicating deltas.

	// Buffered usage was captured before error handling, including failed attempts.
	// Prevent the successful stream adapter from recording the same attempt twice.
	originalRequest := c.Request
	if pelicanUsageFromContext(c.Request.Context()) != nil {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), pelicanTestUsageKey{}, (*pelicanTestUsageCollector)(nil)))
		defer func() { c.Request = originalRequest }()
	}
	return s.processOpenAIStream(c, bytes.NewReader(probe.Body.Bytes()))
}

func accountTestGatewayStreamResult(body []byte) (bool, error) {
	type upstreamError struct {
		Message string `json:"message"`
	}
	hasText := false
	for _, line := range strings.Split(string(body), "\n") {
		if !sseDataPrefix.MatchString(line) {
			continue
		}
		var event struct {
			Type     string         `json:"type"`
			Delta    string         `json:"delta"`
			Error    *upstreamError `json:"error"`
			Response struct {
				Status string         `json:"status"`
				Error  *upstreamError `json:"error"`
				Output []struct {
					Content []struct {
						Type string `json:"type"`
						Text string `json:"text"`
					} `json:"content"`
				} `json:"output"`
			} `json:"response"`
		}
		if json.Unmarshal([]byte(sseDataPrefix.ReplaceAllString(line, "")), &event) != nil {
			continue
		}
		if event.Error != nil {
			return false, fmt.Errorf("OpenAI gateway response error: %s", event.Error.Message)
		}
		switch event.Type {
		case "response.completed", "response.done", "response.failed", "response.incomplete":
			if event.Response.Error != nil {
				return false, fmt.Errorf("OpenAI gateway response error: %s", event.Response.Error.Message)
			}
			if status := event.Response.Status; status != "" && status != "completed" {
				return false, fmt.Errorf("OpenAI gateway response ended with status %s", status)
			}
			if event.Type == "response.failed" || event.Type == "response.incomplete" {
				return false, fmt.Errorf("OpenAI gateway returned %s", event.Type)
			}
		case "error":
			return false, fmt.Errorf("OpenAI gateway returned an error event")
		}
		if event.Type == "response.output_text.delta" && strings.TrimSpace(event.Delta) != "" {
			hasText = true
		}
		if event.Type == "response.completed" || event.Type == "response.done" {
			for _, item := range event.Response.Output {
				for _, part := range item.Content {
					if part.Type == "output_text" && strings.TrimSpace(part.Text) != "" {
						hasText = true
					}
				}
			}
		}
	}
	return hasText, nil
}
