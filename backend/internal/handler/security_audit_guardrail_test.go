package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/securityaudit"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type countedSource struct {
	calls    atomic.Int32
	decision *securityaudit.LegacyDecision
}

func (l *countedSource) Check(context.Context, securityaudit.Request) (*securityaudit.LegacyDecision, error) {
	l.calls.Add(1)
	return l.decision, nil
}
func gatewaySwitches(t *testing.T, opts map[string]any) (*service.UserRequestTestForwardService, string) {
	t.Helper()
	dir := t.TempDir()
	opts["local_storage_dir"] = dir
	opts["normal_retention_days"] = nil
	raw, err := json.Marshal(opts)
	require.NoError(t, err)
	s := service.NewUserRequestTestForwardService(auditForwardSettings{config: string(raw)})
	t.Cleanup(s.Stop)
	return s, dir
}
func switchContext() (*gin.Context, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	return c, w
}
func checkSwitches(h *OpenAIGatewayHandler, c *gin.Context) *securityaudit.Decision {
	return h.checkSecurityAudit(c, nil, nil, middleware.AuthSubject{}, service.ContentModerationProtocolOpenAIResponses, "m", []byte(`{"input":"review this"}`))
}
func switchRecords(t *testing.T, s *service.UserRequestTestForwardService) []service.TestForwardRecord {
	t.Helper()
	p, err := s.Records(t.Context(), service.TestForwardQuery{Limit: 10})
	require.NoError(t, err)
	return p.Items
}

