package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// Attribution uses the same request transformations and protocol resolver as
// live forwarding, but its repositories, runtime health state, and WS sessions
// are private. Neither a failed challenge nor its classification can mutate a
// production account; explicit evidence-backed PauseAccount owns that action.
func (s *AccountTestService) RunNativeAttributionProbe(ctx context.Context, id int64, model, prompt string) NativeAttributionResult {
	return s.runNativeAttributionProbe(ctx, id, model, prompt, nil)
}

func (s *AccountTestService) runNativeAttributionProbe(ctx context.Context, id int64, model, prompt string, dialer openAIWSClientDialer) NativeAttributionResult {
	fail := func(reason string) NativeAttributionResult { return NativeAttributionResult{Error: reason} }
	a, err := s.accountRepo.GetByID(ctx, id)
	if err != nil || !nativeModelTraceEligible(a) || nativeModelTraceReadiness(a) != "" {
		return fail("official Codex account unavailable")
	}
	mapped := strings.ToLower(a.GetMappedModel(model))
	for _, kind := range []string{"image", "video", "audio", "tts", "realtime", "transcribe", "whisper"} {
		if strings.Contains(mapped, kind) {
			return fail("text model required")
		}
	}
	if strings.TrimSpace(prompt) == "" || len(prompt) > 64000 {
		return fail("invalid challenge prompt")
	}
	if ctx.Err() != nil {
		return fail("probe cancelled")
	}
	if err := accountTestCooldown(ctx, a, mapped, time.Now()); err != nil {
		return fail("account cooldown active")
	}
	release, err := s.acquireTestAccountSlot(ctx, a)
	if err != nil {
		return fail("account concurrency unavailable")
	}
	defer release()
	ctx = withDiagnosticAccount(ctx, a.ID)
	// The repository exposes only this deep-copied snapshot. All mutation methods
	// below are no-ops/errors; no production repository is embedded in the view.
	repo := &nativeAttributionReadOnlyRepo{snapshot: a}
	a, err = repo.GetByID(ctx, id)
	if err != nil {
		return fail("account snapshot unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	gateway := newNativeAttributionGateway(s, repo, dialer)
	defer gateway.CloseOpenAIWSPool()
	payload := createOpenAITestPayload(model, true)
	payload["input"] = []map[string]any{{"role": "user", "content": []map[string]any{{"type": "input_text", "text": prompt}}}}
	body, err := json.Marshal(payload)
	if err != nil {
		return fail("invalid challenge request")
	}
	writer := &nativeAttributionWriter{header: make(http.Header), cancel: cancel}
	c, _ := gin.CreateTestContext(writer)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body)).WithContext(ctx)
	c.Request.Header.Set("Content-Type", "application/json")
	applyOpenAICodexProbeHeaders(c.Request.Header)
	session := "modeltrace-" + uuid.NewString()
	c.Request.Header.Set("session_id", session)
	c.Request.Header.Set("Session-Id", session)
	c.Request.Header.Set(openAIWSThreadIDHeader, session)
	SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
	ctx, firefoxDispatch := observeOpenAIFirefoxDispatch(ctx)
	c.Request = c.Request.WithContext(ctx)
	forwarded, err := gateway.Forward(ctx, c, a, body)
	result := parseNativeAttributionResponse(writer.body.String())
	if err != nil || ctx.Err() != nil || writer.overflow || writer.status < 200 || writer.status >= 300 || forwarded == nil || forwarded.ClientDisconnect || !result.Complete || strings.TrimSpace(result.Text) == "" || len(result.Text) > 128<<10 {
		return fail("probe did not return complete valid text")
	}
	result.Transport = "http_sse"
	if forwarded.OpenAIWSMode {
		result.Transport = "responses_websocket_v2"
	}
	if a.IsOpenAIOAuthHTTPToWSEnabled() && !forwarded.OpenAIWSMode {
		return fail("required WebSocket protocol was not used")
	}
	if a.IsOpenAIOAuthFirefoxUTLSEnabled() {
		if forwarded.OpenAIWSMode || !firefoxDispatch.used.Load() {
			return fail("required Firefox120 HTTP/SSE transport was not used")
		}
		result.Transport = "firefox120_http_sse"
	}
	result.UpstreamModel = forwarded.UpstreamModel
	if result.UpstreamModel == "" {
		result.UpstreamModel = normalizeOpenAIModelForUpstream(a, a.GetMappedModel(model))
	}
	if forwarded.UpstreamResponseModel != "" {
		result.ObservedModel = forwarded.UpstreamResponseModel
	}
	for _, v := range a.Credentials {
		if value, ok := v.(string); ok && len(value) >= 8 {
			result.Text = strings.ReplaceAll(result.Text, value, "[REDACTED]")
			result.ObservedModel = strings.ReplaceAll(result.ObservedModel, value, "[REDACTED]")
			result.UpstreamModel = strings.ReplaceAll(result.UpstreamModel, value, "[REDACTED]")
		}
	}
	return result
}

