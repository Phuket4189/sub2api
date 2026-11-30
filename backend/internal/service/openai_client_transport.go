package service

import (
	"fmt"
	"strings"

	"github.com/gin-gonic/gin"
)

// OpenAIClientTransport 表示客户端入站协议类型。
type OpenAIClientTransport string

const (
	OpenAIClientTransportUnknown OpenAIClientTransport = ""
	OpenAIClientTransportHTTP    OpenAIClientTransport = "http"
	OpenAIClientTransportWS      OpenAIClientTransport = "ws"
)

const openAIClientTransportContextKey = "openai_client_transport"

// SetOpenAIClientTransport 标记当前请求的客户端入站协议。
func SetOpenAIClientTransport(c *gin.Context, transport OpenAIClientTransport) {
	if c == nil {
		return
	}
	normalized := normalizeOpenAIClientTransport(transport)
	if normalized == OpenAIClientTransportUnknown {
		return
	}
	c.Set(openAIClientTransportContextKey, string(normalized))
}

// GetOpenAIClientTransport 读取当前请求的客户端入站协议。
func GetOpenAIClientTransport(c *gin.Context) OpenAIClientTransport {
	if c == nil {
		return OpenAIClientTransportUnknown
	}
	raw, ok := c.Get(openAIClientTransportContextKey)
	if !ok || raw == nil {
		return OpenAIClientTransportUnknown
	}

	switch v := raw.(type) {
	case OpenAIClientTransport:
		return normalizeOpenAIClientTransport(v)
	case string:
		return normalizeOpenAIClientTransport(OpenAIClientTransport(v))
	default:
		return OpenAIClientTransportUnknown
	}
}

func normalizeOpenAIClientTransport(transport OpenAIClientTransport) OpenAIClientTransport {
	switch strings.ToLower(strings.TrimSpace(string(transport))) {
	case string(OpenAIClientTransportHTTP), "http_sse", "sse":
		return OpenAIClientTransportHTTP
	case string(OpenAIClientTransportWS), "websocket":
		return OpenAIClientTransportWS
	default:
		return OpenAIClientTransportUnknown
	}
}

func resolveOpenAIWSDecisionByClientTransport(
	decision OpenAIWSProtocolDecision,
	clientTransport OpenAIClientTransport,
) OpenAIWSProtocolDecision {
	if clientTransport == OpenAIClientTransportHTTP {
		return openAIWSHTTPDecision("client_protocol_http")
	}
	return decision
}

// IsOpenAIOAuthHTTPToWSEnabled is an administrator opt-in for one official
// OAuth account. Merchant API keys and setup tokens never inherit this policy.
func (a *Account) IsOpenAIOAuthHTTPToWSEnabled() bool {
	if a == nil || !a.IsOpenAI() || a.Type != AccountTypeOAuth || a.Extra == nil {
		return false
	}
	enabled, _ := a.Extra["openai_oauth_http_to_ws_enabled"].(bool)
	return enabled
}

func shouldUseOpenAIOAuthHTTPWS(account *Account, client OpenAIClientTransport, compact bool) bool {
	return client == OpenAIClientTransportHTTP && !compact && account.IsOpenAIOAuthHTTPToWSEnabled()
}

func resolveOpenAIWSDecisionForRequest(decision OpenAIWSProtocolDecision, client OpenAIClientTransport, account *Account, compact bool) (OpenAIWSProtocolDecision, error) {
	if err := ValidateOpenAIOAuthTransportConfiguration(account); err != nil {
		return decision, err
	}
	if account.IsOpenAIOAuthFirefoxUTLSEnabled() {
		return openAIWSHTTPDecision(openAIOAuthFirefoxTransportReason), nil
	}
	if shouldUseOpenAIOAuthHTTPWS(account, client, compact) {
		// The existing resolver enforces the server kill switch, account force-HTTP,
		// OAuth permission and WS version. A mandatory protocol never bypasses them.
		if decision.Transport != OpenAIUpstreamTransportResponsesWebsocketV2 {
			return decision, fmt.Errorf("official OAuth account requires WebSocket v2 upstream, but it is unavailable (%s)", decision.Reason)
		}
		decision.Reason = "account_oauth_http_to_ws"
		return decision, nil
	}
	return resolveOpenAIWSDecisionByClientTransport(decision, client), nil
}