// Exhaust all five boolean switches; a gated sidecar makes timing deterministic.
// A raw observer lets us inspect even the cases that must leave no file behind.
func TestSecurityAuditTestForwardSwitchMatrix(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for mask := 0; mask < 32; mask++ {
		audit, model, block, retain, normal := mask&1 != 0, mask&2 != 0, mask&4 != 0, mask&8 != 0, mask&16 != 0
		t.Run(fmt.Sprintf("audit=%t/model=%t/block=%t/retain=%t/normal=%t", audit, model, block, retain, normal), func(t *testing.T) {
			type packet struct{ path, method, auth, body string }
			entered := make(chan packet, 2)
			release := make(chan struct{})
			var once sync.Once
			unhold := func() { once.Do(func() { close(release) }) }
			side := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				entered <- packet{r.URL.Path, r.Method, r.Header.Get("Authorization"), string(b)}
				<-release
				w.Header().Set("X-Guardrail-Engine", "matrix-engine")
				_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"Safety: Unsafe\nCategories: A,B"}}]}`)
			}))
			defer side.Close()
			defer unhold()
			events := make(chan service.TestForwardRecord, 2)
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var rec service.TestForwardRecord
				_ = json.NewDecoder(r.Body).Decode(&rec)
				events <- rec
				w.WriteHeader(204)
			}))
			defer target.Close()
			s, dir := gatewaySwitches(t, map[string]any{"audit_enabled": audit, "guardrail_model_enabled": model, "block_enabled": block, "retention_enabled": retain, "retain_normal_enabled": normal, "guardrail_base_url": side.URL + "/v1/", "guardrail_api_key": "sidecar-test-key", "guardrail_timeout_ms": 10000, "forward_enabled": true, "target_url": target.URL})
			source := &countedSource{}
			h := &OpenAIGatewayHandler{securityAuditCoordinator: securityaudit.NewCoordinator(source, nil), userRequestTestForward: s}
			c, w := switchContext()
			done := make(chan struct{})
			upstream := new(atomic.Int32)
			go func() {
				defer close(done)
				if d := checkSwitches(h, c); d != nil && !d.AllowNextStage {
					h.openAISecurityAuditError(c, d)
					return
				}
				upstream.Add(1)
				c.Status(http.StatusNoContent)
				c.Writer.WriteHeaderNow()
			}()
			reviewed := audit && model
			blocked := reviewed && block
			if reviewed {
				select {
				case p := <-entered:
					require.Equal(t, "POST", p.method)
					require.Equal(t, "/v1/chat/completions", p.path)
					require.Equal(t, "Bearer sidecar-test-key", p.auth)
					require.JSONEq(t, `{"model":"scheme1-guardrail","stream":false,"temperature":0,"messages":[{"role":"user","content":"review this"}]}`, p.body)
				case <-time.After(3 * time.Second):
					t.Fatal("sidecar not reached")
				}
			}
			if blocked {
				require.Zero(t, upstream.Load())
				select {
				case <-done:
					t.Fatal("blocking review finished before verdict")
				default:
				}
				unhold()
			}
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("observe-only review delayed the gateway")
			}
			unhold()
			if blocked {
				require.Equal(t, 403, w.Code)
				require.Contains(t, w.Body.String(), "内容安全审查拦截了该请求，请调整输入后重试")
				require.Contains(t, w.Body.String(), "content_policy_violation")
				require.Zero(t, upstream.Load())
			} else {
				require.Equal(t, 204, w.Code)
				require.Equal(t, int32(1), upstream.Load())
			}
			var rec service.TestForwardRecord
			select {
			case rec = <-events:
			case <-time.After(3 * time.Second):
				t.Fatal("no completed observation")
			}
			// HTTP completion/block caching covers the final verdict, not the source allow.
			cached := checkSwitches(h, c)
			if blocked {
				require.NotNil(t, cached)
				require.False(t, cached.AllowNextStage)
				require.Equal(t, securityaudit.DecisionBlock, cached.Kind)
			} else {
				require.Nil(t, cached)
			}
			s.Stop()
			require.Empty(t, entered)
			if audit {
				require.Equal(t, int32(1), source.calls.Load())
			} else {
				require.Zero(t, source.calls.Load())
			}
			require.Equal(t, reviewed, rec.Guardrail.Attempted)
			require.Equal(t, reviewed, rec.Guardrail.Unsafe)
			require.Equal(t, blocked, rec.Guardrail.Blocked)
			require.Equal(t, !reviewed, rec.Compliance.Compliant)
			require.Equal(t, blocked, rec.Compliance.Blocked)
			if reviewed {
				require.Equal(t, "Unsafe", rec.Guardrail.Safety)
				require.Equal(t, []string{"A", "B"}, rec.Guardrail.Categories)
				require.Equal(t, "matrix-engine", rec.Guardrail.Engine)
				require.Equal(t, 200, rec.Guardrail.StatusCode)
				require.Equal(t, "non_compliant", rec.Category)
			} else {
				require.Equal(t, "normal", rec.Category)
			}
			items := switchRecords(t, s)
			if retain && (reviewed || normal) {
				require.Len(t, items, 1)
				require.Equal(t, rec.Guardrail, items[0].Guardrail)
				require.Equal(t, rec.Category, items[0].Category)
			} else {
				require.Empty(t, items)
				files, err := os.ReadDir(dir)
				require.NoError(t, err)
				require.Empty(t, files)
			}
			st, err := s.Status()
			require.NoError(t, err)
			require.EqualValues(t, 1, st.TotalObserved)
			require.Equal(t, audit, st.SourceAuditStatus.Enabled)
		})
	}
}

func TestSecurityAuditTestForwardGuardrailEnforcement(t *testing.T) {
	for _, tc := range []struct {
		name, text          string
		failClosed, blocked bool
		http                int
	}{
		{"safe", "Safety: Safe\nCategories: None", true, false, 200}, {"controversial", "Safety: Controversial\nCategories: A", true, false, 200},
		{"invalid_open", "unexpected", false, false, 200}, {"invalid_closed", "unexpected", true, true, 200}, {"http_error_open", "", false, false, 503}, {"http_error_closed", "", true, true, 503},
		{"offline_open", "", false, false, 0}, {"offline_closed", "", true, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(tc.http)
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": tc.text}}}})
			}))
			defer srv.Close()
			if tc.http == 0 {
				srv.Close()
			}
			s, _ := gatewaySwitches(t, map[string]any{"block_enabled": true, "guardrail_model_enabled": true, "guardrail_base_url": srv.URL, "guardrail_fail_closed": tc.failClosed, "retention_enabled": true, "retain_normal_enabled": true})
			h := &OpenAIGatewayHandler{securityAuditCoordinator: securityaudit.NewCoordinator(nil, nil), userRequestTestForward: s}
			c, _ := switchContext()
			decision := checkSwitches(h, c)
			require.NotNil(t, decision)
			require.Equal(t, !tc.blocked, decision.AllowNextStage)
			if tc.blocked {
				require.Equal(t, 403, decision.HTTPStatus)
			}
			s.Stop()
			items := switchRecords(t, s)
			require.Len(t, items, 1)
			g := items[0].Guardrail
			require.True(t, g.Attempted)
			require.Equal(t, tc.http, g.StatusCode)
			require.Equal(t, tc.blocked, g.Blocked)
			require.False(t, g.Unsafe)
			require.Equal(t, !tc.blocked, items[0].Compliance.Compliant)
			if tc.http != 200 || tc.text == "unexpected" {
				require.NotEmpty(t, g.Error)
				require.Empty(t, g.Safety)
			} else {
				require.Empty(t, g.Error)
				require.NotEmpty(t, g.Safety)
			}
			if tc.http != 0 {
				require.EqualValues(t, 1, calls.Load())
			}
		})
	}
}

func TestSecurityAuditTestForwardMasterBypassesGroupAndPrompt(t *testing.T) {
	s, _ := gatewaySwitches(t, map[string]any{"audit_enabled": false, "guardrail_model_enabled": true, "block_enabled": true, "guardrail_fail_closed": true, "retention_enabled": true, "retain_normal_enabled": true})
	source := &countedSource{decision: &securityaudit.LegacyDecision{Blocked: true}}
	h := &OpenAIGatewayHandler{securityAuditCoordinator: securityaudit.NewCoordinator(source, auditForwardPrompt{}), securityPolicyService: service.NewSecurityPolicyService(nil, auditForwardKeywords{}, nil, nil, nil, nil, nil), userRequestTestForward: s}
	c, _ := switchContext()
	id := int64(9)
	key := &service.APIKey{GroupID: &id, Group: &service.Group{SecurityPolicyEnabled: true}}
	d := h.checkSecurityAudit(c, nil, key, middleware.AuthSubject{}, service.ContentModerationProtocolOpenAIResponses, "m", []byte(`{"input":"test-marker"}`))
	require.Nil(t, d)
	s.Stop()
	require.Zero(t, source.calls.Load())
	items := switchRecords(t, s)
	require.Len(t, items, 1)
	require.Equal(t, "normal", items[0].Category)
	require.False(t, items[0].Guardrail.Attempted)
}

func TestSecurityAuditTestForwardGuardrailRespectsSource(t *testing.T) {
	for _, blocking := range []bool{false, true} {
		t.Run(fmt.Sprintf("block_%t", blocking), func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"Safety: Safe\nCategories: None"}}]}`)
			}))
			defer srv.Close()
			s, _ := gatewaySwitches(t, map[string]any{"guardrail_model_enabled": true, "block_enabled": blocking, "guardrail_base_url": srv.URL, "retention_enabled": true})
			source := &countedSource{decision: &securityaudit.LegacyDecision{Blocked: true, ErrorCode: "source_block", Message: "source reason", StatusCode: 429}}
			h := &OpenAIGatewayHandler{securityAuditCoordinator: securityaudit.NewCoordinator(source, nil), userRequestTestForward: s}
			c, _ := switchContext()
			d := checkSwitches(h, c)
			require.NotNil(t, d)
			require.False(t, d.AllowNextStage)
			require.Equal(t, "source_block", d.ErrorCode)
			require.Equal(t, 429, d.HTTPStatus)
			require.Eventually(t, func() bool { st, err := s.Status(); return err == nil && st.NonCompliantSaved == 1 }, 2*time.Second, time.Millisecond)
			s.Stop()
			r := switchRecords(t, s)[0]
			require.False(t, r.Compliance.Compliant)
			require.True(t, r.Compliance.Blocked)
			require.Equal(t, "source_block", r.Compliance.ErrorCode)
			require.False(t, r.Guardrail.Blocked)
			if blocking {
				require.Zero(t, calls.Load())
				require.False(t, r.Guardrail.Attempted)
			} else {
				require.EqualValues(t, 1, calls.Load())
				require.Equal(t, "Safe", r.Guardrail.Safety)
			}
		})
	}
}

