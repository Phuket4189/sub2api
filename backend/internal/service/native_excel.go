package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type NativeExcelConfig struct {
	RetiredGroups      []int64 `json:"retired_groups,omitempty"`
	SourceIdentityHash string  `json:"source_identity_hash,omitempty"`
	Mode               string  `json:"mode"`
	SourceAccountID    int64   `json:"source_account_id"`
	ManagedAccountID   int64   `json:"managed_account_id"`
	GroupIDs           []int64 `json:"group_ids"`
	LastSyncAt         string  `json:"last_sync_at"`
	SessionExpiresAt   int64   `json:"session_expires_at"`
	Generation         int64   `json:"generation"`
	RetiredAccounts    []int64 `json:"retired_accounts,omitempty"`
	revision           int64

	Enabled        bool     `json:"enabled"`
	Accounts       []int64  `json:"accounts"`
	Models         []string `json:"models"`
	SidecarURL     string   `json:"sidecar_url"`
	TimeoutSeconds int      `json:"timeout_seconds"`
}
type NativeExcelService struct {
	bridge      nativeExcelBridge
	store       nativeExcelConfigStore
	tokens      nativeExcelTokenProvider
	admin       AdminService
	gate        nativeExcelGate
	syncMu      sync.Mutex
	sessionHash string

	db        *sql.DB
	accounts  AccountRepository
	transport http.RoundTripper
	config    atomic.Pointer[NativeExcelConfig]
	saveMu    sync.Mutex
}