func newNativeAttributionGateway(s *AccountTestService, repo AccountRepository, dialer openAIWSClientDialer) *OpenAIGatewayService {
	// Config contains values, not service locks. The copied retry/idle policy
	// bounds a probe without changing the production transport configuration.
	cfg := &config.Config{}
	if s.cfg != nil {
		*cfg = *s.cfg
	} else if s.openaiGatewayService != nil && s.openaiGatewayService.cfg != nil {
		*cfg = *s.openaiGatewayService.cfg
	}
	cfg.Gateway.OpenAIWS.MinIdlePerAccount = 0
	cfg.Gateway.OpenAIWS.PrewarmGenerateEnabled = false
	cfg.Gateway.OpenAIWS.RetryTotalBudgetMS = 1
	once := &nativeAttributionOnceUpstream{HTTPUpstream: s.httpUpstream}
	gateway := &OpenAIGatewayService{
		accountRepo: repo, cfg: cfg, httpUpstream: once,
		codexDetector: NewOpenAICodexClientRestrictionDetector(cfg),
		toolCorrector: NewCodexToolCorrector(), openaiWSResolver: NewOpenAIWSProtocolResolver(cfg),
		openaiWSStateStore:    NewOpenAIWSStateStore(nil),
		codexSnapshotThrottle: newAccountWriteThrottle(openAICodexSnapshotPersistMinInterval),
		responseHeaderFilter:  compileResponseHeaderFilter(cfg),
		settingService:        s.settingService,
	}
	if source := s.openaiGatewayService; source != nil {
		gateway.liveAttestation = source.liveAttestation
		gateway.liveAttestationCipher = source.liveAttestationCipher
	}
	// No production rate limiter, token refresher, scheduler, billing service,
	// plugin, or shared WS pool is attached. Runtime blocks remain local.
	if dialer == nil {
		dialer = newDefaultOpenAIWSClientDialer()
	}
	gateway.openaiWSPool = newOpenAIWSConnPool(cfg)
	gateway.openaiWSPool.clientDialer = &nativeAttributionOnceDialer{inner: dialer}
	return gateway
}

type nativeAttributionOnceUpstream struct {
	HTTPUpstream
	sent atomic.Bool
}

func (u *nativeAttributionOnceUpstream) AccountTrafficController() *AccountTrafficService {
	return accountTrafficController(u.HTTPUpstream)
}
func (u *nativeAttributionOnceUpstream) Do(r *http.Request, p string, id int64, n int) (*http.Response, error) {
	if u.sent.Swap(true) {
		return nil, errors.New("attribution challenge replay disabled")
	}
	return u.HTTPUpstream.Do(r, p, id, n)
}
func (u *nativeAttributionOnceUpstream) DoWithTLS(r *http.Request, p string, id int64, n int, profile *tlsfingerprint.Profile) (*http.Response, error) {
	if u.sent.Swap(true) {
		return nil, errors.New("attribution challenge replay disabled")
	}
	return u.HTTPUpstream.DoWithTLS(r, p, id, n, profile)
}

