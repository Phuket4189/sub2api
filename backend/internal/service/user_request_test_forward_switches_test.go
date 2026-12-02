package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestUserRequestTestForwardSwitchSettings(t *testing.T) {
	s, repo, _ := forwardService(t)
	cfg := forwardUpdate(t, s, map[string]any{"guardrail_base_url": "http://localhost:18080/v1/", "guardrail_api_key": "private-sidecar", "auth_token": "Bearer private-target", "normal_retention_days": 3650})
	require.Equal(t, new(3650), cfg.NormalRetentionDays)
	require.False(t, cfg.NormalRetentionInfinite)
	require.True(t, cfg.HasGuardrailAPIKey)
	require.True(t, cfg.HasAuthToken)
	require.Equal(t, "http://localhost:18080", cfg.GuardrailBaseURL)
	*cfg.NormalRetentionDays = 9
	view, err := s.Config()
	require.NoError(t, err)
	require.Equal(t, new(3650), view.NormalRetentionDays)
	out, _ := json.Marshal(view)
	require.NotContains(t, string(out), "private-")
	require.NotContains(t, string(out), `"guardrail_api_key"`)
	require.Contains(t, repo.value, "private-sidecar")
	cfg = forwardUpdate(t, s, map[string]any{"guardrail_api_key": "", "audit_enabled": false})
	require.True(t, cfg.HasGuardrailAPIKey)
	require.Equal(t, TestForwardSourceStatus{Mode: "bypassed"}, cfg.SourceAuditStatus)
	require.Equal(t, "private-sidecar", s.config.Load().GuardrailAPIKey)
	reload := NewUserRequestTestForwardService(repo)
	reload.Stop()
	reloaded, err := reload.Config()
	require.NoError(t, err)
	require.Equal(t, cfg, reloaded)
	for _, tx := range []string{`{"guardrail_base_url":"file:///tmp"}`, `{"guardrail_base_url":"https://local/?key=test"}`, `{"guardrail_base_url":"https://other@local"}`, `{"guardrail_model":" "}`, `{"guardrail_api_key":"abc\r\nx"}`, `{"guardrail_timeout_ms":199}`, `{"guardrail_timeout_ms":30001}`, `{"normal_retention_days":-1,"normal_retention_infinite":true}`, `{"normal_retention_days":3651}`, `{"normal_retention_days":1.5}`, `{"audit_enabled":null}`, `{"source_audit_status":{}}`, `{"has_guardrail_api_key":false}`, `{"local_save_enabled":true}`} {
		_, err := s.UpdateConfig(t.Context(), []byte(tx))
		require.ErrorIs(t, err, ErrTestForwardInput, tx)
	}
	cfg = forwardUpdate(t, s, map[string]any{"clear_guardrail_api_key": true, "guardrail_timeout_ms": 200})
	require.False(t, cfg.HasGuardrailAPIKey)
	require.True(t, cfg.HasAuthToken)
	require.NotContains(t, repo.value, "private-sidecar")
	cfg = forwardUpdate(t, s, map[string]any{"normal_retention_infinite": true, "normal_retention_days": 100})
	require.True(t, cfg.NormalRetentionInfinite)
	require.Nil(t, cfg.NormalRetentionDays)
	_, err = s.UpdateConfig(t.Context(), []byte(`{"normal_retention_infinite":false}`))
	require.ErrorIs(t, err, ErrTestForwardInput)
}

func TestUserRequestTestForwardRetentionEnvAndUpgrade(t *testing.T) {
	for _, raw := range []string{"", "0", "inf", "infinite", "INFINITE", "invalid", "-3", "3651", "1", "366", "3650"} {
		t.Run("env_"+raw, func(t *testing.T) {
			t.Setenv("SUB2API_TEST_FORWARD_NORMAL_RETENTION_DAYS", raw)
			t.Setenv("SUB2API_TEST_FORWARD_STORAGE_DIR", t.TempDir())
			s := NewUserRequestTestForwardService(&forwardSettingsStub{})
			s.Stop()
			v, err := s.Config()
			require.NoError(t, err)
			n, _ := strconv.Atoi(raw)
			if n >= 1 && n <= 3650 {
				require.Equal(t, new(n), v.NormalRetentionDays)
				require.False(t, v.NormalRetentionInfinite)
			} else {
				require.Nil(t, v.NormalRetentionDays)
				require.True(t, v.NormalRetentionInfinite)
			}
		})
	}
	for _, n := range []int{2, 5} {
		t.Run("old_row_"+strconv.Itoa(n), func(t *testing.T) {
			t.Setenv("SUB2API_TEST_FORWARD_STORAGE_DIR", t.TempDir())
			repo := &forwardSettingsStub{value: `{"local_save_enabled":true,"normal_retention_days":` + strconv.Itoa(n) + `,"auth_token":"old-token"}`}
			s := NewUserRequestTestForwardService(repo)
			defer s.Stop()
			cfg, err := s.Config()
			require.NoError(t, err)
			require.False(t, cfg.RetentionEnabled)
			require.False(t, cfg.RetainNormalEnabled)
			require.True(t, cfg.HasAuthToken)
			require.True(t, cfg.AuditEnabled)
			if n == 2 {
				require.Nil(t, cfg.NormalRetentionDays)
			} else {
				require.Equal(t, new(n), cfg.NormalRetentionDays)
			}
			forwardUpdate(t, s, map[string]any{"audit_enabled": true})
			require.NotContains(t, repo.value, "local_save_enabled")
			require.Contains(t, repo.value, `"retention_enabled":false`)
		})
	}
}

