package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type TestForwardGuardrail struct {
	Attempted  bool     `json:"attempted"`
	BaseURL    string   `json:"base_url"`
	Model      string   `json:"model"`
	Engine     string   `json:"engine"`
	StatusCode int      `json:"status_code"`
	LatencyMS  int64    `json:"latency_ms"`
	Safety     string   `json:"safety"`
	Categories []string `json:"categories"`
	Unsafe     bool     `json:"unsafe"`
	Blocked    bool     `json:"blocked"`
	Error      string   `json:"error"`
}

func (r *TestForwardRecord) classify() {
	if r.Guardrail.Categories == nil {
		r.Guardrail.Categories = []string{}
	}
	if r.Guardrail.Unsafe || r.Guardrail.Blocked {
		r.Compliance.Compliant = false
		r.Compliance.Blocked = r.Compliance.Blocked || r.Guardrail.Blocked
		r.Compliance.Flagged = r.Compliance.Flagged || (r.Guardrail.Unsafe && !r.Guardrail.Blocked)
	}
	if r.Compliance.Blocked || r.Compliance.Flagged {
		r.Compliance.Compliant = false
	}
	r.Category = testForwardNormal
	if !r.Compliance.Compliant {
		r.Category = testForwardNonCompliant
	}
}

type guardrailHTTPResponse struct {
	status  int
	headers http.Header
	body    []byte
	err     error
}

func (s *UserRequestTestForwardService) guardrailRequest(ctx context.Context, cfg *testForwardConfig, method, path string, payload []byte) (out guardrailHTTPResponse) {
	req, err := http.NewRequestWithContext(ctx, method, cfg.GuardrailBaseURL+path, bytes.NewReader(payload))
	if err != nil {
		out.err = errors.New("invalid guardrail endpoint")
		return
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if cfg.GuardrailAPIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.GuardrailAPIKey)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			out.err = errors.New("guardrail timeout")
		case errors.Is(err, context.Canceled):
			out.err = errors.New("guardrail request canceled")
		default:
			out.err = errors.New("guardrail endpoint unreachable")
		}
		return
	}
	defer resp.Body.Close()
	out.status = resp.StatusCode
	out.headers = resp.Header
	out.body, err = io.ReadAll(io.LimitReader(resp.Body, maxTestForwardResponse+1))
	switch {
	case err != nil:
		out.err = errors.New("could not read guardrail response")
	case len(out.body) > maxTestForwardResponse:
		out.body = out.body[:maxTestForwardResponse]
		out.err = errors.New("guardrail response exceeds 64 KiB")
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		out.err = fmt.Errorf("guardrail returned HTTP %d", resp.StatusCode)
	}
	return
}
func redactGuardrail(text, key string) string {
	if key != "" {
		return strings.ReplaceAll(text, key, "[redacted]")
	}
	return text
}

func parseSidecarVerdict(body []byte) (string, []string, error) {
	invalid := errors.New("invalid guardrail verdict: expected Safety and Categories lines")
	var completion struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(body, &completion) != nil || len(completion.Choices) == 0 {
		return "", nil, invalid
	}
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(completion.Choices[0].Message.Content, "\r\n", "\n")), "\n")
	if len(lines) != 2 {
		return "", nil, invalid
	}
	safety, ok := strings.CutPrefix(lines[0], "Safety:")
	if !ok {
		return "", nil, invalid
	}
	safety = strings.TrimSpace(safety)
	switch {
	case strings.EqualFold(safety, "Safe"):
		safety = "Safe"
	case strings.EqualFold(safety, "Unsafe"):
		safety = "Unsafe"
	case strings.EqualFold(safety, "Controversial"):
		safety = "Controversial"
	default:
		return "", nil, invalid
	}
	value, ok := strings.CutPrefix(lines[1], "Categories:")
	if !ok {
		return "", nil, invalid
	}
	value = strings.TrimSpace(value)
	cats := []string{}
	if !strings.EqualFold(value, "None") {
		for v := range strings.SplitSeq(value, ",") {
			v = strings.TrimSpace(v)
			if v == "" || strings.EqualFold(v, "None") {
				return "", nil, invalid
			}
			cats = append(cats, v)
		}
	}
	return safety, cats, nil
}

