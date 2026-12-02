package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type forwardSettingsStub struct {
	SettingRepository
	value  string
	setErr error
}

func (r *forwardSettingsStub) GetValue(_ context.Context, key string) (string, error) {
	if key != SettingKeyUserRequestTestForward || r.value == "" {
		return "", ErrSettingNotFound
	}
	return r.value, nil
}
func (r *forwardSettingsStub) Set(_ context.Context, key, value string) error {
	if r.setErr != nil {
		return r.setErr
	}
	if key != SettingKeyUserRequestTestForward {
		return errors.New("wrong setting")
	}
	r.value = value
	return nil
}

func forwardService(t *testing.T) (*UserRequestTestForwardService, *forwardSettingsStub, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("SUB2API_TEST_FORWARD_STORAGE_DIR", dir)
	t.Setenv("SUB2API_TEST_FORWARD_NORMAL_RETENTION_DAYS", "")
	repo := &forwardSettingsStub{}
	s := NewUserRequestTestForwardService(repo)
	t.Cleanup(s.Stop)
	require.Eventually(t, func() bool { return s.lastCleanup.Load() != nil }, 3*time.Second, time.Millisecond)
	return s, repo, dir
}
func forwardCapture(t *testing.T) (*UserRequestTestForwardService, *forwardSettingsStub, string) {
	t.Helper()
	s, repo, dir := forwardService(t)
	forwardUpdate(t, s, map[string]any{"retention_enabled": true, "retain_normal_enabled": true})
	return s, repo, dir
}
func forwardUpdate(t *testing.T, s *UserRequestTestForwardService, v map[string]any) TestForwardConfigView {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	cfg, err := s.UpdateConfig(t.Context(), raw)
	require.NoError(t, err)
	return cfg
}
func forwardAwaitSaved(t *testing.T, s *UserRequestTestForwardService, n uint64) {
	t.Helper()
	require.Eventually(t, func() bool { return s.normalSaved.Load()+s.nonCompliantSaved.Load() == n }, 5*time.Second, time.Millisecond)
}
func forwardPage(t *testing.T, s *UserRequestTestForwardService, q TestForwardQuery) *TestForwardPage {
	t.Helper()
	if q.Limit == 0 {
		q.Limit = 50
	}
	p, err := s.Records(t.Context(), q)
	require.NoError(t, err)
	return p
}