type nativeAttributionOnceDialer struct {
	inner openAIWSClientDialer
	sent  atomic.Bool
}

func (d *nativeAttributionOnceDialer) Dial(ctx context.Context, address string, headers http.Header, proxy string) (openAIWSClientConn, int, http.Header, error) {
	conn, status, response, err := d.inner.Dial(ctx, address, headers, proxy)
	if err != nil {
		return nil, status, response, err
	}
	return &nativeAttributionOnceConn{openAIWSClientConn: conn, sent: &d.sent}, status, response, nil
}

type nativeAttributionOnceConn struct {
	openAIWSClientConn
	sent *atomic.Bool
}

func (c *nativeAttributionOnceConn) WriteJSON(ctx context.Context, value any) error {
	if c.sent.Swap(true) {
		return errors.New("attribution challenge replay disabled")
	}
	return c.openAIWSClientConn.WriteJSON(ctx, value)
}

type nativeAttributionWriter struct {
	header   http.Header
	body     bytes.Buffer
	status   int
	overflow bool
	cancel   context.CancelFunc
}

func (w *nativeAttributionWriter) Header() http.Header { return w.header }
func (w *nativeAttributionWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *nativeAttributionWriter) Flush() {}
func (w *nativeAttributionWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.body.Len()+len(b) > 4<<20 {
		w.overflow = true
		if w.cancel != nil {
			w.cancel()
		}
		return 0, errors.New("probe limit")
	}
	return w.body.Write(b)
}
func parseNativeAttributionResponse(raw string) NativeAttributionResult {
	out := NativeAttributionResult{}
	var text strings.Builder
	failed := false
	scan := bufio.NewScanner(strings.NewReader(raw))
	scan.Buffer(make([]byte, 8192), 4<<20)
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			continue
		}
		var event struct {
			Type     string          `json:"type"`
			Delta    string          `json:"delta"`
			Error    json.RawMessage `json:"error"`
			Response struct {
				Status string          `json:"status"`
				Model  string          `json:"model"`
				Error  json.RawMessage `json:"error"`
				Output []struct {
					Content []struct {
						Type string `json:"type"`
						Text string `json:"text"`
					} `json:"content"`
				} `json:"output"`
			} `json:"response"`
		}
		if json.Unmarshal([]byte(data), &event) != nil {
			failed = true
			continue
		}
		if len(event.Error) > 0 && string(event.Error) != "null" {
			failed = true
		}
		switch event.Type {
		case "response.output_text.delta":
			text.WriteString(event.Delta)
		case "response.failed", "response.incomplete", "error":
			failed = true
		case "response.completed", "response.done":
			if event.Response.Status != "" && event.Response.Status != "completed" {
				failed = true
			}
			if len(event.Response.Error) > 0 && string(event.Response.Error) != "null" {
				failed = true
			}
			if text.Len() == 0 {
				for _, item := range event.Response.Output {
					for _, part := range item.Content {
						if part.Type == "output_text" {
							text.WriteString(part.Text)
						}
					}
				}
			}
			out.Complete = true
			out.ObservedModel = event.Response.Model
		}
	}
	out.Text = text.String()
	out.Complete = out.Complete && !failed && scan.Err() == nil
	return out
}

type nativeAttributionReadOnlyRepo struct {
	AccountRepository
	snapshot *Account
}

func (r *nativeAttributionReadOnlyRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	if r.snapshot == nil || r.snapshot.ID != id {
		return nil, errors.New("quality probe cannot access another account")
	}
	copy := *r.snapshot
	raw, _ := json.Marshal(copy.Extra)
	copy.Extra = nil
	_ = json.Unmarshal(raw, &copy.Extra)
	raw, _ = json.Marshal(copy.Credentials)
	copy.Credentials = nil
	_ = json.Unmarshal(raw, &copy.Credentials)
	return &copy, nil
}
func (r *nativeAttributionReadOnlyRepo) SetError(context.Context, int64, string) error { return nil }
func (r *nativeAttributionReadOnlyRepo) ClearError(context.Context, int64) error       { return nil }
func (r *nativeAttributionReadOnlyRepo) SetRateLimited(context.Context, int64, time.Time) error {
	return nil
}
func (r *nativeAttributionReadOnlyRepo) ClearRateLimit(context.Context, int64) error { return nil }
func (r *nativeAttributionReadOnlyRepo) SetModelRateLimit(context.Context, int64, string, time.Time, ...string) error {
	return nil
}
func (r *nativeAttributionReadOnlyRepo) SetTempUnschedulable(context.Context, int64, time.Time, string) error {
	return nil
}
func (r *nativeAttributionReadOnlyRepo) SetOverloaded(context.Context, int64, time.Time) error {
	return nil
}
func (r *nativeAttributionReadOnlyRepo) SetSchedulable(context.Context, int64, bool) error {
	return nil
}
func (r *nativeAttributionReadOnlyRepo) UpdateExtra(context.Context, int64, map[string]any) error {
	// A successful no-op would still trigger the gateway's auto-reset
	// notification after saving a Codex usage snapshot.
	return errors.New("capability tests do not persist account usage snapshots")
}
func (r *nativeAttributionReadOnlyRepo) Update(context.Context, *Account) error {
	return errors.New("capability tests do not modify account settings; refresh account authentication separately")
}
func (r *nativeAttributionReadOnlyRepo) Create(context.Context, *Account) error {
	return errors.New("capability tests cannot create accounts")
}
func (r *nativeAttributionReadOnlyRepo) Delete(context.Context, int64) error {
	return errors.New("capability tests cannot delete accounts")
}
func (r *nativeAttributionReadOnlyRepo) UpdateLastUsed(context.Context, int64) error { return nil }
func (r *nativeAttributionReadOnlyRepo) BatchUpdateLastUsed(context.Context, map[int64]time.Time) error {
	return nil
}
func (r *nativeAttributionReadOnlyRepo) AutoPauseExpiredAccounts(context.Context, time.Time) (int64, error) {
	return 0, nil
}
func (r *nativeAttributionReadOnlyRepo) BindGroups(context.Context, int64, []int64) error {
	return errors.New("capability tests cannot change account groups")
}
func (r *nativeAttributionReadOnlyRepo) ClearTempUnschedulable(context.Context, int64) error {
	return nil
}
func (r *nativeAttributionReadOnlyRepo) ClearAntigravityQuotaScopes(context.Context, int64) error {
	return nil
}
func (r *nativeAttributionReadOnlyRepo) ClearModelRateLimits(context.Context, int64) error {
	return nil
}
func (r *nativeAttributionReadOnlyRepo) UpdateSessionWindow(context.Context, int64, *time.Time, *time.Time, string) error {
	return nil
}
func (r *nativeAttributionReadOnlyRepo) UpdateSessionWindowEnd(context.Context, int64, time.Time) error {
	return nil
}
func (r *nativeAttributionReadOnlyRepo) BulkUpdate(context.Context, []int64, AccountBulkUpdate) (int64, error) {
	return 0, errors.New("capability tests cannot bulk edit account settings")
}
func (r *nativeAttributionReadOnlyRepo) IncrementQuotaUsed(context.Context, int64, float64) error {
	return nil
}
func (r *nativeAttributionReadOnlyRepo) ResetQuotaUsedAndClearRateLimitCooldown(context.Context, int64) error {
	return nil
}
func (r *nativeAttributionReadOnlyRepo) RevertProxyFallback(context.Context, int64) error {
	return errors.New("capability tests cannot change account proxy settings")
}