func NewNativeExcelService(db *sql.DB, accounts AccountRepository) *NativeExcelService {
	return &NativeExcelService{db: db, accounts: accounts, bridge: newNativeExcelUDSBridge(), transport: &http.Transport{Proxy: nil, MaxIdleConns: 32, MaxIdleConnsPerHost: 16, IdleConnTimeout: 90 * time.Second, ResponseHeaderTimeout: 60 * time.Second}}
}
func ParseNativeExcelConfig(raw []byte) (NativeExcelConfig, error) {
	c := NativeExcelConfig{Mode: "manual", Accounts: []int64{}, Models: []string{}, SidecarURL: "http://excel-sub2api:8000/v1", TimeoutSeconds: 300}
	if len(raw) > 16384 || !strings.HasPrefix(strings.TrimSpace(string(raw)), "{") {
		return c, errors.New("配置必须为不超过16KiB的JSON对象")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&c) != nil || d.Decode(new(any)) != io.EOF {
		return c, errors.New("配置格式无效")
	}
	u, e := url.Parse(c.SidecarURL)
	if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") || strings.TrimRight(u.Path, "/") != "/v1" {
		return c, errors.New("工具地址须为无凭据、查询参数的 HTTP(S) /v1 地址")
	}
	if c.Mode == "" {
		c.Mode = "manual"
	}
	if c.Mode != "manual" && c.Mode != "managed" {
		return c, errors.New("Excel模式无效")
	}
	if c.Mode == "managed" && (c.SourceAccountID <= 0 || c.ManagedAccountID <= 0 || c.SourceAccountID == c.ManagedAccountID || c.SidecarURL != nativeExcelOrigin || len(c.Accounts) != 1 || c.Accounts[0] != c.ManagedAccountID) {
		return c, errors.New("托管Excel配置无效")
	}
	if c.Generation < 0 || len(c.RetiredAccounts) > 500 {
		return c, errors.New("Excel配置状态无效")
	}
	c.SidecarURL = strings.TrimRight(c.SidecarURL, "/")
	if len(c.Accounts) > 1 || (len(c.Accounts) == 1 && c.Accounts[0] <= 0) {
		return c, errors.New("工具只能绑定一个 OpenAI API Key 账号")
	}
	if c.TimeoutSeconds < 10 || c.TimeoutSeconds > 3600 || len(c.Models) > 100 {
		return c, errors.New("超时或模型数量超出范围")
	}
	seen := map[string]bool{}
	for _, m := range c.Models {
		if m == "" || len(m) > 128 || strings.TrimSpace(m) != m || seen[m] {
			return c, errors.New("模型名称无效或重复")
		}
		seen[m] = true
	}
	if c.Enabled && (len(c.Accounts) != 1 || len(c.Models) == 0) {
		return c, errors.New("启用前请选择账号与模型白名单")
	}
	return c, nil
}
func (s *NativeExcelService) Config(ctx context.Context) (NativeExcelConfig, error) {
	if s.store != nil {
		return s.store.Load(ctx)
	}
	if s.db == nil {
		if c := s.config.Load(); c != nil {
			return *c, nil
		}
		return NativeExcelConfig{}, errors.New("Excel配置不可用")
	}
	return (nativeExcelSQLStore{s.db}).Load(ctx)
}
func nativeExcelAccount(c NativeExcelConfig, a *Account) error {
	if a == nil || a.Platform != PlatformOpenAI || a.Type != AccountTypeAPIKey || a.IsShadow() {
		return errors.New("工具仅支持独立 OpenAI API Key 账号")
	}
	if a.ProxyID != nil || a.IsRandomProxy() {
		return errors.New("Excel 工具须直接连接私网服务，不支持账号代理")
	}
	if strings.TrimRight(a.GetOpenAIBaseURL(), "/") != c.SidecarURL {
		return errors.New("账号 Base URL 必须与 Excel 工具地址一致")
	}
	if !a.IsOpenAIPassthroughEnabled() {
		return errors.New("Excel 账号须启用 OpenAI 透传")
	}
	return nil
}
func (s *NativeExcelService) Save(ctx context.Context, raw []byte) (NativeExcelConfig, error) {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	c, e := ParseNativeExcelConfig(raw)
	if e != nil {
		return c, e
	}
	if c.Mode != "manual" || c.SourceAccountID != 0 || c.ManagedAccountID != 0 || c.LastSyncAt != "" || c.SessionExpiresAt != 0 || c.SourceIdentityHash != "" {
		return c, errors.New("托管模式请使用连接、同步或断开操作")
	}
	old, e := s.Config(ctx)
	if e != nil {
		return c, e
	}
	if old.Mode == "managed" && old.Enabled {
		return c, errors.New("请先断开托管Excel会话，再配置手工API Key账号")
	}
	var resumeID int64
	var resumeSchedulable bool
	if len(c.Accounts) == 1 {
		a, e := s.accounts.GetByID(ctx, c.Accounts[0])
		if e != nil {
			return c, errors.New("账号不可用")
		}
		if e = nativeExcelAccount(c, a); e != nil {
			return c, e
		}
		if nativeExcelManaged(a) {
			return c, errors.New("托管账号请使用连接操作")
		}
		resumeID = a.ID
		resumeSchedulable = a.Schedulable
	}
	disabled, e := s.pauseRoute(ctx, old)
	if e != nil {
		return disabled, e
	}
	c.Generation = disabled.Generation
	c.RetiredAccounts = nativeExcelRetired(disabled, c.Accounts)
	c.RetiredGroups = nativeExcelRetiredGroups(disabled, nil)
	c, e = s.persist(ctx, c, disabled.revision)
	if e == nil {
		if resumeID > 0 && resumeSchedulable {
			if err := s.accounts.SetSchedulable(ctx, resumeID, true); err != nil {
				return c, errors.New("手工工具账号状态恢复失败")
			}
		}
		s.gate.unblock()
	}
	return c, e
}
func (s *NativeExcelService) Accounts(ctx context.Context) ([]NativeToolAccount, error) {
	rows, e := s.accounts.ListByPlatform(ctx, PlatformOpenAI)
	if e != nil {
		return nil, e
	}
	out := []NativeToolAccount{}
	for _, a := range rows {
		if a.Type == AccountTypeAPIKey && !a.IsShadow() && !nativeExcelManaged(&a) {
			out = append(out, NativeToolAccount{a.ID, a.Name, a.Platform, a.Type})
		}
	}
	return out, nil
}