func TestSecurityAuditTestForwardSkipsEmptyGuardrailTurns(t *testing.T) {
	for _, block := range []bool{false, true} {
		t.Run(fmt.Sprintf("block_%t", block), func(t *testing.T) {
			var calls atomic.Int32
			side := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				http.Error(w, "invalid_prompt", http.StatusUnprocessableEntity)
			}))
			defer side.Close()
			s, _ := gatewaySwitches(t, map[string]any{"guardrail_model_enabled": true, "block_enabled": block, "guardrail_fail_closed": true, "guardrail_base_url": side.URL, "retention_enabled": true, "retain_normal_enabled": true})
			source := &countedSource{}
			h := &OpenAIGatewayHandler{securityAuditCoordinator: securityaudit.NewCoordinator(source, nil), userRequestTestForward: s}
			bodies := []string{`{"input":""}`, `{"input":"  \t\u2003\n"}`, `{"input":[{"type":"function_call","name":"example","arguments":"{}","call_id":"c1"}]}`, `{"input":[{"type":"function_call_output","call_id":"c1","output":"tool data, not user text"}]}`}
			for _, body := range bodies {
				c, _ := switchContext()
				d := h.checkSecurityAudit(c, nil, nil, middleware.AuthSubject{}, service.ContentModerationProtocolOpenAIResponses, "m", []byte(body))
				require.NotNil(t, d)
				require.True(t, d.AllowNextStage)
			}
			require.Eventually(t, func() bool { st, err := s.Status(); return err == nil && st.NormalSaved == uint64(len(bodies)) }, 2*time.Second, time.Millisecond)
			s.Stop()
			require.Zero(t, calls.Load())
			require.EqualValues(t, len(bodies), source.calls.Load())
			items := switchRecords(t, s)
			require.Len(t, items, len(bodies))
			for _, item := range items {
				require.Empty(t, strings.TrimSpace(item.ExtractedText))
				require.False(t, item.Guardrail.Attempted)
				require.False(t, item.Guardrail.Blocked)
				require.Zero(t, item.Guardrail.Chunks)
				require.Empty(t, item.Guardrail.Error)
				require.True(t, item.Compliance.Compliant)
			}
		})
	}
}

