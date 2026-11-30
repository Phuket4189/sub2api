package service

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type nativeExcelTokenProvider interface {
	GetAccessToken(context.Context, *Account) (string, error)
}

// Provider keeps the existing two-argument constructor usable by gateway tests.
func ProvideNativeExcelService(db *sql.DB, accounts AccountRepository, tokens *OpenAITokenProvider, admin AdminService) *NativeExcelService {
	s := NewNativeExcelService(db, accounts)
	s.tokens = tokens
	s.admin = admin
	return s
}

type NativeExcelConnectInput struct {
	SourceAccountID int64    `json:"source_account_id"`
	GroupIDs        []int64  `json:"group_ids"`
	Models          []string `json:"models,omitempty"`
	TimeoutSeconds  int      `json:"timeout_seconds,omitempty"`
}
type NativeExcelSource struct {
	ID             int64  `json:"id"`
	Name           string `json:"name"`
	Platform       string `json:"platform"`
	Type           string `json:"type"`
	Eligible       bool   `json:"eligible"`
	Reason         string `json:"reason"`
	HasAccessToken bool   `json:"has_access_token"`
	HasAccountID   bool   `json:"has_account_id"`
	ExpiresAt      int64  `json:"expires_at"`
}
type NativeExcelOperation struct {
	Config NativeExcelConfig `json:"config"`
	Status map[string]any    `json:"status"`
}