// RoundTrip is called before the normal API Key HTTP path, with the original
// client path and effective requested model. A selected route never falls back.
// The parent gateway keeps SSE parsing, usage accounting, and error mapping.
func (s *NativeExcelService) selectedConfig(ctx context.Context, a *Account) (NativeExcelConfig, bool, error) {
	if a != nil && nativeExcelManaged(a) && (a.Platform != PlatformOpenAI || a.Type != AccountTypeAPIKey) {
		markNativeExcelSelected(ctx)
		return NativeExcelConfig{}, true, nativeExcelError(http.StatusServiceUnavailable, "Managed Excel account identity changed")
	}
	if a == nil || a.Platform != PlatformOpenAI || a.Type != AccountTypeAPIKey {
		return NativeExcelConfig{}, false, nil
	}
	cached := s.config.Load()
	if cached == nil {
		c, e := s.Config(ctx)
		if e != nil {
			return NativeExcelConfig{}, true, nativeExcelError(http.StatusServiceUnavailable, "Excel route configuration unavailable")
		}
		s.config.CompareAndSwap(nil, &c)
		cached = s.config.Load()
	}
	c := *cached
	if c.Mode == "managed" && nativeExcelManaged(a) && (s.db != nil || s.store != nil) {
		fresh, e := s.Config(ctx)
		if e != nil {
			markNativeExcelSelected(ctx)
			return c, true, nativeExcelError(http.StatusServiceUnavailable, "Excel configuration unavailable")
		}
		c = fresh
	}
	if len(c.Accounts) != 1 || c.Accounts[0] != a.ID {
		if nativeExcelManaged(a) || nativeExcelHasID(c.RetiredAccounts, a.ID) || NativeExcelSelected(ctx) {
			markNativeExcelSelected(ctx)
			return c, true, nativeExcelError(http.StatusServiceUnavailable, "Excel account binding is retired or unavailable")
		}
		return NativeExcelConfig{}, false, nil
	}
	markNativeExcelSelected(ctx)
	if v, ok := ctx.Value(nativeExcelIngressKey{}).(*nativeExcelIngress); ok && c.Generation > 0 {
		current := v.generation.Load()
		if current == 0 {
			v.generation.CompareAndSwap(0, c.Generation)
			current = v.generation.Load()
		}
		if current != c.Generation {
			return c, true, nativeExcelError(http.StatusConflict, "Excel account binding changed during this request; request was not forwarded")
		}
	}
	if !c.Enabled {
		return NativeExcelConfig{}, true, nativeExcelError(http.StatusServiceUnavailable, "Excel tool route is disabled")
	}
	if e := nativeExcelAccount(c, a); e != nil {
		return NativeExcelConfig{}, true, nativeExcelError(http.StatusBadRequest, e.Error())
	}
	return c, true, nil
}

// GuardIngress runs before any protocol conversion or a WebSocket dial.
func (s *NativeExcelService) GuardIngress(ctx context.Context, a *Account) (bool, error) {
	_, selected, err := s.selectedConfig(ctx, a)
	if err != nil || !selected {
		return selected, err
	}
	if NativeExcelOriginalPath(ctx) != "/v1/responses" {
		return true, nativeExcelError(http.StatusBadRequest, "Excel supports HTTP Responses only; Chat, Messages, WebSocket and compact are unsupported")
	}
	return true, nil
}
func (s *OpenAIGatewayService) guardNativeExcelIngress(ctx context.Context, c *gin.Context, a *Account) error {
	if s.nativeExcel == nil || a.IsOpenAIOAuthFirefoxUTLSEnabled() {
		return nil
	}
	selected, err := s.nativeExcel.GuardIngress(ctx, a)
	if err == nil && selected && isOpenAIResponsesCompactPath(c) {
		err = nativeExcelError(http.StatusBadRequest, "Excel does not support compact")
	}
	if err != nil {
		return s.handleOpenAIUpstreamTransportError(ctx, c, a, err, true)
	}
	return nil
}
func (s *NativeExcelService) RoundTrip(ctx context.Context, request *http.Request, a *Account, clientPath, model string) (*http.Response, bool, error) {
	c, selected, err := s.selectedConfig(ctx, a)
	if err != nil || !selected {
		return nil, selected, err
	}
	release, err := s.gate.acquire()
	if err != nil {
		return nil, true, nativeExcelError(http.StatusServiceUnavailable, err.Error())
	}
	// Recheck after admission so an old scheduler snapshot cannot cross a rebind.
	current, selected, err := s.selectedConfig(ctx, a)
	if err != nil || !selected || current.Generation != c.Generation {
		release()
		return nil, true, nativeExcelError(http.StatusConflict, "Excel binding changed; request was not forwarded")
	}
	if c.Mode == "managed" {
		if err = s.ensureSession(ctx, c); err != nil {
			release()
			return nil, true, nativeExcelError(http.StatusServiceUnavailable, err.Error())
		}
	}
	resp, handled, err := s.forward(ctx, c, request, a, clientPath, model)
	if err != nil || resp == nil {
		release()
		return resp, handled, err
	}
	resp.Body = &nativeExcelLeasedBody{resp.Body, release}
	return resp, handled, nil
}

type nativeExcelBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *nativeExcelBody) Close() error { defer b.cancel(); return b.ReadCloser.Close() }
func (s *NativeExcelService) forward(ctx context.Context, c NativeExcelConfig, request *http.Request, a *Account, path, model string) (*http.Response, bool, error) {
	fail := func(msg string) (*http.Response, bool, error) {
		return nil, true, nativeExcelError(http.StatusBadRequest, msg)
	}
	if request == nil || request.Method != "POST" || (path != "/v1/responses" && path != "/responses") || request.Body == nil {
		return fail("Excel supports Responses only; compact, Chat, Messages and WebSocket are unsupported")
	}
	base, _ := url.Parse(c.SidecarURL)
	u := request.URL
	if u == nil || u.Scheme != base.Scheme || !strings.EqualFold(u.Host, base.Host) || u.Path != base.Path+"/responses" || u.RawQuery != "" || u.User != nil {
		return fail("Excel origin mismatch")
	}
	const maxBody = 64 << 20
	body, e := io.ReadAll(io.LimitReader(request.Body, maxBody+1))
	_ = request.Body.Close()
	if e != nil || len(body) > maxBody {
		return fail("Excel request body invalid or too large")
	}
	var payload struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(body, &payload) != nil || payload.Model == "" || (model != "" && payload.Model != model) {
		return fail("Excel request model mismatch")
	}

	allowed := false
	for _, m := range c.Models {
		if m == payload.Model {
			allowed = true
		}
	}
	if !allowed {
		return fail("Excel model is outside the exact allowlist")
	}
	if c.Mode == "managed" {
		if _, ok := nativeExcelBillingBaseModel(payload.Model); !ok {
			return fail("Excel model has no verified billing mapping")
		}
	}
	if HasCompactionTriggerInInput(body) {
		return fail("Excel does not support remote compaction")
	}
	token := a.GetOpenAIApiKey()
	if token == "" {
		return fail("Excel account inference key is missing")
	}
	requestCtx, cancel := context.WithTimeout(ctx, time.Duration(c.TimeoutSeconds)*time.Second)
	upstream, e := http.NewRequestWithContext(requestCtx, http.MethodPost, c.SidecarURL+"/responses", bytes.NewReader(body))
	if e != nil {
		cancel()
		return fail("Cannot construct Excel request")
	}
	upstream.Header.Set("Authorization", "Bearer "+token)
	upstream.Header.Set("Content-Type", "application/json")
	upstream.Header.Set("Accept-Encoding", "identity")
	if c.Mode == "managed" {
		upstream.Header.Set("X-Native-Excel-Source-Account-Id", fmt.Sprint(c.SourceAccountID))
	}
	for _, k := range []string{"Accept", "OpenAI-Beta", "X-Request-Id"} {
		if v := request.Header.Get(k); v != "" {
			upstream.Header.Set(k, v)
		}
	}
	if !nativeExcelTryAttempt(ctx) {
		cancel()
		return nil, true, nativeExcelError(http.StatusBadGateway, "Excel request has already been attempted, or ingress metadata is missing; no request was replayed")
	}
	resp, e := s.transport.RoundTrip(upstream)
	if e != nil {
		cancel()
		return nil, true, nativeExcelError(http.StatusBadGateway, "Excel service connection failed; request was not replayed")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		defer cancel()
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
		terminal := nativeExcelError(resp.StatusCode, "Excel service returned an error; request was not replayed")
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			terminal.Message = "Excel redirects are forbidden"
		}
		if readErr == nil && len(raw) <= 1<<20 {
			terminal.Body = raw
			terminal.ContentType = "text/plain; charset=utf-8"
			if strings.EqualFold(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]), "application/json") {
				terminal.ContentType = "application/json"
			}
		}
		for _, key := range []string{"Retry-After", "X-Request-Id", "Cache-Control"} {
			for _, value := range resp.Header.Values(key) {
				terminal.Headers.Add(key, value)
			}
		}
		terminal.Headers.Set("X-Content-Type-Options", "nosniff")
		return nil, true, terminal
	}
	resp.Body = &nativeExcelBody{resp.Body, cancel}
	return resp, true, nil
}
