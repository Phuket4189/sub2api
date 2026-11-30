package service

import (
	"encoding/json"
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
	"time"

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
