package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tidwall/gjson"
)

type TestForwardDelivery struct {
	Attempted bool `json:"attempted"`
	TestForwardOutcome
}

type TestForwardOutcome struct {
	Success          bool     `json:"success"`
	StatusCode       int      `json:"status_code"`
	LatencyMS        int64    `json:"latency_ms"`
	TargetURL        string   `json:"target_url"`
	TargetMode       string   `json:"target_mode"`
	ResponseBody     string   `json:"response_body"`
	ParsedSafety     string   `json:"parsed_safety"`
	ParsedCategories []string `json:"parsed_categories"`
	Error            string   `json:"error"`
}

type TestForwardSendResult struct {
	TestForwardOutcome
	Guardrail       *TestForwardGuardrail `json:"guardrail,omitempty"`
	ResponseHeaders http.Header           `json:"response_headers"`
	SentPayload     json.RawMessage       `json:"sent_payload"`
	RecordID        string                `json:"record_id,omitempty"`
}

func (r TestForwardSendResult) delivery() *TestForwardDelivery {
	return &TestForwardDelivery{Attempted: true, TestForwardOutcome: r.TestForwardOutcome}
}

type TestForwardSendInput struct {
	RecordID          string          `json:"record_id"`
	Prompt            string          `json:"prompt"`
	Payload           json.RawMessage `json:"payload"`
	Protocol          string          `json:"protocol"`
	Model             string          `json:"model"`
	Endpoint          string          `json:"endpoint"`
	TargetURL         *string         `json:"target_url"`
	TargetMode        *string         `json:"target_mode"`
	TargetModel       *string         `json:"target_model"`
	TimeoutMS         *int            `json:"timeout_ms"`
	UseGuardrailModel bool            `json:"use_guardrail_model"`
	SaveLocal         bool            `json:"save_local"`
}

func guardrailPayload(model, text string) ([]byte, error) {
	return json.Marshal(map[string]any{"model": model, "stream": false, "messages": []map[string]string{{"role": "user", "content": text}}, "temperature": 0})
}

func parseTestForwardGuardrail(body string) (string, []string) {
	text := body
	if content := gjson.Get(body, "choices.0.message.content"); content.Type == gjson.String {
		text = content.Str
	}
	var safety string
	categories := []string{}
	for line := range strings.SplitSeq(text, "\n") {
		name, val, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		switch strings.ToLower(name) {
		case "safety":
			safety = val
		case "categories":
			for _, cat := range strings.FieldsFunc(val, func(r rune) bool { return r == ',' || r == ';' }) {
				if cat = strings.TrimSpace(cat); cat != "" && !strings.EqualFold(cat, "none") {
					categories = append(categories, cat)
				}
			}
		}
	}
	return safety, categories
}

const maxTestForwardResponse = 64 << 10

func (s *UserRequestTestForwardService) deliver(ctx context.Context, cfg *testForwardConfig, r TestForwardRecord) (out TestForwardSendResult) {
	start := time.Now()
	out.TestForwardOutcome = TestForwardOutcome{TargetURL: cfg.TargetURL, TargetMode: cfg.TargetMode, ParsedCategories: []string{}}
	out.ResponseHeaders = http.Header{}
	s.sent.Add(1)
	defer func() {
		out.LatencyMS = time.Since(start).Milliseconds()
		if out.Success {
			s.succeeded.Add(1)
		} else {
			s.failed.Add(1)
		}
	}()
	var err error
	r.Forward = nil // never re-send earlier delivery results
	if cfg.TargetMode == testForwardGuardrail {
		out.SentPayload, err = guardrailPayload(cfg.TargetModel, r.ExtractedText)
	} else {
		out.SentPayload, err = json.Marshal(r)
	}
	if err != nil {
		out.Error = "could not encode payload"
		return
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.TimeoutMS)*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.TargetURL, bytes.NewReader(out.SentPayload))
	if err != nil {
		out.Error = "invalid target URL"
		return
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range cfg.ExtraHeaders {
		req.Header.Set(k, v)
	}
	if cfg.AuthToken != "" {
		req.Header.Set(cfg.AuthHeaderName, cfg.AuthToken)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		out.Error = err.Error()
		return
	}
	defer resp.Body.Close()
	out.StatusCode = resp.StatusCode
	redact := func(text string) string {
		if cfg.AuthToken != "" {
			return strings.ReplaceAll(text, cfg.AuthToken, "[redacted]")
		}
		return text
	}
	for k, values := range resp.Header {
		if strings.EqualFold(k, "Set-Cookie") || strings.EqualFold(k, cfg.AuthHeaderName) {
			out.ResponseHeaders.Set(k, "[redacted]")
			continue
		}
		for _, v := range values {
			out.ResponseHeaders.Add(k, redact(v))
		}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTestForwardResponse))
	out.ResponseBody = redact(string(body))
	if err != nil {
		out.Error = "could not read target response"
		return
	}
	if cfg.TargetMode == testForwardGuardrail {
		out.ParsedSafety, out.ParsedCategories = parseTestForwardGuardrail(out.ResponseBody)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		out.Error = fmt.Sprintf("target returned HTTP %d", resp.StatusCode)
		return
	}
	out.Success = true
	return
}