func nativeExcelManaged(a *Account) bool { return a != nil && a.Extra["native_excel_managed"] == true }
func nativeExcelHasID(ids []int64, id int64) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}
func nativeExcelRetired(old NativeExcelConfig, current []int64) []int64 {
	seen := map[int64]bool{}
	out := []int64{}
	for _, id := range append(append([]int64{}, old.RetiredAccounts...), old.Accounts...) {
		if id > 0 && !seen[id] && !nativeExcelHasID(current, id) {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}
func nativeExcelSourceReason(a *Account) string {
	if a == nil || a.Platform != PlatformOpenAI || a.Type != AccountTypeOAuth || a.IsCredentialShadow() || a.IsOpenAIPersonalAccessToken() || a.IsOpenAIAgentIdentity() {
		return "仅支持独立的普通OpenAI OAuth来源账号"
	}
	if !a.IsActive() || !a.IsSchedulable() {
		return "来源账号已停用、暂停或处于限额冷却"
	}
	if a.ProxyID != nil || a.IsRandomProxy() {
		return "来源账号使用专属或随机代理，当前Excel工具仅支持无代理来源"
	}
	if strings.TrimSpace(a.GetOpenAIAccessToken()) == "" {
		return "来源账号缺少访问凭据"
	}
	return ""
}
func nativeExcelTokenClaims(token string) (string, int64) {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return "", 0
	}
	raw, e := base64.RawURLEncoding.DecodeString(parts[1])
	if e != nil {
		return "", 0
	}
	var claims struct {
		Exp  float64 `json:"exp"`
		Auth struct {
			AccountID string `json:"chatgpt_account_id"`
		} `json:"https://api.openai.com/auth"`
	}
	if json.Unmarshal(raw, &claims) != nil {
		return "", 0
	}
	return strings.TrimSpace(claims.Auth.AccountID), int64(claims.Exp)
}
func nativeExcelIdentity(a *Account, token string) (string, int64) {
	id, exp := nativeExcelTokenClaims(token)
	if explicit := strings.TrimSpace(a.GetChatGPTAccountID()); explicit != "" {
		id = explicit
	}
	if exp == 0 {
		if t := a.GetCredentialAsTime("expires_at"); t != nil {
			exp = t.Unix()
		}
	}
	return id, exp
}

// The stable identity excludes access/refresh tokens so normal OAuth refresh is
// permitted. A different ChatGPT workspace or user requires explicit reconnect.
func nativeExcelSessionIdentity(token, accountID string) string {
	var claims struct {
		Sub  string `json:"sub"`
		Auth struct {
			User string `json:"chatgpt_account_user_id"`
		} `json:"https://api.openai.com/auth"`
	}
	parts := strings.Split(token, ".")
	if len(parts) > 1 {
		if raw, e := base64.RawURLEncoding.DecodeString(parts[1]); e == nil {
			_ = json.Unmarshal(raw, &claims)
		}
	}
	return nativeDigest(accountID + "\n" + claims.Sub + "\n" + claims.Auth.User)
}
func (s *NativeExcelService) Sources(ctx context.Context) ([]NativeExcelSource, error) {
	rows, e := s.accounts.ListByPlatform(ctx, PlatformOpenAI)
	if e != nil {
		return nil, errors.New("来源账号目录不可用")
	}
	out := []NativeExcelSource{}
	for i := range rows {
		a := &rows[i]
		if a.Type != AccountTypeOAuth || a.IsCredentialShadow() || a.IsOpenAIAgentIdentity() || a.IsOpenAIPersonalAccessToken() {
			continue
		}
		id, exp := nativeExcelIdentity(a, a.GetOpenAIAccessToken())
		reason := nativeExcelSourceReason(a)
		if reason == "" && id == "" {
			reason = "来源账号缺少ChatGPT账号标识"
		}
		out = append(out, NativeExcelSource{a.ID, a.Name, a.Platform, a.Type, reason == "", reason, a.GetOpenAIAccessToken() != "", id != "", exp})
	}
	return out, nil
}
func (s *NativeExcelService) Models(ctx context.Context) map[string]any {
	if s.bridge == nil {
		return map[string]any{"models": []string{}, "bridge_available": false, "message": "Excel会话桥尚未连接"}
	}
	m, e := s.bridge.Models(ctx)
	if e != nil {
		return map[string]any{"models": []string{}, "bridge_available": false, "message": e.Error()}
	}
	return map[string]any{"models": m.Models, "default_model": m.DefaultModel, "bridge_available": true}
}
func (s *NativeExcelService) Status(ctx context.Context) (map[string]any, error) {
	c, e := s.Config(ctx)
	if e != nil {
		return nil, e
	}
	return s.statusFor(ctx, c), nil
}
func (s *NativeExcelService) statusFor(ctx context.Context, c NativeExcelConfig) map[string]any {
	out := map[string]any{"mode": c.Mode, "enabled": c.Enabled, "account_count": len(c.Accounts), "model_count": len(c.Models), "source_account_id": c.SourceAccountID, "managed_account_id": c.ManagedAccountID, "last_sync_at": c.LastSyncAt, "expires_at": c.SessionExpiresAt, "configured": false, "expired": false, "healthy": false, "active_requests": 0, "upstream_checked": false, "state": "unconfigured", "message": "尚未连接Excel工具", "sidecar_session": "unknown"}
	if len(c.Accounts) == 0 {
		return out
	}
	if s.bridge == nil {
		out["state"] = "bridge_unavailable"
		out["message"] = "Excel会话桥尚未连接"
		return out
	}
	bs, e := s.bridge.Status(ctx)
	if e != nil {
		out["state"] = "bridge_unavailable"
		out["message"] = e.Error()
		return out
	}
	out["healthy"] = bs.Healthy
	if !bs.Healthy {
		out["state"] = "bridge_unavailable"
		out["message"] = "Excel工具服务尚未健康"
		return out
	}
	out["configured"] = bs.Configured
	out["expired"] = bs.Expired
	out["expires_at"] = bs.ExpiresAt
	out["active_requests"] = bs.ActiveRequests
	out["accepting_requests"] = bs.AcceptingRequests
	if !c.Enabled {
		out["state"] = "disabled"
		out["message"] = "Excel选路已关闭"
		return out
	}
	if c.Mode == "managed" {
		a, e := s.accounts.GetByID(ctx, c.SourceAccountID)
		if e != nil || nativeExcelSourceReason(a) != "" {
			out["state"] = "source_unavailable"
			out["message"] = "来源账号暂不可用"
			return out
		}
		id, _ := nativeExcelIdentity(a, a.GetOpenAIAccessToken())
		if c.SourceIdentityHash != "" && nativeExcelSessionIdentity(a.GetOpenAIAccessToken(), id) != c.SourceIdentityHash {
			out["state"] = "source_unavailable"
			out["message"] = "来源账号身份已改变，请重新连接"
			return out
		}
		if bs.Configured && bs.SourceAccountID != c.SourceAccountID {
			out["state"] = "source_unavailable"
			out["message"] = "工具会话与所选账号不一致，请重新连接"
			return out
		}
		a, e = s.accounts.GetByID(ctx, c.ManagedAccountID)
		if e != nil || !nativeExcelManaged(a) || nativeExcelAccount(c, a) != nil {
			out["state"] = "source_unavailable"
			out["message"] = "托管工具账号配置已改变，请重新连接"
			return out
		}
	}
	if blocked, _ := s.gate.status(); blocked {
		out["state"] = "switching"
		out["message"] = "Excel正在切换或等待在途请求结束"
		return out
	}
	if !bs.Configured {
		out["message"] = "尚未同步登录会话，首次请求将尝试恢复"
		return out
	}
	if bs.Expired || bs.ExpiresAt <= float64(time.Now().Unix()) {
		out["state"] = "expired"
		out["sidecar_session"] = "expired"
		out["message"] = "工具登录会话已过期，需同步"
		return out
	}
	if !bs.AcceptingRequests {
		out["state"] = "switching"
		out["message"] = "工具正在等待在途请求结束"
		return out
	}
	out["state"] = "ready"
	out["sidecar_session"] = "configured"
	out["message"] = "本地连接和会话已就绪；未验证上游模型权限"
	return out
}
func (s *NativeExcelService) Check(ctx context.Context) error {
	c, e := s.Config(ctx)
	if e != nil {
		return e
	}
	if len(c.Accounts) != 1 {
		return errors.New("尚未绑定Excel工具账号")
	}
	if !c.Enabled {
		return errors.New("Excel选路尚未启用")
	}
	a, e := s.accounts.GetByID(ctx, c.Accounts[0])
	if e != nil {
		return errors.New("工具账号不可用")
	}
	if e = nativeExcelAccount(c, a); e != nil {
		return e
	}
	status := s.statusFor(ctx, c)
	if status["state"] != "ready" {
		return errors.New(fmt.Sprint(status["message"]))
	}
	return nil
}
func (s *NativeExcelService) Probe(ctx context.Context) (NativeExcelOperation, error) {
	c, e := s.Config(ctx)
	if e != nil {
		return NativeExcelOperation{}, e
	}
	return NativeExcelOperation{c, s.statusFor(ctx, c)}, nil
}
func (s *NativeExcelService) sourceSession(ctx context.Context, id int64) (nativeExcelSession, *Account, error) {
	if s.tokens == nil {
		return nativeExcelSession{}, nil, errors.New("Excel凭据管理尚未初始化")
	}
	a, e := s.accounts.GetByID(ctx, id)
	if e != nil {
		return nativeExcelSession{}, nil, errors.New("来源账号不存在")
	}
	if reason := nativeExcelSourceReason(a); reason != "" {
		return nativeExcelSession{}, nil, errors.New(reason)
	}
	token, e := s.tokens.GetAccessToken(ctx, a)
	if e != nil || strings.TrimSpace(token) == "" {
		return nativeExcelSession{}, nil, errors.New("来源账号凭据无法刷新，请重新授权该账号")
	}
	// Refresh may have blocked/deleted/replaced the source while awaiting OAuth.
	a, e = s.accounts.GetByID(ctx, id)
	if e != nil || nativeExcelSourceReason(a) != "" {
		return nativeExcelSession{}, nil, errors.New("来源账号状态已改变")
	}
	accountID, exp := nativeExcelIdentity(a, token)
	freshID, _ := nativeExcelIdentity(a, a.GetOpenAIAccessToken())
	if nativeExcelSessionIdentity(token, accountID) != nativeExcelSessionIdentity(a.GetOpenAIAccessToken(), freshID) {
		return nativeExcelSession{}, nil, errors.New("来源账号在凭据刷新期间更换了身份，请重新连接")
	}
	if accountID == "" || exp <= time.Now().Unix() {
		return nativeExcelSession{}, nil, errors.New("来源账号缺少有效账号标识或凭据有效期")
	}
	return nativeExcelSession{id, token, accountID, exp}, a, nil
}
func nativeExcelSelectModels(requested, catalog []string) ([]string, error) {
	known := map[string]bool{}
	for _, m := range catalog {
		known[m] = true
	}
	if len(requested) == 0 {
		requested = catalog
	}
	if len(requested) == 0 || len(requested) > 100 {
		return nil, errors.New("工具模型目录为空或过大")
	}
	selected := []string{}
	seen := map[string]bool{}
	for _, m := range requested {
		if _, ok := nativeExcelBillingBaseModel(m); !ok {
			return nil, errors.New("工具模型缺少明确计费映射")
		}
		if !known[m] || m == "" || len(m) > 128 || strings.TrimSpace(m) != m || seen[m] {
			return nil, errors.New("选择了目录之外或重复的工具模型")
		}
		seen[m] = true
		selected = append(selected, m)
	}
	return selected, nil
}
func (s *NativeExcelService) validateGroups(ctx context.Context, ids []int64, models []string) error {
	if s.admin == nil {
		return errors.New("Excel账号管理尚未初始化")
	}
	if len(ids) < 1 || len(ids) > 20 {
		return errors.New("请选择OpenAI分组")
	}
	seen := map[int64]bool{}
	for _, id := range ids {
		if id <= 0 || seen[id] {
			return errors.New("分组无效或重复")
		}
		seen[id] = true
		g, e := s.admin.GetGroup(ctx, id)
		if e != nil || g == nil || g.Platform != PlatformOpenAI || !g.IsActive() {
			return errors.New("仅支持启用的OpenAI分组")
		}
		for _, m := range models {
			if !g.ModelAllowlist.Allows(m) {
				return errors.New("所选分组白名单未允许工具模型，请先调整分组或选择其他模型")
			}
		}
	}
	return nil
}
func (s *NativeExcelService) pauseRoute(ctx context.Context, c NativeExcelConfig) (NativeExcelConfig, error) {
	done := s.gate.block()
	c.Enabled = false
	c.Generation++
	saved, e := s.persist(ctx, c, c.revision)
	if e != nil {
		return c, e
	}
	// Disable only the former tool route. Never mutate the OAuth source account.
	for _, id := range c.Accounts {
		a, readErr := s.accounts.GetByID(ctx, id)
		if errors.Is(readErr, ErrAccountNotFound) || (readErr == nil && a == nil) {
			continue
		}
		if readErr != nil || a.Platform != PlatformOpenAI || a.Type != AccountTypeAPIKey || a.IsShadow() || (c.Mode == "managed" && !nativeExcelManaged(a)) {
			return saved, errors.New("原工具绑定已失效，选路已关闭，未修改来源账号")
		}
		if e = s.accounts.SetSchedulable(ctx, id, false); e != nil {
			return saved, errors.New("旧工具账号暂停失败，请重试")
		}
	}
	timer := time.NewTimer(12 * time.Second)
	defer timer.Stop()
	select {
	case <-done:
		return saved, nil
	case <-ctx.Done():
		return saved, errors.New("切换已暂停，等待在途请求结束后重试")
	case <-timer.C:
		return saved, errors.New("仍有在途请求，工具选路已暂停，请稍后重试")
	}
}
func (s *NativeExcelService) managedAccount(ctx context.Context, c NativeExcelConfig, source *Account, key string, groups []int64, models []string) (*Account, error) {
	var a *Account
	var e error
	if c.ManagedAccountID > 0 {
		a, e = s.accounts.GetByID(ctx, c.ManagedAccountID)
		if e == nil && a != nil && !nativeExcelManaged(a) {
			return nil, errors.New("配置中的工具账号并非托管账号")
		}
	}
	if a == nil {
		rows, err := s.accounts.FindByExtraField(ctx, "native_excel_managed", true)
		if err != nil {
			return nil, errors.New("无法查找托管工具账号")
		}
		if len(rows) > 1 {
			return nil, errors.New("存在多个托管工具账号，请先整理")
		}
		if len(rows) == 1 {
			copy := rows[0]
			a = &copy
		}
	}
	mapping := map[string]any{}
	allowed := map[int64][]string{}
	for _, m := range models {
		mapping[m] = m
	}
	for _, g := range groups {
		allowed[g] = append([]string{}, models...)
	}
	credentials := map[string]any{"api_key": key, "base_url": nativeExcelOrigin, "model_mapping": mapping}
	extra := map[string]any{"openai_passthrough": true, "native_excel_managed": true, "native_excel_source_account_id": source.ID}
	if a == nil {
		a, e = s.admin.CreateAccount(ctx, &CreateAccountInput{Name: fmt.Sprintf("Excel工具 · 来源 #%d", source.ID), Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: credentials, Extra: extra, Concurrency: 1, Priority: 0, RateMultiplier: source.RateMultiplier, GroupRateMultiplier: source.GroupRateMultiplier, SkipDefaultGroupBind: true})
		if e != nil || a == nil {
			return nil, errors.New("创建Excel工具账号失败")
		}
	}
	if a.Platform != PlatformOpenAI || a.Type != AccountTypeAPIKey || a.IsCredentialShadow() || !nativeExcelManaged(a) {
		return nil, errors.New("托管工具账号类型已改变")
	}
	if e = s.accounts.SetSchedulable(ctx, a.ID, false); e != nil {
		return nil, errors.New("暂停工具账号失败")
	}
	zero := int64(0)
	one := 1
	a, e = s.admin.UpdateAccount(ctx, a.ID, &UpdateAccountInput{Name: fmt.Sprintf("Excel工具 · 来源 #%d", source.ID), Credentials: credentials, Extra: extra, ProxyID: &zero, Concurrency: &one, Status: StatusActive, GroupIDs: &groups, GroupAllowedModels: allowed})
	if e != nil || a == nil {
		return nil, errors.New("配置工具账号或分组失败")
	}
	return a, nil
}
func (s *NativeExcelService) Connect(ctx context.Context, input NativeExcelConnectInput) (NativeExcelOperation, error) {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	return s.connectLocked(ctx, input)
}
func (s *NativeExcelService) connectLocked(ctx context.Context, input NativeExcelConnectInput) (NativeExcelOperation, error) {
	if input.SourceAccountID <= 0 {
		return NativeExcelOperation{}, errors.New("请选择OAuth来源账号")
	}
	if s.bridge == nil {
		return NativeExcelOperation{}, errors.New("Excel会话桥尚未连接")
	}
	bootstrap, e := s.bridge.Bootstrap(ctx)
	if e != nil {
		return NativeExcelOperation{}, e
	}
	if bootstrap.BaseURL != nativeExcelOrigin || len(bootstrap.APIKey) < 32 || len(bootstrap.APIKey) > 256 || strings.ContainsAny(bootstrap.APIKey, "\r\n\t ") {
		return NativeExcelOperation{}, errors.New("工具服务身份无效")
	}
	models, e := nativeExcelSelectModels(input.Models, bootstrap.Models)
	if e != nil {
		return NativeExcelOperation{}, e
	}
	if e = s.validateGroups(ctx, input.GroupIDs, models); e != nil {
		return NativeExcelOperation{}, e
	}
	timeout := input.TimeoutSeconds
	if timeout == 0 {
		timeout = 300
	}
	if timeout < 10 || timeout > 3600 {
		return NativeExcelOperation{}, errors.New("请求超时必须为10至3600秒")
	}
	session, source, e := s.sourceSession(ctx, input.SourceAccountID)
	if e != nil {
		return NativeExcelOperation{}, e
	}
	old, e := s.Config(ctx)
	if e != nil {
		return NativeExcelOperation{}, e
	}
	paused, e := s.pauseRoute(ctx, old)
	if e != nil {
		return NativeExcelOperation{}, e
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if _, e = s.bridge.Clear(ctx); e != nil {
		return NativeExcelOperation{}, e
	}
	managed, e := s.managedAccount(ctx, paused, source, bootstrap.APIKey, input.GroupIDs, models)
	if e != nil {
		return NativeExcelOperation{}, e
	}
	candidate := NativeExcelConfig{SourceIdentityHash: nativeExcelSessionIdentity(session.AccessToken, session.AccountID), Mode: "managed", Enabled: false, SourceAccountID: source.ID, ManagedAccountID: managed.ID, GroupIDs: append([]int64{}, input.GroupIDs...), Accounts: []int64{managed.ID}, Models: models, SidecarURL: nativeExcelOrigin, TimeoutSeconds: timeout, Generation: paused.Generation, RetiredAccounts: nativeExcelRetired(paused, []int64{managed.ID}), RetiredGroups: nativeExcelRetiredGroups(paused, input.GroupIDs)}
	candidate, e = s.persist(ctx, candidate, paused.revision)
	if e != nil {
		return NativeExcelOperation{}, e
	}
	bs, e := s.bridge.Session(ctx, session)
	if e != nil {
		return NativeExcelOperation{}, e
	}
	if !bs.Healthy || !bs.Configured || bs.Expired || !bs.AcceptingRequests || bs.SourceAccountID != source.ID {
		return NativeExcelOperation{}, errors.New("工具未接受所选账号会话")
	}
	// The source may have changed during the drain; do not publish a stale binding.
	fresh, e := s.accounts.GetByID(ctx, source.ID)
	if e != nil || nativeExcelSourceReason(fresh) != "" || func() bool {
		id, _ := nativeExcelIdentity(fresh, fresh.GetOpenAIAccessToken())
		return nativeExcelSessionIdentity(fresh.GetOpenAIAccessToken(), id) != candidate.SourceIdentityHash
	}() {
		_, _ = s.bridge.Clear(ctx)
		return NativeExcelOperation{}, errors.New("来源账号状态已改变，未开启工具选路")
	}
	s.sessionHash = nativeDigest(session.AccessToken + "\n" + session.AccountID)
	candidate.LastSyncAt = time.Now().UTC().Format(time.RFC3339)
	candidate.SessionExpiresAt = int64(bs.ExpiresAt)
	if e = s.accounts.SetSchedulable(ctx, managed.ID, true); e != nil {
		return NativeExcelOperation{}, errors.New("工具账号启用失败")
	}
	candidate.Enabled = true
	candidate, e = s.persist(ctx, candidate, candidate.revision)
	if e != nil {
		_ = s.accounts.SetSchedulable(context.Background(), managed.ID, false)
		return NativeExcelOperation{}, e
	}
	s.gate.unblock()
	return NativeExcelOperation{candidate, s.statusFor(ctx, candidate)}, nil
}
func (s *NativeExcelService) Disconnect(ctx context.Context) (NativeExcelOperation, error) {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	c, e := s.Config(ctx)
	if e != nil {
		return NativeExcelOperation{}, e
	}
	c, e = s.pauseRoute(ctx, c)
	if e != nil {
		return NativeExcelOperation{}, e
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if s.bridge != nil {
		if _, e = s.bridge.Clear(ctx); e != nil {
			return NativeExcelOperation{}, e
		}
	}
	c.SessionExpiresAt = 0
	c, e = s.persist(ctx, c, c.revision)
	if e != nil {
		return NativeExcelOperation{}, e
	}
	return NativeExcelOperation{c, s.statusFor(ctx, c)}, nil
}
func (s *NativeExcelService) Sync(ctx context.Context) (NativeExcelOperation, error) {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	c, e := s.Config(ctx)
	if e != nil {
		return NativeExcelOperation{}, e
	}
	if c.Mode != "managed" || c.SourceAccountID <= 0 {
		return NativeExcelOperation{}, errors.New("请先选择OAuth来源账号连接Excel")
	}
	return s.connectLocked(ctx, NativeExcelConnectInput{c.SourceAccountID, c.GroupIDs, c.Models, c.TimeoutSeconds})
}
func (s *NativeExcelService) ensureSession(ctx context.Context, c NativeExcelConfig) error {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	current, e := s.Config(ctx)
	if e != nil || !current.Enabled || current.Generation != c.Generation || current.SourceAccountID != c.SourceAccountID {
		return errors.New("Excel绑定已改变，请重新请求")
	}
	managed, e := s.accounts.GetByID(ctx, c.ManagedAccountID)
	if e != nil || !nativeExcelManaged(managed) || !managed.IsSchedulable() || nativeExcelAccount(c, managed) != nil {
		return errors.New("托管工具账号已停用、删除或配置改变")
	}
	session, _, e := s.sourceSession(ctx, c.SourceAccountID)
	if e != nil {
		return e
	}
	if c.SourceIdentityHash == "" || nativeExcelSessionIdentity(session.AccessToken, session.AccountID) != c.SourceIdentityHash {
		return errors.New("来源账号身份已改变，请重新连接Excel")
	}
	if s.bridge == nil {
		return errors.New("Excel会话桥尚未连接")
	}
	bs, e := s.bridge.Status(ctx)
	if e != nil {
		return e
	}
	if bs.Configured && bs.SourceAccountID != c.SourceAccountID {
		return errors.New("工具会话来源不一致，请重新连接")
	}
	fingerprint := nativeDigest(session.AccessToken + "\n" + session.AccountID)
	if !bs.Configured || bs.Expired || !bs.AcceptingRequests || int64(bs.ExpiresAt) != session.ExpiresAt || s.sessionHash != fingerprint {
		bs, e = s.bridge.Session(ctx, session)
		if e != nil {
			return e
		}
		if !bs.Healthy || !bs.Configured || bs.Expired || !bs.AcceptingRequests || bs.SourceAccountID != c.SourceAccountID {
			return errors.New("工具会话恢复失败")
		}
		s.sessionHash = fingerprint
		current.LastSyncAt = time.Now().UTC().Format(time.RFC3339)
		current.SessionExpiresAt = int64(bs.ExpiresAt)
		if _, e = s.persist(ctx, current, current.revision); e != nil {
			return e
		}
	}
	return nil
}