func TestUserRequestTestForwardConfig(t *testing.T) {
	s, repo, dir := forwardService(t)
	cfg, err := s.Config()
	require.NoError(t, err)
	require.False(t, cfg.ForwardEnabled)
	require.True(t, cfg.AuditEnabled)
	require.False(t, cfg.GuardrailModelEnabled)
	require.False(t, cfg.BlockEnabled)
	require.False(t, cfg.RetentionEnabled)
	require.False(t, cfg.RetainNormalEnabled)
	require.True(t, cfg.NormalRetentionInfinite)
	require.Nil(t, cfg.NormalRetentionDays)
	require.Equal(t, "http://127.0.0.1:18080", cfg.GuardrailBaseURL)
	require.Equal(t, "scheme1-guardrail", cfg.GuardrailModel)
	require.Equal(t, 3000, cfg.GuardrailTimeoutMS)
	require.False(t, cfg.GuardrailFailClosed)
	require.Equal(t, dir, cfg.EffectiveStorageDir)
	require.Equal(t, "raw_envelope", cfg.TargetMode)
	require.Equal(t, "scheme1-guardrail", cfg.TargetModel)
	require.Equal(t, "all", cfg.ForwardScope)
	require.Equal(t, 1.0, cfg.SampleRate)
	require.Equal(t, 3000, cfg.TimeoutMS)
	require.Equal(t, 8, cfg.MaxConcurrency)
	require.Equal(t, 262144, cfg.MaxBodyBytes)
	cfg = forwardUpdate(t, s, map[string]any{"target_url": "http://localhost:10001/guard", "forward_enabled": true, "auth_token": "Bearer private", "extra_headers": map[string]string{"X-First": "a"}, "protocols": []string{"chat"}})
	raw, _ := json.Marshal(cfg)
	require.NotContains(t, string(raw), `"auth_token"`)
	require.NotContains(t, string(raw), "private")
	require.True(t, cfg.HasAuthToken)
	cfg.ExtraHeaders["X-First"] = "not shared"
	cfg.Protocols[0] = "not shared"
	cfg, err = s.Config()
	require.NoError(t, err)
	require.Equal(t, "chat", cfg.Protocols[0])
	require.Equal(t, "a", cfg.ExtraHeaders["X-First"])
	cfg = forwardUpdate(t, s, map[string]any{"auth_token": "", "extra_headers": map[string]string{"X-Second": "v"}, "sample_rate": 0.0})
	require.True(t, cfg.HasAuthToken)
	require.Len(t, cfg.ExtraHeaders, 1)
	require.Contains(t, repo.value, "Bearer private")
	for _, raw := range []string{`{"target_url":""}`, `{"target_url":"file:///bad"}`, `{"target_url":"http://:123"}`, `{"target_mode":"bad"}`, `{"auth_header_name":"X-Test\nX"}`, `{"auth_token":"split\r\n"}`, `{"extra_headers":{"bad name":"x"}}`, `{"extra_headers":{"X-Test":"x\ny"}}`, `{"extra_headers":{"Transfer-Encoding":"chunked"}}`, `{"timeout_ms":199}`, `{"timeout_ms":30001}`, `{"max_body_bytes":999}`, `{"max_body_bytes":2097153}`, `{"sample_rate":1.1}`, `{"sample_rate":-1}`, `{"forward_scope":"other"}`, `{"max_concurrency":0}`, `{"max_concurrency":65}`, `{"normal_retention_days":-1}`, `{"normal_retention_days":3651}`, `{"unknown":true}`, `[]`, `{"protocols":null}`} {
		_, err := s.UpdateConfig(t.Context(), json.RawMessage(raw))
		require.ErrorIs(t, err, ErrTestForwardInput, raw)
	}
	repo.setErr = errors.New("unavailable")
	_, err = s.UpdateConfig(t.Context(), json.RawMessage(`{"clear_auth_token":true}`))
	require.ErrorIs(t, err, repo.setErr)
	require.NotEmpty(t, s.config.Load().AuthToken)
	repo.setErr = nil
	t.Setenv("SUB2API_TEST_FORWARD_NORMAL_RETENTION_DAYS", "5")
	newService := NewUserRequestTestForwardService(repo)
	newService.Stop()
	cfg, err = newService.Config()
	require.NoError(t, err)
	require.True(t, cfg.HasAuthToken)
	require.Nil(t, cfg.NormalRetentionDays)
	cfg = forwardUpdate(t, s, map[string]any{"clear_auth_token": true})
	require.False(t, cfg.HasAuthToken)
	require.NotContains(t, repo.value, "private")
	t.Setenv("SUB2API_TEST_FORWARD_STORAGE_DIR", "")
	data := t.TempDir()
	t.Setenv("DATA_DIR", data)
	first := NewUserRequestTestForwardService(&forwardSettingsStub{})
	first.Stop()
	cfg, err = first.Config()
	require.NoError(t, err)
	require.Equal(t, new(5), cfg.NormalRetentionDays)
	require.Equal(t, filepath.Join(data, "test-forward-requests"), cfg.EffectiveStorageDir)
}

func TestUserRequestTestForwardCalendarRetention(t *testing.T) {
	for _, days := range []int{2, 5, 1} {
		t.Run(strconv.Itoa(days), func(t *testing.T) {
			s, _, dir := forwardCapture(t)
			cfg := *s.config.Load()
			cfg.NormalRetentionDays = new(days)
			now := time.Date(2026, 11, 30, 0, 5, 0, 0, time.Local)
			for _, category := range []string{testForwardNormal, testForwardNonCompliant} {
				for _, age := range []int{0, 1, 2, 3, 4, 5, 35} {
					r := TestForwardRecord{ID: strconv.Itoa(age), RecordedAt: now.AddDate(0, 0, -age), Category: category}
					saved, err := s.save(&cfg, &r)
					require.NoError(t, err)
					require.True(t, saved)
				}
			}
			for _, name := range []string{"2026-02-31.jsonl", "2026-1-01.jsonl", "2025-01-01.jsonl.bak", "extra.jsonl"} {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "normal", name), []byte("unrelated"), 0600))
			}
			res, err := s.cleanNormal(t.Context(), &cfg, now)
			require.NoError(t, err)
			require.True(t, res.NonCompliantPreserved)
			require.Equal(t, now.AddDate(0, 0, 1-days).Format(time.DateOnly), res.CutoffDate)
			require.Len(t, res.DeletedFiles, 7-days)
			if days == 2 {
				require.Equal(t, "2026-11-29", res.CutoffDate)
			}
			for _, age := range []int{0, 1, 2, 3, 4, 5, 35} {
				date := now.AddDate(0, 0, -age).Format(time.DateOnly) + ".jsonl"
				require.FileExists(t, filepath.Join(dir, "non_compliant", date))
				if age >= days {
					require.NoFileExists(t, filepath.Join(dir, "normal", date))
				} else {
					require.FileExists(t, filepath.Join(dir, "normal", date))
				}
			}
			require.FileExists(t, filepath.Join(dir, "normal", "2026-02-31.jsonl"))
			require.FileExists(t, filepath.Join(dir, "normal", "2025-01-01.jsonl.bak"))
			require.FileExists(t, filepath.Join(dir, "normal", "extra.jsonl"))
		})
	}
}