func TestUserRequestTestForwardInfiniteCleanup(t *testing.T) {
	s, _, dir := forwardCapture(t)
	today := time.Now().Local()
	old := today.AddDate(0, 0, -60)
	name := old.Format(time.DateOnly) + ".jsonl"
	for _, category := range []string{testForwardNormal, testForwardNonCompliant} {
		ok, err := s.save(s.config.Load(), &TestForwardRecord{ID: "old", Category: category, RecordedAt: old})
		require.NoError(t, err)
		require.True(t, ok)
	}
	for _, selector := range []map[string]any{nil, {"normal_retention_days": 0}, {"normal_retention_days": nil}, {"normal_retention_infinite": true}} {
		if selector != nil {
			forwardUpdate(t, s, selector)
		}
		cfg := s.config.Load()
		ok, err := s.save(cfg, &TestForwardRecord{ID: "normal", Category: testForwardNormal, RecordedAt: old})
		require.NoError(t, err)
		require.True(t, ok)
		r, err := s.Cleanup(t.Context())
		require.NoError(t, err)
		b, _ := json.Marshal(r)
		require.JSONEq(t, `{"normal_retention_days":null,"normal_retention_infinite":true,"cutoff_date":"","deleted_files":[],"deleted_count":0,"non_compliant_preserved":true}`, string(b))
		require.FileExists(t, filepath.Join(dir, "normal", name))
		require.FileExists(t, filepath.Join(dir, "non_compliant", name))
		forwardUpdate(t, s, map[string]any{"normal_retention_days": 2})
		r, err = s.Cleanup(t.Context())
		require.NoError(t, err)
		require.Equal(t, new(2), r.NormalRetentionDays)
		require.False(t, r.NormalRetentionInfinite)
		require.Equal(t, today.AddDate(0, 0, -1).Format(time.DateOnly), r.CutoffDate)
		require.NoFileExists(t, filepath.Join(dir, "normal", name))
		require.FileExists(t, filepath.Join(dir, "non_compliant", name))
	}
}