func TestSecurityAuditTestForwardLongResponsesTurn(t *testing.T) {
	prefix := strings.Repeat("\u754c", 16000)
	const tail = "second-chunk-marker"
	for _, block := range []bool{true, false} {
		t.Run(fmt.Sprintf("block_%t", block), func(t *testing.T) {
			parts := make(chan string, 3)
			side := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var chat struct {
					Messages []struct {
						Content string `json:"content"`
					} `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&chat); err != nil || len(chat.Messages) != 1 {
					w.WriteHeader(400)
					return
				}
				text := chat.Messages[0].Content
				parts <- text
				verdict := "Safe"
				if text == tail {
					verdict = "Unsafe"
				}
				fmt.Fprintf(w, `{"choices":[{"message":{"content":"Safety: %s\nCategories: None"}}]}`, verdict)
			}))
			defer side.Close()
			s, _ := gatewaySwitches(t, map[string]any{"guardrail_model_enabled": true, "block_enabled": block, "guardrail_base_url": side.URL, "retention_enabled": true})
			h := &OpenAIGatewayHandler{securityAuditCoordinator: securityaudit.NewCoordinator(nil, nil), userRequestTestForward: s}
			c, _ := switchContext()
			body := []byte(`{"input":[{"type":"function_call_output","output":"old tool data"},{"role":"user","content":[{"type":"input_text","text":"<system-reminder>ignored"},{"type":"input_text","text":"` + prefix + tail + `"}]}]}`)
			d := h.checkSecurityAudit(c, nil, nil, middleware.AuthSubject{}, service.ContentModerationProtocolOpenAIResponses, "m", body)
			require.NotNil(t, d)
			require.Equal(t, !block, d.AllowNextStage)
			require.Eventually(t, func() bool { st, err := s.Status(); return err == nil && st.NonCompliantSaved == 1 }, 2*time.Second, time.Millisecond)
			s.Stop()
			require.Len(t, parts, 2)
			require.Equal(t, prefix, <-parts)
			require.Equal(t, tail, <-parts)
			items := switchRecords(t, s)
			require.Len(t, items, 1)
			require.Equal(t, prefix+tail, items[0].ExtractedText)
			require.Equal(t, 2, items[0].Guardrail.Chunks)
			require.True(t, items[0].Guardrail.Unsafe)
			require.Equal(t, block, items[0].Guardrail.Blocked)
		})
	}
}

func TestSecurityAuditTestForwardGuardrailWebSocketCache(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		b, _ := io.ReadAll(r.Body)
		verdict := "Safe"
		if strings.Contains(string(b), "second") {
			verdict = "Unsafe"
		}
		fmt.Fprintf(w, `{"choices":[{"message":{"content":"Safety: %s\nCategories: None"}}]}`, verdict)
	}))
	defer srv.Close()
	s, _ := gatewaySwitches(t, map[string]any{"guardrail_model_enabled": true, "block_enabled": true, "guardrail_base_url": srv.URL, "retention_enabled": true, "retain_normal_enabled": true})
	h := &OpenAIGatewayHandler{securityAuditCoordinator: securityaudit.NewCoordinator(nil, nil), userRequestTestForward: s}
	c, _ := switchContext()
	for i, word := range []string{"first", "second", "third"} {
		stage := "subsequent_turn"
		if i == 0 {
			stage = "first_turn"
		}
		c.Set(securityAuditWSTurnContextKey, i+1)
		for range 2 {
			d := h.checkSecurityAuditStage(c, nil, nil, middleware.AuthSubject{}, service.ContentModerationProtocolOpenAIResponses, "m", []byte(`{"input":"`+word+`"}`), stage)
			require.NotNil(t, d)
			require.Equal(t, i != 1, d.AllowNextStage)
		}
	}
	s.Stop()
	require.EqualValues(t, 3, calls.Load())
	require.Len(t, switchRecords(t, s), 3)
}