func TestUserRequestTestForwardAutomaticCleanup(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SUB2API_TEST_FORWARD_STORAGE_DIR", dir)
	t.Setenv("SUB2API_TEST_FORWARD_NORMAL_RETENTION_DAYS", "5")
	require.NoError(t, os.Mkdir(filepath.Join(dir, "normal"), 0700))
	name := func(age int) string {
		return filepath.Join(dir, "normal", time.Now().AddDate(0, 0, -age).Format(time.DateOnly)+".jsonl")
	}
	for _, age := range []int{1, 4, 5} {
		require.NoError(t, os.WriteFile(name(age), nil, 0600))
	}
	s := NewUserRequestTestForwardService(&forwardSettingsStub{})
	t.Cleanup(s.Stop)
	require.Eventually(t, func() bool { return s.lastCleanup.Load() != nil }, time.Second, time.Millisecond)
	require.NoFileExists(t, name(5))
	require.FileExists(t, name(4))
	forwardUpdate(t, s, map[string]any{"normal_retention_days": 1})
	require.Eventually(t, func() bool {
		last := s.lastCleanup.Load()
		return last.NormalRetentionDays != nil && *last.NormalRetentionDays == 1
	}, time.Second, time.Millisecond)
	require.NoFileExists(t, name(1))
	require.NoFileExists(t, name(4))
}