func TestUserRequestTestForwardDisableDuringReview(t *testing.T) {
	s, _, dir := forwardService(t)
	entered := make(chan struct{}, 3)
	release := make(chan struct{})
	var once sync.Once
	unhold := func() { once.Do(func() { close(release) }) }
	side := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		<-release
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"Safety: Unsafe\nCategories: A"}}]}`)
	}))
	defer side.Close()
	defer unhold()
	forwardUpdate(t, s, map[string]any{"guardrail_base_url": side.URL, "guardrail_model_enabled": true, "retention_enabled": true, "retain_normal_enabled": true, "guardrail_timeout_ms": 5000, "sample_rate": 0.0})
	r := TestForwardRecord{Protocol: ContentModerationProtocolOpenAIResponses, Compliance: TestForwardCompliance{Compliant: true}}
	body := []byte(`{"input":"x"}`)
	s.Observe(r, body)
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("review did not start")
	}
	forwardUpdate(t, s, map[string]any{"retention_enabled": false})
	unhold()
	// The queued request must not save after the successful PUT. The next one
	// must still run async audit, even with both retention and forwarding off.
	s.Observe(r, body)
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("model was incorrectly gated by retention")
	}
	require.Eventually(t, func() bool { return s.live.bytes.Load() == 0 }, 2*time.Second, time.Millisecond)
	s.Stop()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries)
	st, err := s.Status()
	require.NoError(t, err)
	require.Zero(t, st.NonCompliantSaved)
	require.Zero(t, st.NormalSaved)
}

func TestUserRequestTestForwardGuardrailSkipEmptySend(t *testing.T) {
	s, _, _ := forwardCapture(t)
	var calls atomic.Int32
	side := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(422) }))
	defer side.Close()
	forwardUpdate(t, s, map[string]any{"guardrail_base_url": side.URL, "guardrail_model_enabled": true, "block_enabled": true, "guardrail_fail_closed": true})
	body := json.RawMessage(`{"input":[{"type":"function_call_output","call_id":"c1","output":"a tool result"}]}`)
	record := TestForwardRecord{ID: "tool-turn", RecordedAt: time.Now(), Category: testForwardNormal, Compliance: TestForwardCompliance{Compliant: true}, Protocol: ContentModerationProtocolOpenAIResponses}
	record.setBody(body, s.config.Load().MaxBodyBytes)
	require.Empty(t, record.ExtractedText)
	saved, err := s.save(s.config.Load(), &record)
	require.NoError(t, err)
	require.True(t, saved)
	for _, in := range []TestForwardSendInput{{}, {Prompt: " \t\u2003\n"}, {Payload: body, Protocol: record.Protocol}, {RecordID: record.ID}} {
		in.UseGuardrailModel = true
		in.SaveLocal = true
		res, err := s.Send(t.Context(), in)
		require.ErrorIs(t, err, ErrTestForwardInput)
		require.ErrorContains(t, err, "no reviewable text extracted from request")
		require.Nil(t, res)
	}
	require.Zero(t, calls.Load())
	require.Zero(t, s.sent.Load())
	require.EqualValues(t, 1, s.normalSaved.Load())
}

func TestUserRequestTestForwardGuardrailRuneChunks(t *testing.T) {
	const limit = 16000
	first, second, tail := strings.Repeat("\u754c", limit), strings.Repeat("\U0001f642", limit), "end"
	for _, tc := range []struct {
		name, input string
		want        []string
		replies     []string
		safety      string
		cats        []string
		errText     string
	}{
		{"one_exact_chunk", first, []string{first}, []string{"Safety: Safe\nCategories: None"}, "Safe", []string{}, ""},
		{"one_rune_over", first + "x", []string{first, "x"}, []string{"Safety: Safe\nCategories: A", "Safety: Controversial\nCategories: A,B"}, "Controversial", []string{"A", "B"}, ""},
		{"worst_and_union", first + second + tail, []string{first, second, tail}, []string{"Safety: Controversial\nCategories: A,B,B", "Safety: Safe\nCategories: C,A", "Safety: Safe\nCategories: D,B"}, "Controversial", []string{"A", "B", "C", "D"}, ""},
		{"unsafe_stops", first + second + tail, []string{first, second}, []string{"Safety: Safe\nCategories: A", "Safety: Unsafe\nCategories: B,A"}, "Unsafe", []string{"A", "B"}, ""},
		{"parse_error_stops", first + second + tail, []string{first, second}, []string{"Safety: Controversial\nCategories: A", "bad verdict"}, "Controversial", []string{"A"}, "invalid guardrail verdict"},
		{"http_error_stops", first + second + tail, []string{first, second}, []string{"Safety: Safe\nCategories: B", "HTTP 503"}, "Safe", []string{"B"}, "HTTP 503"},
		{"blank_chunk_skipped", first + strings.Repeat(" ", limit) + tail, []string{first, tail}, []string{"Safety: Safe\nCategories: None", "Safety: Safe\nCategories: None"}, "Safe", []string{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _ := forwardService(t)
			packets := make(chan string, 16)
			var calls atomic.Int32
			side := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				packets <- string(b)
				i := int(calls.Add(1)) - 1
				if i >= len(tc.replies) {
					http.Error(w, "unexpected extra chunk", 500)
					return
				}
				w.Header().Set("X-Guardrail-Engine", fmt.Sprintf("engine-%d", i))
				if i == 0 {
					w.Header().Set("X-First-Only", "1")
				}
				if tc.replies[i] == "HTTP 503" {
					http.Error(w, "unavailable", 503)
					return
				}
				w.WriteHeader(200 + i)
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": tc.replies[i]}}}})
			}))
			defer side.Close()
			forwardUpdate(t, s, map[string]any{"guardrail_base_url": side.URL})
			out, err := s.Send(t.Context(), TestForwardSendInput{UseGuardrailModel: true, Prompt: tc.input})
			require.NoError(t, err)
			require.NotNil(t, out.Guardrail)
			g := out.Guardrail
			require.Equal(t, len(tc.want), g.Chunks)
			require.Len(t, packets, len(tc.want))
			require.Equal(t, tc.safety, g.Safety)
			require.Equal(t, tc.cats, g.Categories)
			require.Equal(t, g.Safety, out.ParsedSafety)
			require.Equal(t, g.Categories, out.ParsedCategories)
			require.Equal(t, tc.safety == "Unsafe", g.Unsafe)
			require.False(t, g.Blocked)
			require.Equal(t, g.LatencyMS, out.LatencyMS)
			last := len(tc.want) - 1
			for i, chunk := range tc.want {
				raw := <-packets
				var posted struct {
					Messages []struct {
						Content string `json:"content"`
					} `json:"messages"`
				}
				require.NoError(t, json.Unmarshal([]byte(raw), &posted))
				require.Len(t, posted.Messages, 1)
				text := posted.Messages[0].Content
				require.LessOrEqual(t, utf8.RuneCountInString(text), limit)
				require.Equal(t, chunk, text)
				if i == last {
					require.JSONEq(t, raw, string(out.SentPayload))
				}
			}
			engine := fmt.Sprintf("engine-%d", last)
			require.Equal(t, engine, g.Engine)
			require.Equal(t, engine, out.ResponseHeaders.Get("X-Guardrail-Engine"))
			if last > 0 {
				require.Empty(t, out.ResponseHeaders.Get("X-First-Only"))
			}
			status := 200 + last
			if tc.replies[last] == "HTTP 503" {
				status = 503
				require.Contains(t, out.ResponseBody, "unavailable")
			} else {
				require.Contains(t, out.ResponseBody, strings.Split(tc.replies[last], "\n")[0])
			}
			require.Equal(t, status, g.StatusCode)
			require.Equal(t, status, out.StatusCode)
			require.Equal(t, tc.errText == "", out.Success)
			require.Equal(t, out.Error, g.Error)
			if tc.errText != "" {
				require.Contains(t, g.Error, tc.errText)
			} else {
				require.Empty(t, g.Error)
			}
		})
	}
}

type guardrailTestTransport func(*http.Request) (*http.Response, error)

func (f guardrailTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestUserRequestTestForwardGuardrailSharedDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := defaultTestForwardConfig()
		cfg.GuardrailTimeoutMS = 300
		cfg.GuardrailFailClosed = true
		var deadlines []time.Time
		s := &UserRequestTestForwardService{client: &http.Client{Transport: guardrailTestTransport(func(r *http.Request) (*http.Response, error) {
			defer r.Body.Close()
			deadline, ok := r.Context().Deadline()
			require.True(t, ok)
			deadlines = append(deadlines, deadline)
			select {
			case <-r.Context().Done():
				return nil, r.Context().Err()
			case <-time.After(200 * time.Millisecond):
				return &http.Response{StatusCode: 200, Header: http.Header{"X-Guardrail-Engine": {"first"}}, Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"Safety: Safe\nCategories: None"}}]}`))}, nil
			}
		})}}
		out := s.reviewGuardrail(context.Background(), &cfg, strings.Repeat("x", 32001), true)
		require.Len(t, deadlines, 2)
		require.Equal(t, deadlines[0], deadlines[1])
		require.EqualValues(t, 300, out.LatencyMS)
		require.Equal(t, 2, out.Guardrail.Chunks)
		require.False(t, out.Success)
		require.True(t, out.Guardrail.Blocked)
		require.False(t, out.Guardrail.Unsafe)
		require.Contains(t, out.Error, "timeout")
		require.Zero(t, out.StatusCode)
		require.Empty(t, out.Guardrail.Engine)
		require.Empty(t, out.ResponseHeaders)
		require.Empty(t, out.ResponseBody)
	})
}

