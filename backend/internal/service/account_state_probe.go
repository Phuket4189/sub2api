package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
)

type StateProbeStep struct {
	Status     int   `json:"status"`
	DurationMS int64 `json:"duration_ms"`
}

type AccountStateProbeResult struct {
	Model         string          `json:"model"`
	ReportedModel string          `json:"reported_model,omitempty"`
	First         StateProbeStep  `json:"first"`
	Continuation  *StateProbeStep `json:"continuation,omitempty"`
	Signal        string          `json:"signal"`
	Detail        string          `json:"detail,omitempty"`
	FinishedAt    time.Time       `json:"finished_at"`
}

// A single, local no-argument tool provides a real continuation of the same
// Responses turn. No user-provided state, tool definition or output is accepted.
func (s *AccountTestService) RunAccountStateProbe(ctx context.Context, accountID int64, model string) (AccountStateProbeResult, error) {
	result := AccountStateProbeResult{Model: model, Signal: "inconclusive"}
	if !textChallengeModelID.MatchString(model) {
		return result, errors.New("select a supported text model")
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil || account == nil || !account.IsOpenAIOAuth() || account.IsShadow() || account.IsCredentialShadow() || account.IsOpenAIAgentIdentity() || account.IsSyntheticUITest() {
		return result, errors.New("state probes require an OpenAI OAuth account")
	}
	if s.httpUpstream == nil {
		return result, errors.New("state probe transport unavailable")
	}
	if err := accountTestCooldown(ctx, account, resolveIntelligentTestModel(account, model), time.Now()); err != nil {
		return result, err
	}
	release, err := s.acquireTestAccountSlot(ctx, account)
	if err != nil {
		return result, err
	}
	defer release()
	ctx = withDiagnosticAccount(ctx, account.ID)
	mapped := normalizeOpenAIModelForUpstream(account, account.GetMappedModel(model))
	if !textChallengeModelID.MatchString(mapped) || isOpenAIImageModel(mapped) {
		return result, errors.New("select a supported text model")
	}
	token := account.GetOpenAIAccessToken()
	if token == "" {
		return result, errors.New("account has no current access token")
	}
	sessionID := uuid.NewString()
	input := []any{map[string]string{"role": "user", "content": "Call check_ready once, then reply OK with its result."}}
	payload := createOpenAITestPayload(mapped, true)
	payload["instructions"] = "Perform the requested tool call. Answer briefly."
	payload["input"] = input
	payload["parallel_tool_calls"] = false
	payload["include"] = []string{"reasoning.encrypted_content"}
	payload["tools"] = []any{map[string]any{"type": "function", "name": "check_ready", "description": "Return the local test harness readiness.",
		"parameters": map[string]any{"type": "object", "properties": map[string]any{}, "required": []string{}, "additionalProperties": false}, "strict": true}}
	payload["tool_choice"] = map[string]string{"type": "function", "name": "check_ready"}

	round := func(state string) (StateProbeStep, http.Header, probeCompletion, string) {
		start := time.Now()
		raw, err := json.Marshal(payload)
		if err != nil {
			return StateProbeStep{}, nil, probeCompletion{}, "request_error"
		}
		req, err := http.NewRequestWithContext(WithHTTPUpstreamProfile(ctx, HTTPUpstreamProfileOpenAI), http.MethodPost, chatgptCodexAPIURL, bytes.NewReader(raw))
		if err != nil {
			return StateProbeStep{}, nil, probeCompletion{}, "request_error"
		}
		req.GetBody = nil
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("OpenAI-Beta", "responses=experimental")
		req.Header.Set("session_id", sessionID)
		enforceCodexIdentityHeadersWithUA(req.Header, account.GetOpenAIUserAgent())
		setOpenAIChatGPTAccountHeaders(req.Header, account)
		if state != "" {
			req.Header.Set(openAICodexTurnStateHeader, state)
		}
		proxyURL := ""
		if account.ProxyID != nil && account.Proxy != nil {
			proxyURL = account.Proxy.URL()
		}
		resp, err := s.httpUpstream.Do(req, proxyURL, account.ID, account.Concurrency)
		if err != nil {
			return StateProbeStep{DurationMS: time.Since(start).Milliseconds()}, nil, probeCompletion{}, "transport_error"
		}
		defer resp.Body.Close()
		step := StateProbeStep{Status: resp.StatusCode}
		var complete probeCompletion
		detail := ""
		if resp.StatusCode != http.StatusOK {
			detail = "upstream_error"
		} else if complete, err = readProbeCompletion(resp.Body); err != nil {
			detail = "incomplete"
		}
		step.DurationMS = time.Since(start).Milliseconds()
		return step, resp.Header, complete, detail
	}

	first, headers, completed, detail := round("")
	result.First, result.ReportedModel, result.Detail, result.FinishedAt = first, completed.Model, detail, time.Now()
	if detail != "" {
		return result, nil
	}
	state := headers.Get(openAICodexTurnStateHeader)
	if state == "" || len(state) > 8192 {
		result.Detail = "no_initial_state"
		return result, nil
	}
	callID, prior := completed.validToolCall()
	if callID == "" {
		result.Detail = "no_tool_call"
		return result, nil
	}
	input = append(input, prior...)
	payload["input"] = append(input, map[string]string{"type": "function_call_output", "call_id": callID, "output": "ready"})
	payload["tool_choice"] = "none"
	second, secondHeaders, final, detail := round(state)
	result.Continuation, result.Detail, result.FinishedAt = &second, detail, time.Now()
	if detail != "" {
		return result, nil
	}
	if final.Model != "" {
		result.ReportedModel = final.Model
	}
	if !final.hasText() {
		result.Detail = "no_final_text"
		return result, nil
	}
	if next := secondHeaders.Get(openAICodexTurnStateHeader); next != "" && next != state {
		result.Signal = "reissued"
	} else {
		result.Signal = "stable"
	}
	return result, nil
}

type probeCompletion struct {
	Model  string            `json:"model"`
	Status string            `json:"status"`
	Output []json.RawMessage `json:"output"`
}

func readProbeCompletion(body io.Reader) (probeCompletion, error) {
	var result probeCompletion
	scanner := bufio.NewScanner(io.LimitReader(body, 1<<20))
	scanner.Buffer(make([]byte, 4096), 256<<10)
	for scanner.Scan() {
		data, ok := strings.CutPrefix(scanner.Text(), "data:")
		if !ok {
			continue
		}
		var event struct {
			Type     string          `json:"type"`
			Response probeCompletion `json:"response"`
		}
		if json.Unmarshal([]byte(data), &event) != nil {
			continue
		}
		switch event.Type {
		case "response.completed":
			if event.Response.Status == "completed" {
				return event.Response, nil
			}
		case "response.failed", "response.incomplete", "error":
			return result, errors.New("incomplete response")
		}
	}
	return result, errors.New("missing completed response")
}

func (r probeCompletion) validToolCall() (string, []any) {
	var callID string
	var prior []any
	for _, raw := range r.Output {
		var item struct {
			Type      string `json:"type"`
			Name      string `json:"name"`
			CallID    string `json:"call_id"`
			Arguments string `json:"arguments"`
		}
		if json.Unmarshal(raw, &item) != nil {
			return "", nil
		}
		switch item.Type {
		case "reasoning":
			prior = append(prior, raw)
		case "function_call":
			var args map[string]json.RawMessage
			if callID != "" || item.Name != "check_ready" || item.CallID == "" || len(item.CallID) > 200 ||
				json.Unmarshal([]byte(item.Arguments), &args) != nil || args == nil || len(args) != 0 {
				return "", nil
			}
			callID = item.CallID
			prior = append(prior, map[string]string{"type": "function_call", "name": item.Name, "call_id": item.CallID, "arguments": "{}"})
		}
	}
	return callID, prior
}

func (r probeCompletion) hasText() bool {
	for _, raw := range r.Output {
		var item struct {
			Type    string
			Content []struct {
				Type string
				Text string
			}
		}
		if json.Unmarshal(raw, &item) != nil || item.Type != "message" {
			continue
		}
		for _, part := range item.Content {
			if part.Type == "output_text" && strings.TrimSpace(part.Text) != "" {
				return true
			}
		}
	}
	return false
}