func TestUserRequestTestForwardLiveModesAndFilters(t *testing.T) {
	for _, mode := range []string{testForwardRaw, testForwardGuardrail} {
		t.Run(mode, func(t *testing.T) {
			s, _, _ := forwardCapture(t)
			type packet struct {
				body   []byte
				header http.Header
			}
			received := make(chan packet, 8)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				received <- packet{body, r.Header.Clone()}
				_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"Safety: Unsafe\nCategories: A, B"}}]}`)
			}))
			defer srv.Close()
			forwardUpdate(t, s, map[string]any{"forward_enabled": true, "target_url": srv.URL, "target_mode": mode, "extra_headers": map[string]string{"X-Test": "probe"}, "auth_token": "Bearer test", "protocols": []string{ContentModerationProtocolOpenAIChat}, "forward_scope": "non_compliant_only", "max_body_bytes": 1024})
			body := []byte(`{"padding":"` + strings.Repeat("a", 1100) + `","messages":[{"role":"user","content":"test text"}]}`)
			gid := int64(7)
			r := TestForwardRecord{Protocol: ContentModerationProtocolOpenAIChat, GroupID: &gid, Compliance: TestForwardCompliance{Flagged: true}}
			s.Observe(r, body)
			gid = 8
			body[0] = '!'
			r.Protocol = "different"
			s.Observe(r, body)
			r.Protocol = ContentModerationProtocolOpenAIChat
			r.Compliance = TestForwardCompliance{Compliant: true}
			s.Observe(r, body)
			forwardAwaitSaved(t, s, 3)
			require.Len(t, received, 1)
			p := <-received
			require.Equal(t, "Bearer test", p.header.Get("Authorization"))
			require.Equal(t, "probe", p.header.Get("X-Test"))
			require.Equal(t, "application/json", p.header.Get("Content-Type"))
			if mode == testForwardRaw {
				var v TestForwardRecord
				require.NoError(t, json.Unmarshal(p.body, &v))
				require.Equal(t, "non_compliant", v.Category)
				require.Equal(t, int64(7), *v.GroupID)
				require.True(t, v.BodyTruncated)
				require.Len(t, v.RawBody, 1024)
				require.Equal(t, "test text", v.ExtractedText)
				require.NotContains(t, string(p.body), `"forward"`)
			} else {
				require.JSONEq(t, `{"model":"scheme1-guardrail","stream":false,"temperature":0,"messages":[{"role":"user","content":"test text"}]}`, string(p.body))
			}
			page := forwardPage(t, s, TestForwardQuery{Category: "non_compliant"})
			require.Len(t, page.Items, 2)
			var result *TestForwardDelivery
			for _, item := range page.Items {
				if item.Forward != nil {
					result = item.Forward
				}
			}
			require.NotNil(t, result)
			require.True(t, result.Success)
			if mode == testForwardGuardrail {
				require.Equal(t, "Unsafe", result.ParsedSafety)
				require.Equal(t, []string{"A", "B"}, result.ParsedCategories)
			}
			forwardUpdate(t, s, map[string]any{"forward_scope": "normal_only", "protocols": []string{}})
			s.Observe(r, body)
			r.Compliance.Compliant = false
			s.Observe(r, body)
			forwardAwaitSaved(t, s, 5)
			require.Len(t, received, 1)
			<-received
			forwardUpdate(t, s, map[string]any{"forward_scope": "all", "sample_rate": 0.0})
			s.Observe(r, body)
			forwardAwaitSaved(t, s, 6)
			require.Empty(t, received)
			st, err := s.Status()
			require.NoError(t, err)
			require.Equal(t, uint64(6), st.TotalObserved)
			require.Equal(t, uint64(4), st.NonCompliantSaved)
			require.Equal(t, uint64(2), st.ForwardSucceeded)
			require.Positive(t, st.TotalDiskBytes)
		})
	}
}

func TestUserRequestTestForwardNonBlocking(t *testing.T) {
	s, _, _ := forwardCapture(t)
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
	}))
	defer srv.Close()
	defer once.Do(func() { close(release) })
	forwardUpdate(t, s, map[string]any{"forward_enabled": true, "target_url": srv.URL, "max_concurrency": 1, "timeout_ms": 30000})
	r := TestForwardRecord{Compliance: TestForwardCompliance{Flagged: true}}
	s.Observe(r, nil)
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("target not reached")
	}
	done := make(chan struct{})
	go func() {
		for i := 0; i < cap(s.live.jobs)+1; i++ {
			s.Observe(r, nil)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("gateway blocked on target")
	}
	// The saturated forwarding queue spilled into local-only capture.
	require.Eventually(t, func() bool { return s.nonCompliantSaved.Load() == 1 }, time.Second, time.Millisecond)
	require.Equal(t, uint64(1), s.dropped.Load())
	require.Empty(t, entered)
	once.Do(func() { close(release) })
	s.Stop()
	require.Equal(t, uint64(cap(s.live.jobs)+2), s.nonCompliantSaved.Load())
}

func TestUserRequestTestForwardFailureIsolation(t *testing.T) {
	s, _, dir := forwardCapture(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	forwardUpdate(t, s, map[string]any{"forward_enabled": true, "target_url": srv.URL, "timeout_ms": 200})
	s.Observe(TestForwardRecord{}, []byte(`{"prompt":"test"}`))
	forwardAwaitSaved(t, s, 1)
	page := forwardPage(t, s, TestForwardQuery{})
	require.NotNil(t, page.Items[0].Forward)
	require.False(t, page.Items[0].Forward.Success)
	require.NotEmpty(t, page.Items[0].Forward.Error)
	bad := filepath.Join(dir, "not-a-dir")
	require.NoError(t, os.WriteFile(bad, nil, 0600))
	forwardUpdate(t, s, map[string]any{"local_storage_dir": bad})
	s.Observe(TestForwardRecord{}, nil)
	require.Eventually(t, func() bool { return s.saveErrors.Load() == 1 }, 3*time.Second, time.Millisecond)
	require.Equal(t, uint64(2), s.failed.Load())
}

func TestUserRequestTestForwardProbeReadinessV4(t *testing.T) {
	const bundle = "df659842b1b3b76fa47e81d6a9583eb3fb163e93076d868c036fefaf22e075ea"
	const key = "probe-credential"
	const v4 = `{"status":"ok","engine_mode":"custom_mdeberta","model_id":"scheme1-guardrail","format_version":2,"backbone":"mmbert-small","selected_variant":"emb_int8_ext","operating_point":"recall_tuned_v3","bundle_sha256":"` + bundle + `","ort_providers":["CPUExecutionProvider"],"ort_sessions":1,"intra_op_threads":4,"golden_check_passed":true}`
	for _, tc := range []struct {
		name, health, header, engine string
		ready                        bool
	}{
		{"v4_bundle", v4, "", "custom_mdeberta", true},
		{"status_unavailable", `{"ready":true,"status":"unavailable","golden_check_passed":true}`, "", "models-engine", false},
		{"golden_failed", `{"ready":true,"status":"ok","golden_check_passed":false}`, "", "models-engine", false},
		{"legacy_not_ready", `{"ready":false,"status":"ok"}`, "", "models-engine", false},
		{"legacy_engine", `{"ready":true,"engine":"v2"}`, "", "v2", true},
		{"legacy_bare_2xx", "ok", "", "models-engine", true},
		{"engine_before_mode", `{"status":" Ok ","engine":"v2","engine_mode":"fallback"}`, "", "v2", true},
		{"header_before_engine", `{"engine":"v2","engine_mode":"fallback"}`, "header-engine", "header-engine", true},
		{"redact", `{"engine_mode":"` + key + `","backbone":"` + key + `","selected_variant":"` + key + `","operating_point":"` + key + `","bundle_sha256":"` + key + `","ort_providers":["` + key + `"]}`, "", "[redacted]", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _ := forwardService(t)
			requests := make(chan string, 2)
			side := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- r.Method + " " + r.URL.Path
				if r.Header.Get("Authorization") != "Bearer "+key {
					w.WriteHeader(401)
					return
				}
				switch r.URL.Path {
				case "/readyz":
					w.Header().Set("X-Guardrail-Engine", tc.header)
					_, _ = io.WriteString(w, tc.health)
				case "/v1/models":
					w.Header().Set("X-Guardrail-Engine", "models-engine")
					_, _ = io.WriteString(w, `{"data":[{"id":"scheme1-guardrail"}]}`)
				default:
					w.WriteHeader(404)
				}
			}))
			defer side.Close()
			out, err := s.ProbeGuardrail(t.Context(), TestForwardProbeInput{BaseURL: new(side.URL + "/v1/"), APIKey: new(key)})
			require.NoError(t, err)
			require.Len(t, requests, 2)
			require.Equal(t, "GET /readyz", <-requests)
			require.Equal(t, "GET /v1/models", <-requests)
			require.Equal(t, tc.ready, out.Ready)
			require.Equal(t, tc.ready, out.Success)
			require.Equal(t, tc.ready, out.Error == "")
			require.Equal(t, tc.engine, out.Engine)
			require.Equal(t, 200, out.ReadyStatusCode)
			require.Equal(t, 200, out.ModelsStatusCode)
			require.True(t, out.ModelAvailable)
			encoded, err := json.Marshal(out)
			require.NoError(t, err)
			require.NotContains(t, string(encoded), key)
			switch tc.name {
			case "v4_bundle":
				require.Equal(t, 2, out.FormatVersion)
				require.Equal(t, "mmbert-small", out.Backbone)
				require.Equal(t, "emb_int8_ext", out.SelectedVariant)
				require.Equal(t, "recall_tuned_v3", out.OperatingPoint)
				require.Equal(t, bundle, out.BundleSHA256)
				require.Equal(t, 1, out.ORTSessions)
				require.Equal(t, []string{"CPUExecutionProvider"}, out.ORTProviders)
				require.Equal(t, new(true), out.GoldenCheckPassed)
			case "golden_failed":
				require.Contains(t, string(encoded), `"golden_check_passed":false`)
			case "legacy_engine", "legacy_bare_2xx":
				for _, field := range []string{"format_version", "backbone", "selected_variant", "operating_point", "bundle_sha256", "ort_sessions", "ort_providers", "golden_check_passed"} {
					require.NotContains(t, string(encoded), `"`+field+`"`)
				}
			case "redact":
				for _, value := range []string{out.Backbone, out.SelectedVariant, out.OperatingPoint, out.BundleSHA256, out.ORTProviders[0]} {
					require.Equal(t, "[redacted]", value)
				}
			}
		})
	}
}

func TestUserRequestTestForwardArchiveIsolation(t *testing.T) {
	s, _, dir := forwardCapture(t)
	forwardUpdate(t, s, map[string]any{"normal_retention_days": 2})
	cfg := s.config.Load()
	old := TestForwardRecord{ID: "old", Category: testForwardNonCompliant, RecordedAt: time.Now().AddDate(0, 0, -40)}
	saved, err := s.save(cfg, &old)
	require.NoError(t, err)
	require.True(t, saved)
	name := old.RecordedAt.Format(time.DateOnly) + ".jsonl"
	preserved := filepath.Join(dir, testForwardNonCompliant, name)
	before, err := os.ReadFile(preserved)
	require.NoError(t, err)
	if err := os.Symlink(filepath.Join(dir, testForwardNonCompliant), filepath.Join(dir, testForwardNormal)); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	_, err = s.Cleanup(t.Context())
	require.Error(t, err)
	f, _, err := s.Export(testForwardNormal, old.RecordedAt.Format(time.DateOnly))
	if f != nil {
		f.Close()
	}
	require.Error(t, err)
	after, err := os.ReadFile(preserved)
	require.NoError(t, err)
	require.True(t, bytes.Equal(before, after))
}