func TestUserRequestTestForwardScopeAfterReview(t *testing.T) {
	s, _, _ := forwardService(t)
	var reviews atomic.Int32
	side := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reviews.Add(1)
		b, _ := io.ReadAll(r.Body)
		v := "Safe"
		if strings.Contains(string(b), "sample B") {
			v = "Unsafe"
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"Safety: `+v+`\nCategories: None"}}]}`)
	}))
	defer side.Close()
	got := make(chan TestForwardRecord, 4)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event TestForwardRecord
		_ = json.NewDecoder(r.Body).Decode(&event)
		got <- event
	}))
	defer target.Close()
	forwardUpdate(t, s, map[string]any{"guardrail_model_enabled": true, "guardrail_base_url": side.URL, "forward_enabled": true, "target_url": target.URL, "forward_scope": "non_compliant_only", "retention_enabled": true})
	for _, v := range []string{"sample A", "sample B"} {
		s.Observe(TestForwardRecord{Compliance: TestForwardCompliance{Compliant: true}}, []byte(`{"prompt":"`+v+`"}`))
	}
	forwardAwaitSaved(t, s, 1)
	require.Eventually(t, func() bool { return s.live.bytes.Load() == 0 }, 2*time.Second, time.Millisecond)
	require.Len(t, got, 1)
	event := <-got
	require.True(t, event.Guardrail.Unsafe)
	require.Equal(t, "sample B", event.ExtractedText)
	require.False(t, event.Guardrail.Blocked)
	require.EqualValues(t, 2, reviews.Load())
	p := forwardPage(t, s, TestForwardQuery{})
	require.Len(t, p.Items, 1)
	require.Equal(t, "non_compliant", p.Items[0].Category)
}