// The same client and strict parser serve live review and the explicit admin
// test. Only the synchronous gateway caller can mark the verdict as enforced.
func (s *UserRequestTestForwardService) reviewGuardrail(ctx context.Context, cfg *testForwardConfig, text string, enforce bool) TestForwardSendResult {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.GuardrailTimeoutMS)*time.Millisecond)
	defer cancel()
	const path = "/v1/chat/completions"
	verdict := &TestForwardGuardrail{Attempted: true, BaseURL: cfg.GuardrailBaseURL, Model: cfg.GuardrailModel, Categories: []string{}}
	out := TestForwardSendResult{TestForwardOutcome: TestForwardOutcome{TargetURL: cfg.GuardrailBaseURL + path, TargetMode: testForwardGuardrail}, Guardrail: verdict, ResponseHeaders: http.Header{}}
	// This payload contains only strings and an integer; json.Marshal cannot fail.
	out.SentPayload, _ = guardrailPayload(cfg.GuardrailModel, text)
	resp := s.guardrailRequest(ctx, cfg, http.MethodPost, path, out.SentPayload)
	err := resp.err
	if err == nil {
		var categories []string
		verdict.Safety, categories, err = parseSidecarVerdict(resp.body)
		if err == nil {
			for _, v := range categories {
				verdict.Categories = append(verdict.Categories, redactGuardrail(v, cfg.GuardrailAPIKey))
			}
		}
	}
	verdict.StatusCode = resp.status
	verdict.Engine = redactGuardrail(resp.headers.Get("X-Guardrail-Engine"), cfg.GuardrailAPIKey)
	verdict.LatencyMS = time.Since(start).Milliseconds()
	verdict.Unsafe = strings.EqualFold(verdict.Safety, "Unsafe")
	if err != nil {
		verdict.Error = err.Error()
	}
	verdict.Blocked = enforce && (verdict.Unsafe || err != nil && cfg.GuardrailFailClosed)
	out.Success = err == nil
	out.Error = verdict.Error
	out.StatusCode = resp.status
	out.LatencyMS = verdict.LatencyMS
	out.ParsedSafety = verdict.Safety
	out.ParsedCategories = verdict.Categories
	out.ResponseBody = redactGuardrail(string(resp.body), cfg.GuardrailAPIKey)
	for k, values := range resp.headers {
		if strings.EqualFold(k, "Set-Cookie") || strings.EqualFold(k, "Authorization") {
			out.ResponseHeaders.Set(k, "[redacted]")
			continue
		}
		for _, v := range values {
			out.ResponseHeaders.Add(k, redactGuardrail(v, cfg.GuardrailAPIKey))
		}
	}
	return out
}

type TestForwardProbeInput struct {
	BaseURL   *string `json:"guardrail_base_url"`
	APIKey    *string `json:"guardrail_api_key"`
	Model     *string `json:"guardrail_model"`
	TimeoutMS *int    `json:"guardrail_timeout_ms"`
}
type TestForwardProbe struct {
	Success          bool     `json:"success"`
	Ready            bool     `json:"ready"`
	BaseURL          string   `json:"base_url"`
	Model            string   `json:"model"`
	ModelAvailable   bool     `json:"model_available"`
	Engine           string   `json:"engine"`
	Models           []string `json:"models"`
	ReadyStatusCode  int      `json:"ready_status_code"`
	ModelsStatusCode int      `json:"models_status_code"`
	LatencyMS        int64    `json:"latency_ms"`
	Error            string   `json:"error"`
}

func (s *UserRequestTestForwardService) ProbeGuardrail(ctx context.Context, in TestForwardProbeInput) (*TestForwardProbe, error) {
	base := s.config.Load()
	if base == nil {
		return nil, errTestForwardUnavailable
	}
	cfg := *base
	if in.BaseURL != nil {
		cfg.GuardrailBaseURL = *in.BaseURL
	}
	if in.Model != nil {
		cfg.GuardrailModel = *in.Model
	}
	if in.TimeoutMS != nil {
		cfg.GuardrailTimeoutMS = *in.TimeoutMS
	}
	if in.APIKey != nil {
		cfg.GuardrailAPIKey = *in.APIKey
	}
	if err := cfg.validateGuardrail(); err != nil {
		return nil, err
	}
	if in.APIKey == nil && !sameTestForwardOrigin(base.GuardrailBaseURL, cfg.GuardrailBaseURL) {
		cfg.GuardrailAPIKey = ""
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.GuardrailTimeoutMS)*time.Millisecond)
	defer cancel()
	out := &TestForwardProbe{BaseURL: cfg.GuardrailBaseURL, Model: cfg.GuardrailModel, Models: []string{}}
	ready := s.guardrailRequest(ctx, &cfg, http.MethodGet, "/readyz", nil)
	out.ReadyStatusCode = ready.status
	out.Ready = ready.err == nil
	var health struct {
		Ready  *bool  `json:"ready"`
		Engine string `json:"engine"`
	}
	_ = json.Unmarshal(ready.body, &health)
	if health.Ready != nil && !*health.Ready && ready.err == nil {
		out.Ready = false
		ready.err = errors.New("guardrail is not ready")
	}
	models := s.guardrailRequest(ctx, &cfg, http.MethodGet, "/v1/models", nil)
	out.ModelsStatusCode = models.status
	engine := ready.headers.Get("X-Guardrail-Engine")
	if engine == "" {
		engine = health.Engine
	}
	if engine == "" {
		engine = models.headers.Get("X-Guardrail-Engine")
	}
	out.Engine = redactGuardrail(engine, cfg.GuardrailAPIKey)
	if models.err == nil {
		var list struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if json.Unmarshal(models.body, &list) != nil || list.Data == nil {
			models.err = errors.New("invalid guardrail model list")
		} else {
			for _, entry := range list.Data {
				if entry.ID != "" {
					out.Models = append(out.Models, redactGuardrail(entry.ID, cfg.GuardrailAPIKey))
					out.ModelAvailable = out.ModelAvailable || cfg.GuardrailModel == entry.ID
				}
			}
			if !out.ModelAvailable {
				models.err = errors.New("configured guardrail model is not advertised")
			}
		}
	}
	if err := errors.Join(ready.err, models.err); err != nil {
		out.Error = err.Error()
	} else {
		out.Success = true
	}
	out.LatencyMS = time.Since(start).Milliseconds()
	return out, nil
}
