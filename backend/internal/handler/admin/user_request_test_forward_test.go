package admin

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type testForwardHTTPSettings struct {
	service.SettingRepository
	value string
}

func (r *testForwardHTTPSettings) GetValue(context.Context, string) (string, error) {
	if r.value == "" {
		return "", service.ErrSettingNotFound
	}
	return r.value, nil
}
func (r *testForwardHTTPSettings) Set(_ context.Context, _ string, value string) error {
	r.value = value
	return nil
}

type forwardHTTPClient struct{ router *gin.Engine }

func (client forwardHTTPClient) call(t *testing.T, method, path, body string, code int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/api/v1/admin/test-forward"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	client.router.ServeHTTP(w, req)
	require.Equal(t, code, w.Code, w.Body.String())
	return w
}
func testForwardHTTP(t *testing.T) (forwardHTTPClient, *service.UserRequestTestForwardService) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("SUB2API_TEST_FORWARD_NORMAL_RETENTION_DAYS", "")
	t.Setenv("SUB2API_TEST_FORWARD_STORAGE_DIR", t.TempDir())
	svc := service.NewUserRequestTestForwardService(&testForwardHTTPSettings{})
	t.Cleanup(svc.Stop)
	h := NewUserRequestTestForwardHandler(svc)
	r := gin.New()
	g := r.Group("/api/v1/admin/test-forward")
	g.GET("/config", h.Config)
	g.PUT("/config", h.UpdateConfig)
	g.GET("/status", h.Status)
	g.POST("/send", h.Send)
	g.POST("/guardrail/probe", h.ProbeGuardrail)
	g.GET("/records", h.Records)
	g.GET("/records/export", h.Export)
	g.POST("/cleanup", h.Cleanup)
	return forwardHTTPClient{r}, svc
}