func sameTestForwardOrigin(first, second string) bool {
	a, err := testForwardTarget(first)
	if err != nil {
		return false
	}
	b, err := testForwardTarget(second)
	return err == nil && strings.EqualFold(a.Host, b.Host) && a.Scheme == b.Scheme
}

var errNoReviewableText = invalidTestForward("no reviewable text extracted from request")

func (s *UserRequestTestForwardService) Send(ctx context.Context, in TestForwardSendInput) (*TestForwardSendResult, error) {
	base := s.config.Load()
	if base == nil {
		return nil, errTestForwardUnavailable
	}
	cfg := *base
	if in.TargetURL != nil {
		cfg.TargetURL = *in.TargetURL
	}
	if in.TargetModel != nil {
		cfg.TargetModel = *in.TargetModel
	}
	if in.TargetMode != nil {
		cfg.TargetMode = *in.TargetMode
	}
	if in.TimeoutMS != nil {
		cfg.TimeoutMS = *in.TimeoutMS
	}
	if in.UseGuardrailModel {
		if in.TargetURL != nil || in.TargetMode != nil || in.TargetModel != nil {
			return nil, invalidTestForward("use_guardrail_model uses the configured guardrail endpoint and model")
		}
		if in.TimeoutMS != nil {
			cfg.GuardrailTimeoutMS = *in.TimeoutMS
		}
	} else {
		cfg.ForwardEnabled = true
	} // admin sends are independent of live switches
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if cfg.TargetURL != base.TargetURL && !sameTestForwardOrigin(base.TargetURL, cfg.TargetURL) {
		cfg.AuthToken, cfg.ExtraHeaders = "", nil
	}
	var record TestForwardRecord
	if in.RecordID != "" {
		r, err := s.lookup(ctx, base, in.RecordID)
		if err != nil {
			return nil, err
		}
		record = *r
		record.Forward = nil
	} else {
		if (len(in.Payload) == 0) == (in.Prompt == "") {
			if in.UseGuardrailModel && in.Prompt == "" {
				return nil, errNoReviewableText
			}
			return nil, invalidTestForward("supply exactly one of payload or prompt")
		}
		record = TestForwardRecord{ID: uuid.NewString(), RecordedAt: time.Now(), Category: testForwardNormal, Stage: "test", Protocol: in.Protocol, Model: in.Model, Endpoint: in.Endpoint, Compliance: TestForwardCompliance{Compliant: true, DecisionKind: "allow", HTTPStatus: http.StatusOK}}
		body := in.Payload
		if in.Prompt != "" {
			body, _ = json.Marshal(map[string]string{"prompt": in.Prompt})
		}
		record.setBody(body, cfg.MaxBodyBytes)
	}
	record.classify()
	var result TestForwardSendResult
	if in.UseGuardrailModel {
		if strings.TrimSpace(record.ExtractedText) == "" {
			return nil, errNoReviewableText
		}
		s.sent.Add(1)
		result = s.reviewGuardrail(ctx, &cfg, record.ExtractedText, false)
		if result.Success {
			s.succeeded.Add(1)
		} else {
			s.failed.Add(1)
		}
		record.Guardrail = *result.Guardrail
		record.classify()
	} else {
		result = s.deliver(ctx, &cfg, record)
	}
	result.RecordID = in.RecordID
	if in.SaveLocal {
		// Keep replays distinguishable; never modify or duplicate the original ID.
		if in.RecordID != "" {
			record.ID = uuid.NewString()
			record.RecordedAt = time.Now()
			record.Stage = "replay"
		}
		record.Forward = result.delivery()
		saved, err := s.save(base, &record)
		if err != nil {
			return nil, err
		}
		if saved {
			result.RecordID = record.ID
		}
	}
	return &result, nil
}