func TestUserRequestTestForwardSendAndReplay(t *testing.T) {
	client, _ := testForwardHTTP(t)
	type packet struct {
		body   string
		header http.Header
	}
	packets := make(chan packet, 10)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		packets <- packet{string(body), r.Header.Clone()}
		w.Header().Set("X-Result", "yes")
		w.WriteHeader(201)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"Safety: Safe\nCategories: None"}}]}`)
	}))
	defer target.Close()
	w := client.call(t, "PUT", "/config", `{"retention_enabled":true,"retain_normal_enabled":true,"target_url":"`+target.URL+`","auth_token":"Bearer private"}`, 200)
	require.NotContains(t, w.Body.String(), "private")
	w = client.call(t, "GET", "/config", "", 200)
	require.True(t, gjson.Get(w.Body.String(), "data.has_auth_token").Bool())
	require.False(t, gjson.Get(w.Body.String(), "data.auth_token").Exists())
	// One-shots work with live forwarding off. save_local is explicit and off by default.
	w = client.call(t, "POST", "/send", `{"prompt":"first prompt","protocol":"openai_chat_completions","model":"test-model","endpoint":"/test","save_local":true}`, 200)
	data := gjson.Get(w.Body.String(), "data")
	id := data.Get("record_id").String()
	require.NotEmpty(t, id)
	require.True(t, data.Get("success").Bool())
	require.Equal(t, int64(201), data.Get("status_code").Int())
	require.Equal(t, "yes", data.Get("response_headers.X-Result.0").Str)
	require.Equal(t, "first prompt", data.Get("sent_payload.extracted_text").Str)
	p := <-packets
	require.JSONEq(t, data.Get("sent_payload").Raw, p.body)
	require.Equal(t, "Bearer private", p.header.Get("Authorization"))
	w = client.call(t, "POST", "/send", `{"record_id":"`+id+`","target_mode":"guardrail_openai","target_model":"new-model"}`, 200)
	data = gjson.Get(w.Body.String(), "data")
	require.Equal(t, "Safe", data.Get("parsed_safety").Str)
	require.Empty(t, data.Get("parsed_categories").Array())
	require.Equal(t, id, data.Get("record_id").Str)
	p = <-packets
	require.JSONEq(t, `{"model":"new-model","stream":false,"messages":[{"role":"user","content":"first prompt"}],"temperature":0}`, p.body)
	w = client.call(t, "POST", "/send", `{"payload":{"messages":[{"role":"user","content":"second prompt"}]},"target_mode":"guardrail_openai"}`, 200)
	require.Equal(t, "second prompt", gjson.Get(w.Body.String(), "data.sent_payload.messages.0.content").Str)
	<-packets
	w = client.call(t, "POST", "/send", `{"record_id":"`+id+`","save_local":true}`, 200)
	newID := gjson.Get(w.Body.String(), "data.record_id").Str
	require.NotEqual(t, id, newID)
	require.NotEmpty(t, newID)
	p = <-packets
	require.False(t, gjson.Get(p.body, "forward").Exists())
	require.Equal(t, id, gjson.Get(p.body, "id").Str)
	for _, body := range []string{`{}`, `null`, `{"prompt":"a","payload":{}}`, `{"prompt":"p","target_mode":"bad"}`, `{"prompt":"p","target_url":"file:///bad"}`, `{"prompt":"p","timeout_ms":0}`, `{"prompt":"p"} trailing`} {
		client.call(t, "POST", "/send", body, 400)
	}
	client.call(t, "POST", "/send", `{"record_id":"missing"}`, 404)
	client.call(t, "PUT", "/config", `{"normal_retention_days":3651}`, 400)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		packets <- packet{header: r.Header.Clone()}
		w.WriteHeader(503)
	}))
	defer other.Close()
	w = client.call(t, "POST", "/send", `{"prompt":"p","target_url":"`+other.URL+`"}`, 200)
	require.False(t, gjson.Get(w.Body.String(), "data.success").Bool())
	require.Equal(t, int64(503), gjson.Get(w.Body.String(), "data.status_code").Int())
	require.Empty(t, (<-packets).header.Get("Authorization"))
	w = client.call(t, "GET", "/records", "", 200)
	require.Equal(t, int64(2), gjson.Get(w.Body.String(), "data.total").Int())
	require.Equal(t, newID, gjson.Get(w.Body.String(), "data.items.0.id").Str)
}

func TestUserRequestTestForwardProbeAndConfiguredSidecar(t *testing.T) {
	client, _ := testForwardHTTP(t)
	type packet struct{ method, path, auth, body string }
	calls := make(chan packet, 16)
	side := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		calls <- packet{r.Method, r.URL.Path, r.Header.Get("Authorization"), string(b)}
		w.Header().Set("X-Guardrail-Engine", "probe-engine")
		switch r.URL.Path {
		case "/readyz":
			_, _ = io.WriteString(w, `{"ready":true}`)
		case "/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"scheme1-guardrail"},{"id":"another"}]}`)
		case "/v1/chat/completions":
			w.Header().Set("X-Echo", r.Header.Get("Authorization"))
			v := "Safe"
			if strings.Contains(string(b), "sample B") {
				v = "Unsafe"
			}
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"Safety: `+v+`\nCategories: None"}}]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer side.Close()
	cfg := client.call(t, "GET", "/config", "", 200).Body.String()
	for _, key := range []string{"guardrail_model_enabled", "block_enabled", "retention_enabled", "retain_normal_enabled", "forward_enabled"} {
		require.Equal(t, "false", gjson.Get(cfg, "data."+key).Raw)
	}
	require.Equal(t, "true", gjson.Get(cfg, "data.audit_enabled").Raw)
	require.Equal(t, "null", gjson.Get(cfg, "data.normal_retention_days").Raw)
	require.True(t, gjson.Get(cfg, "data.normal_retention_infinite").Bool())
	put := client.call(t, "PUT", "/config", `{"guardrail_base_url":"`+side.URL+`/v1/","guardrail_api_key":"secret-probe-value"}`, 200)
	require.NotContains(t, put.Body.String(), "secret-probe-value")
	for _, path := range []string{"/config", "/status"} {
		w := client.call(t, "GET", path, "", 200)
		require.NotContains(t, w.Body.String(), `"guardrail_api_key"`)
		require.NotContains(t, w.Body.String(), "secret-probe-value")
		require.True(t, gjson.Get(w.Body.String(), "data.source_audit_status.enabled").Bool())
	}
	probe := client.call(t, "POST", "/guardrail/probe", "", 200).Body.String()
	require.NotContains(t, probe, "secret-probe-value")
	data := gjson.Get(probe, "data")
	require.True(t, data.Get("ready").Bool())
	require.True(t, data.Get("success").Bool())
	require.True(t, data.Get("model_available").Bool())
	require.Equal(t, "probe-engine", data.Get("engine").Str)
	require.Len(t, data.Get("models").Array(), 2)
	require.EqualValues(t, 200, data.Get("ready_status_code").Int())
	require.EqualValues(t, 200, data.Get("models_status_code").Int())
	require.True(t, data.Get("latency_ms").Exists())
	for _, p := range []string{"/readyz", "/v1/models"} {
		require.Equal(t, packet{"GET", p, "Bearer secret-probe-value", ""}, <-calls)
	}
	// Explicit diagnostics work without enabling any live switches. save_local
	// cannot override retention_enabled or retain_normal_enabled.
	for i, tc := range []struct {
		prompt string
		save   bool
	}{{"sample B", false}, {"sample A", false}, {"sample B", true}} {
		if i == 1 {
			client.call(t, "PUT", "/config", `{"retention_enabled":true,"guardrail_api_key":""}`, 200)
		}
		result := client.call(t, "POST", "/send", `{"prompt":"`+tc.prompt+`","use_guardrail_model":true,"save_local":true}`, 200).Body.String()
		require.NotContains(t, result, "secret-probe-value")
		d := gjson.Get(result, "data")
		require.True(t, d.Get("success").Bool())
		require.True(t, d.Get("guardrail.attempted").Bool())
		require.False(t, d.Get("guardrail.blocked").Bool())
		require.Equal(t, tc.save, d.Get("record_id").Exists())
		require.Equal(t, tc.prompt == "sample B", d.Get("guardrail.unsafe").Bool())
		p := <-calls
		require.Equal(t, "POST", p.method)
		require.Equal(t, "/v1/chat/completions", p.path)
		require.Equal(t, "Bearer secret-probe-value", p.auth)
		require.JSONEq(t, d.Get("sent_payload").Raw, p.body)
	}
	page := client.call(t, "GET", "/records", "", 200).Body.String()
	require.EqualValues(t, 1, gjson.Get(page, "data.total").Int())
	require.Equal(t, "non_compliant", gjson.Get(page, "data.items.0.category").Str)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls <- packet{method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization")}
		if r.URL.Path == "/readyz" {
			w.WriteHeader(503)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"other"}]}`)
	}))
	defer other.Close()
	for _, key := range []string{"", "probe-only-secret"} {
		opts := map[string]any{"guardrail_base_url": other.URL + "/", "guardrail_model": "other", "guardrail_timeout_ms": 400}
		if key != "" {
			opts["guardrail_api_key"] = key
		}
		raw, _ := json.Marshal(opts)
		w := client.call(t, "POST", "/guardrail/probe", string(raw), 200)
		d := gjson.Get(w.Body.String(), "data")
		require.False(t, d.Get("ready").Bool())
		require.True(t, d.Get("model_available").Bool())
		require.NotEmpty(t, d.Get("error").Str)
		expected := ""
		if key != "" {
			expected = "Bearer " + key
			require.NotContains(t, w.Body.String(), key)
		}
		for range 2 {
			require.Equal(t, expected, (<-calls).auth)
		}
	}
	get := client.call(t, "GET", "/config", "", 200).Body.String()
	require.Equal(t, side.URL, gjson.Get(get, "data.guardrail_base_url").Str)
	require.True(t, gjson.Get(get, "data.has_guardrail_api_key").Bool())
	for _, v := range []string{`{"guardrail_timeout_ms":199}`, `{"guardrail_base_url":"ftp://local"}`, `{"unknown":true}`} {
		client.call(t, "POST", "/guardrail/probe", v, 400)
	}
	client.call(t, "POST", "/send", `{"prompt":"x","use_guardrail_model":true,"target_url":"`+other.URL+`"}`, 400)
}

func TestUserRequestTestForwardRecordsAndExport(t *testing.T) {
	client, svc := testForwardHTTP(t)
	client.call(t, "PUT", "/config", `{"retention_enabled":true,"retain_normal_enabled":true,"normal_retention_days":2}`, 200)
	for _, r := range []service.TestForwardRecord{{UserID: 7, Protocol: "p1", Model: "m1", RequestID: "unique-first-id", Compliance: service.TestForwardCompliance{Compliant: true}}, {UserID: 8, Protocol: "p2", Model: "m2", RequestID: "second", Compliance: service.TestForwardCompliance{Flagged: true}}, {UserID: 7, Protocol: "p1", Model: "m1", RequestID: "third", Compliance: service.TestForwardCompliance{Compliant: true}}} {
		svc.Observe(r, []byte(`{"prompt":"MixedCase","meta":"OtherData"}`))
		stamp := time.Now().Round(0)
		require.Eventually(t, func() bool { return time.Now().Round(0).After(stamp) }, time.Second, time.Millisecond)
	}
	svc.Stop()
	w := client.call(t, "GET", "/status", "", 200)
	require.Equal(t, int64(3), gjson.Get(w.Body.String(), "data.total_observed").Int())
	require.Equal(t, int64(2), gjson.Get(w.Body.String(), "data.normal_saved").Int())
	date := gjson.Get(w.Body.String(), "data.normal_files.0.date").Str
	for _, tc := range []struct {
		query string
		total int64
		items int
		first string
		more  bool
	}{{"?offset=1&limit=1", 3, 1, "second", true}, {"?category=normal&user_id=7&protocol=p1&model=m1&date=" + date + "&keyword=mixedcase", 2, 2, "third", false}, {"?category=non_compliant&keyword=OTHERDATA", 1, 1, "second", false}, {"?keyword=FIRST-ID", 1, 1, "unique-first-id", false}, {"?model=missing", 0, 0, "", false}, {"?offset=3", 3, 0, "", false}} {
		w := client.call(t, "GET", "/records"+tc.query, "", 200)
		data := gjson.Get(w.Body.String(), "data")
		require.Equal(t, tc.total, data.Get("total").Int())
		require.Len(t, data.Get("items").Array(), tc.items)
		require.Equal(t, tc.first, data.Get("items.0.request_id").Str)
		require.Equal(t, tc.more, data.Get("has_more").Bool())
	}
	w = client.call(t, "GET", "/records/export?category=normal&date="+date, "", 200)
	require.Equal(t, "application/x-ndjson", w.Header().Get("Content-Type"))
	require.Equal(t, `attachment; filename="normal-`+date+`.jsonl"`, w.Header().Get("Content-Disposition"))
	require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
	lines := strings.Split(strings.TrimSuffix(w.Body.String(), "\n"), "\n")
	require.Len(t, lines, 2)
	for _, line := range lines {
		var r service.TestForwardRecord
		require.NoError(t, json.Unmarshal([]byte(line), &r))
		require.Equal(t, "normal", r.Category)
		require.Nil(t, r.Forward)
	}
	for _, query := range []string{"", "?category=all&date=" + date, "?category=..%2Fnormal&date=" + date, "?category=normal&date=..%5Csecret", "?category=normal&date=2026-02-30", "?category=normal&date=2026-1-01"} {
		client.call(t, "GET", "/records/export"+query, "", 400)
	}
	client.call(t, "GET", "/records/export?category=normal&date=2000-01-01", "", 404)
	for _, query := range []string{"?offset=-1", "?limit=0", "?limit=201", "?limit=a", "?user_id=a", "?category=other", "?date=2026-13-01"} {
		client.call(t, "GET", "/records"+query, "", 400)
	}
	w = client.call(t, "POST", "/cleanup", "", 200)
	require.True(t, gjson.Get(w.Body.String(), "data.non_compliant_preserved").Bool())
	require.Equal(t, time.Now().Local().AddDate(0, 0, -1).Format(time.DateOnly), gjson.Get(w.Body.String(), "data.cutoff_date").Str)
}
