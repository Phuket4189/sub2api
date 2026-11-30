package service

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const assistantSetting = "upstream_assistant_v1"

type AssistantResult struct {
	State      string    `json:"state"`
	Message    string    `json:"message"`
	CheckedAt  time.Time `json:"checked_at"`
	LatencyMS  int64     `json:"latency_ms"`
	HTTPStatus int       `json:"http_status,omitempty"`
	Balance    *float64  `json:"balance,omitempty"`
	Currency   string    `json:"currency,omitempty"`
	Scope      string    `json:"scope,omitempty"`
}
type AssistantMetadata struct {
	Models       []string  `json:"models"`
	ModelMessage string    `json:"model_message"`
	Ratio        *float64  `json:"ratio,omitempty"`
	RatioMessage string    `json:"ratio_message"`
	CheckedAt    time.Time `json:"checked_at"`
}
type AssistantKey struct {
	RatioPath  string            `json:"ratio_path,omitempty"`
	RatioField string            `json:"ratio_field,omitempty"`
	Metadata   AssistantMetadata `json:"metadata"`

	ID            string            `json:"id"`
	Name          string            `json:"name"`
	APIKey        string            `json:"api_key,omitempty"`
	Secret        string            `json:"secret,omitempty"`
	HasKey        bool              `json:"has_key"`
	Protocol      string            `json:"protocol"`
	Model         string            `json:"model"`
	Mode          string            `json:"mode"`
	Interval      int               `json:"interval"`
	Enabled       bool              `json:"enabled"`
	BalanceType   string            `json:"balance_type"`
	BalancePath   string            `json:"balance_path"`
	BalanceField  string            `json:"balance_field"`
	BalanceScale  float64           `json:"balance_scale"`
	Currency      string            `json:"currency"`
	Threshold     float64           `json:"threshold"`
	Probe         AssistantResult   `json:"probe"`
	BalanceResult AssistantResult   `json:"balance_result"`
	History       []AssistantResult `json:"history"`
}
type AssistantUpstream struct {
	ID   string         `json:"id"`
	Name string         `json:"name"`
	URL  string         `json:"url"`
	Keys []AssistantKey `json:"keys"`
}
type UpstreamAssistant struct {
	settings *SettingService
	mu       sync.Mutex
	busy     map[string]bool
	client   *http.Client
	aead     cipher.AEAD
}

func NewUpstreamAssistant(s *SettingService) *UpstreamAssistant {
	if s == nil || s.cfg == nil || len(s.cfg.JWT.Secret) < 16 {
		return nil
	}
	key := sha256.Sum256([]byte("upstream-assistant-v1:" + s.cfg.JWT.Secret))
	block, _ := aes.NewCipher(key[:])
	aead, _ := cipher.NewGCM(block)
	return &UpstreamAssistant{settings: s, busy: map[string]bool{}, aead: aead, client: &http.Client{
		Timeout: 45 * time.Second, Transport: &http.Transport{DialContext: safeDialContext, TLSHandshakeTimeout: 10 * time.Second, MaxIdleConns: 8, IdleConnTimeout: 30 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("不允许上游接口跳转") },
	}}
}
func (s *UpstreamAssistant) load(ctx context.Context) ([]AssistantUpstream, error) {
	raw, err := s.settings.settingRepo.GetValue(ctx, assistantSetting)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return []AssistantUpstream{}, nil
		}
		return nil, err
	}
	if raw == "" {
		return []AssistantUpstream{}, nil
	}
	var rows []AssistantUpstream
	err = json.Unmarshal([]byte(raw), &rows)
	return rows, err
}
func (s *UpstreamAssistant) save(ctx context.Context, rows []AssistantUpstream) error {
	raw, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	return s.settings.settingRepo.Set(ctx, assistantSetting, string(raw))
}
func assistantID() string { b := make([]byte, 12); _, _ = rand.Read(b); return hex.EncodeToString(b) }
func (s *UpstreamAssistant) encrypt(raw string) (string, error) {
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(s.aead.Seal(nonce, nonce, []byte(raw), nil)), nil
}
func (s *UpstreamAssistant) decrypt(raw string) (string, error) {
	b, e := base64.StdEncoding.DecodeString(raw)
	if e != nil || len(b) < s.aead.NonceSize() {
		return "", errors.New("Key 无法解密，请重新填写")
	}
	n := s.aead.NonceSize()
	plain, e := s.aead.Open(nil, b[:n], b[n:], nil)
	return string(plain), e
}
func assistantRedact(rows []AssistantUpstream) []AssistantUpstream {
	for i := range rows {
		for j := range rows[i].Keys {
			k := &rows[i].Keys[j]
			k.HasKey = k.Secret != ""
			k.Secret = ""
			k.APIKey = ""
		}
	}
	return rows
}
func (s *UpstreamAssistant) List(ctx context.Context) ([]AssistantUpstream, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, e := s.load(ctx)
	return assistantRedact(rows), e
}
func (s *UpstreamAssistant) Put(ctx context.Context, in AssistantUpstream) ([]AssistantUpstream, error) {
	u, e := url.Parse(strings.TrimSpace(in.URL))
	if e != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("上游地址必须是无用户名、参数的 HTTPS 地址")
	}
	if isBlockedHostname(u.Hostname()) || (net.ParseIP(u.Hostname()) != nil && isPrivateIP(net.ParseIP(u.Hostname()))) {
		return nil, errors.New("不允许该上游地址")
	}
	if len(in.Name) == 0 || len(in.Name) > 100 || len(in.Keys) > 30 {
		return nil, errors.New("请输入上游名称，每个上游最多 30 组 Key")
	}
	in.URL = strings.TrimRight(u.String(), "/")
	if strings.HasSuffix(in.URL, "/v1") || strings.HasSuffix(in.URL, "/v1beta") {
		return nil, errors.New("请填写上游根地址，不含 /v1 或 /v1beta")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, e := s.load(ctx)
	if e != nil {
		return nil, e
	}
	idx := -1
	old := map[string]AssistantKey{}
	for i, r := range rows {
		if r.ID == in.ID {
			idx = i
			for _, k := range r.Keys {
				old[k.ID] = k
			}
		}
	}
	if in.ID != "" && idx < 0 {
		return nil, errors.New("上游不存在")
	}
	if idx < 0 {
		if len(rows) >= 100 {
			return nil, errors.New("最多 100 个上游")
		}
		in.ID = assistantID()
	}
	seen := map[string]bool{}
	for i := range in.Keys {
		k := &in.Keys[i]
		prev, exists := old[k.ID]
		if k.ID != "" && !exists {
			return nil, errors.New("Key 标识无效")
		}
		if k.ID == "" {
			k.ID = assistantID()
		}
		if seen[k.ID] {
			return nil, errors.New("重复 Key 标识")
		}
		seen[k.ID] = true
		if k.Name == "" || len(k.Name) > 100 || len(k.Model) > 200 || strings.ContainsAny(k.Model, "/?#") {
			return nil, errors.New("请填写分组名称与有效模型")
		}
		if k.Enabled && k.Model == "" {
			return nil, errors.New("启用探针前请填写模型")
		}
		if k.Interval < 60 || k.Interval > 86400 {
			return nil, errors.New("检测间隔必须为 60–86400 秒")
		}
		if k.Mode != "low" && k.Mode != "standard" {
			return nil, errors.New("探针模式无效")
		}
		switch k.Protocol {
		case "openai", "responses", "anthropic", "gemini":
		default:
			return nil, errors.New("协议无效")
		}
		switch k.BalanceType {
		case "none", "newapi", "openai", "sub2api", "custom":
		default:
			return nil, errors.New("余额接口类型无效")
		}
		if k.BalanceType == "custom" {
			b, err := url.Parse(k.BalancePath)
			if err != nil || !strings.HasPrefix(k.BalancePath, "/") || strings.HasPrefix(k.BalancePath, "//") || b.Host != "" || b.Fragment != "" || b.RawQuery != "" || k.BalanceField == "" || k.BalanceScale <= 0 {
				return nil, errors.New("自定义余额需同站路径、JSON 字段及正数换算系数")
			}
		}
		if k.RatioPath != "" {
			b, err := url.Parse(k.RatioPath)
			if err != nil || !strings.HasPrefix(k.RatioPath, "/") || strings.HasPrefix(k.RatioPath, "//") || b.Host != "" || b.RawQuery != "" || b.Fragment != "" || k.RatioField == "" {
				return nil, errors.New("倍率查询需同站路径及 JSON 字段")
			}
		}
		if len(k.APIKey) > 4096 {
			return nil, errors.New("Key 太长")
		}
		if k.APIKey != "" && strings.TrimSpace(k.APIKey) == "" {
			return nil, errors.New("Key 不能为空白")
		}
		if k.APIKey != "" {
			k.Secret, e = s.encrypt(strings.TrimSpace(k.APIKey))
			if e != nil {
				return nil, e
			}
		} else {
			k.Secret = prev.Secret
		}
		if k.Secret == "" {
			return nil, errors.New("请填写 Key")
		}
		k.APIKey = ""
		k.HasKey = true
		// Ignore client-supplied results and reset stale observations on configuration changes.
		k.Probe = AssistantResult{}
		k.BalanceResult = AssistantResult{}
		k.History = nil
		k.Metadata = AssistantMetadata{}
		kCopy, pCopy := *k, prev
		pCopy.Probe = AssistantResult{}
		pCopy.BalanceResult = AssistantResult{}
		pCopy.History = nil
		pCopy.Metadata = AssistantMetadata{}
		pCopy.APIKey = ""
		pCopy.HasKey = true
		a, _ := json.Marshal(kCopy)
		b, _ := json.Marshal(pCopy)
		if exists && bytes.Equal(a, b) && idx >= 0 && rows[idx].URL == in.URL {
			k.Probe = prev.Probe
			k.BalanceResult = prev.BalanceResult
			k.History = prev.History
			k.Metadata = prev.Metadata
		}
	}
	if idx < 0 {
		rows = append(rows, in)
	} else {
		rows[idx] = in
	}
	if e = s.save(ctx, rows); e != nil {
		return nil, e
	}
	return assistantRedact(rows), nil
}
func (s *UpstreamAssistant) Delete(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, e := s.load(ctx)
	if e != nil {
		return e
	}
	for i, r := range rows {
		if r.ID == id {
			return s.save(ctx, append(rows[:i], rows[i+1:]...))
		}
	}
	return errors.New("上游不存在")
}
func (s *UpstreamAssistant) request(ctx context.Context, base, path, key, protocol string, body any) (map[string]any, int, error) {
	var reader io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		reader = bytes.NewReader(b)
	}
	method := "GET"
	if body != nil {
		method = "POST"
	}
	req, e := http.NewRequestWithContext(ctx, method, strings.TrimRight(base, "/")+path, reader)
	if e != nil {
		return nil, 0, e
	}
	req.Header.Set("Content-Type", "application/json")
	switch protocol {
	case "anthropic":
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", "2023-06-01")
	case "gemini":
		req.Header.Set("x-goog-api-key", key)
	default:
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, e := s.client.Do(req)
	if e != nil {
		return nil, 0, errors.New("上游连接失败或超时")
	}
	defer resp.Body.Close()
	raw, e := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if e != nil {
		return nil, resp.StatusCode, errors.New("响应读取失败")
	}
	var data map[string]any
	if json.Unmarshal(raw, &data) != nil {
		return nil, resp.StatusCode, fmt.Errorf("HTTP %d：上游返回非 JSON 响应", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := fmt.Sprintf("HTTP %d", resp.StatusCode)
		text := strings.ToLower(string(raw))
		switch {
		case strings.Contains(text, "quota") || strings.Contains(text, "balance"):
			msg += "：上游余额或额度不足"
		case resp.StatusCode == 401:
			msg += "：Key 无效或已过期"
		case resp.StatusCode == 403:
			msg += "：上游拒绝访问"
		case resp.StatusCode == 429:
			msg += "：上游限流"
		case resp.StatusCode >= 500:
			msg += "：上游服务异常"
		}
		return nil, resp.StatusCode, errors.New(msg)
	}
	if v, ok := data["success"].(bool); ok && !v {
		return nil, resp.StatusCode, errors.New("上游拒绝查询，请核对 Key 权限")
	}
	if v, ok := data["ok"].(bool); ok && !v {
		return nil, resp.StatusCode, errors.New("上游拒绝查询，请核对 Key 权限")
	}
	if data["error"] != nil {
		return nil, resp.StatusCode, errors.New("上游返回业务错误")
	}
	return data, resp.StatusCode, nil
}
func assistantField(d map[string]any, path string) any {
	var v any = d
	for _, part := range strings.Split(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[part]
	}
	return v
}
func assistantNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, !math.IsNaN(n) && !math.IsInf(n, 0)
	case string:
		f, e := strconv.ParseFloat(n, 64)
		return f, e == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	}
	return 0, false
}
func (s *UpstreamAssistant) balance(ctx context.Context, u AssistantUpstream, k AssistantKey, key string) AssistantResult {
	r := AssistantResult{State: "unknown", CheckedAt: time.Now(), Currency: k.Currency}
	start := time.Now()
	if k.BalanceType == "none" {
		r.State = "unsupported"
		r.Message = "未配置余额查询"
		return r
	}
	path, field, scale, scope := k.BalancePath, k.BalanceField, k.BalanceScale, "上游返回值"
	switch k.BalanceType {
	case "newapi":
		path = "/api/usage/token"
		field = "data.total_available"
		scale = 0.000002
		scope = "Key 剩余额度（USD）"
		r.Currency = "USD"
	case "openai":
		path = "/dashboard/billing/credit_grants"
		field = "total_available"
		scale = 1
		scope = "上游账户余额"
		r.Currency = "USD"
	case "sub2api":
		path = "/v1/usage"
		field = "balance"
		scale = 1
		scope = "上游账户余额"
		r.Currency = "USD"
	}
	d, status, e := s.request(ctx, u.URL, path, key, "openai", nil)
	r.HTTPStatus = status
	r.LatencyMS = time.Since(start).Milliseconds()
	r.Scope = scope
	if e != nil {
		r.Message = e.Error()
		return r
	}
	if k.BalanceType == "newapi" {
		if _, ok := assistantNumber(assistantField(d, "data.user_quota.total_available")); ok {
			field = "data.user_quota.total_available"
			r.Scope = "上游账户余额（USD）"
		}
	}
	if k.BalanceType == "sub2api" && d["mode"] == "quota_limited" {
		field = "remaining"
		r.Scope = "Key 剩余额度"
	}
	if k.BalanceType == "newapi" && field == "data.total_available" && assistantField(d, "data.unlimited_quota") == true {
		r.State = "unlimited"
		r.Message = "Key 不限额度；不代表上游账户余额充足"
		return r
	}
	amount, ok := assistantNumber(assistantField(d, field))
	if !ok {
		r.Message = "接口未提供余额字段，请选择自定义接口；不可视为余额为零"
		return r
	}
	amount *= scale
	if math.IsNaN(amount) || math.IsInf(amount, 0) {
		r.Message = "余额数值超出范围"
		return r
	}
	r.Balance = &amount
	r.State = "ok"
	r.Message = "查询成功"
	if amount <= k.Threshold {
		r.State = "low"
		r.Message = "余额低于告警阈值"
	}
	return r
}
func (s *UpstreamAssistant) probe(ctx context.Context, u AssistantUpstream, k AssistantKey, key string) AssistantResult {
	r := AssistantResult{State: "error", CheckedAt: time.Now()}
	start := time.Now()
	cap := 16
	prompt := "Reply with OK."
	if k.Mode == "standard" {
		cap = 256
		prompt = "Calculate 17 + 25. Answer with the number and one short sentence."
	}
	path := "/v1/chat/completions"
	var body any = map[string]any{"model": k.Model, "max_tokens": cap, "messages": []any{map[string]any{"role": "user", "content": prompt}}}
	switch k.Protocol {
	case "anthropic":
		path = "/v1/messages"
	case "responses":
		path = "/v1/responses"
		body = map[string]any{"model": k.Model, "input": prompt, "max_output_tokens": cap}
	case "gemini":
		path = "/v1beta/models/" + url.PathEscape(k.Model) + ":generateContent"
		body = map[string]any{"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": prompt}}}}, "generationConfig": map[string]any{"maxOutputTokens": cap}}
	}
	d, status, e := s.request(ctx, u.URL, path, key, k.Protocol, body)
	r.HTTPStatus = status
	r.LatencyMS = time.Since(start).Milliseconds()
	if e != nil {
		r.Message = e.Error()
		return r
	}
	visible := false
	switch k.Protocol {
	case "openai":
		if a, ok := d["choices"].([]any); ok {
			for _, v := range a {
				m, _ := v.(map[string]any)
				if t, ok := assistantField(m, "message.content").(string); ok && t != "" {
					visible = true
				}
				if a, ok := assistantField(m, "message.tool_calls").([]any); ok && len(a) > 0 {
					visible = true
				}
			}
		}
	case "anthropic":
		if a, ok := d["content"].([]any); ok {
			for _, v := range a {
				m, _ := v.(map[string]any)
				if t, ok := m["text"].(string); ok && m["type"] == "text" && t != "" {
					visible = true
				}
			}
		}
	case "responses":
		if a, ok := d["output"].([]any); ok {
			for _, v := range a {
				m, _ := v.(map[string]any)
				if m["type"] == "function_call" {
					visible = true
				}
				if a, ok := m["content"].([]any); ok {
					for _, v := range a {
						m, _ := v.(map[string]any)
						if t, ok := m["text"].(string); ok && t != "" {
							visible = true
						}
					}
				}
			}
		}
	case "gemini":
		if a, ok := d["candidates"].([]any); ok {
			for _, v := range a {
				m, _ := v.(map[string]any)
				if parts, ok := assistantField(m, "content.parts").([]any); ok {
					for _, part := range parts {
						p, _ := part.(map[string]any)
						if t, ok := p["text"].(string); ok && t != "" && p["thought"] != true {
							visible = true
						}
					}
				}
			}
		}
	}
	if !visible {
		r.State = "degraded"
		r.Message = "HTTP 成功但没有可见输出；思考模型可尝试标准探针"
		return r
	}
	r.State = "ok"
	r.Message = "模型响应正常"
	return r
}
func (s *UpstreamAssistant) Check(ctx context.Context, id, keyID string) error {
	s.mu.Lock()
	rows, e := s.load(ctx)
	if e != nil {
		s.mu.Unlock()
		return e
	}
	var up AssistantUpstream
	var key AssistantKey
	found := false
	for _, u := range rows {
		if u.ID == id {
			for _, k := range u.Keys {
				if k.ID == keyID {
					up = u
					key = k
					found = true
				}
			}
		}
	}
	if !found {
		s.mu.Unlock()
		return errors.New("分组 Key 不存在")
	}
	if key.Model == "" {
		s.mu.Unlock()
		return errors.New("请先填写检测模型")
	}
	if len(s.busy) >= 2 || s.busy[keyID] {
		s.mu.Unlock()
		return errors.New("已有检测运行中，请稍后重试")
	}
	s.busy[keyID] = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.busy, keyID); s.mu.Unlock() }()
	raw, e := s.decrypt(key.Secret)
	if e != nil {
		return errors.New("Key 解密失败，请重新填写")
	}
	metaCtx, metaCancel := context.WithTimeout(ctx, 8*time.Second)
	metadata := s.fetchMetadata(metaCtx, up.URL, key, raw, false)
	metaCancel()
	balance := s.balance(ctx, up, key, raw)
	probe := s.probe(ctx, up, key, raw)
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, e = s.load(ctx)
	if e != nil {
		return e
	}
	for i := range rows {
		if rows[i].ID == id && rows[i].URL == up.URL {
			for j := range rows[i].Keys {
				current := &rows[i].Keys[j]
				if current.ID == keyID && assistantConfigEqual(*current, key) {
					current.Metadata = metadata
					current.Probe = probe
					current.BalanceResult = balance
					current.History = append(current.History, probe)
					if len(current.History) > 30 {
						current.History = current.History[len(current.History)-30:]
					}
				}
			}
		}
	}
	return s.save(ctx, rows)
}

// Server-side scheduling is independent of an open browser; business scheduling is never modified.
func (s *UpstreamAssistant) Run(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.mu.Lock()
			rows, e := s.load(ctx)
			s.mu.Unlock()
			if e != nil {
				continue
			}
			for _, u := range rows {
				for _, k := range u.Keys {
					if k.Enabled && time.Since(k.Probe.CheckedAt) >= time.Duration(k.Interval)*time.Second {
						job, cancel := context.WithTimeout(ctx, 100*time.Second)
						_ = s.Check(job, u.ID, k.ID)
						cancel()
					}
				}
			}
		}
	}
}

func assistantConfigEqual(a, b AssistantKey) bool {
	a.Probe = AssistantResult{}
	a.BalanceResult = AssistantResult{}
	a.History = nil
	a.Metadata = AssistantMetadata{}
	b.Probe = AssistantResult{}
	b.BalanceResult = AssistantResult{}
	b.History = nil
	b.Metadata = AssistantMetadata{}
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// Discover permits an unsaved Key, or resolves a saved secret only for its original upstream URL.
func (s *UpstreamAssistant) Discover(ctx context.Context, in AssistantUpstream) (AssistantMetadata, error) {
	if len(in.Keys) != 1 {
		return AssistantMetadata{}, errors.New("请选择一个分组 Key")
	}
	u, e := url.Parse(in.URL)
	if e != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return AssistantMetadata{}, errors.New("请输入有效 HTTPS 根地址")
	}
	k := in.Keys[0]
	raw := strings.TrimSpace(k.APIKey)
	if raw == "" {
		s.mu.Lock()
		rows, err := s.load(ctx)
		s.mu.Unlock()
		if err != nil {
			return AssistantMetadata{}, err
		}
		for _, r := range rows {
			if r.ID == in.ID && r.URL == strings.TrimRight(in.URL, "/") {
				for _, saved := range r.Keys {
					if saved.ID == k.ID {
						raw, e = s.decrypt(saved.Secret)
					}
				}
			}
		}
	}
	if raw == "" || e != nil {
		return AssistantMetadata{}, errors.New("请填写 Key；修改上游地址后需重新填写")
	}
	if k.RatioPath != "" {
		p, err := url.Parse(k.RatioPath)
		if err != nil || !strings.HasPrefix(k.RatioPath, "/") || strings.HasPrefix(k.RatioPath, "//") || p.Host != "" || p.RawQuery != "" || p.Fragment != "" || k.RatioField == "" {
			return AssistantMetadata{}, errors.New("倍率查询需同站路径及 JSON 字段")
		}
	}
	meta := s.fetchMetadata(ctx, strings.TrimRight(in.URL, "/"), k, raw, true)
	// Persist observations only when saved connection/configuration still matches.
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.load(ctx)
	if err != nil {
		return meta, err
	}
	for i := range rows {
		if rows[i].ID == in.ID && rows[i].URL == strings.TrimRight(in.URL, "/") {
			for j := range rows[i].Keys {
				current := &rows[i].Keys[j]
				secret, _ := s.decrypt(current.Secret)
				if current.ID == k.ID && secret == raw && current.Protocol == k.Protocol && current.RatioPath == k.RatioPath && current.RatioField == k.RatioField {
					current.Metadata = meta
				}
			}
		}
	}
	return meta, s.save(ctx, rows)
}
func (s *UpstreamAssistant) fetchMetadata(ctx context.Context, base string, k AssistantKey, raw string, models bool) AssistantMetadata {
	m := AssistantMetadata{Models: k.Metadata.Models, ModelMessage: k.Metadata.ModelMessage, RatioMessage: "上游未提供此 Key 的分组倍率", CheckedAt: time.Now()}
	if models {
		m.Models = []string{}
		path := "/v1/models"
		if k.Protocol == "gemini" {
			path = "/v1beta/models"
		}
		d, _, e := s.request(ctx, base, path, raw, k.Protocol, nil)
		if e != nil {
			m.ModelMessage = e.Error()
		} else {
			seen := map[string]bool{}
			items, _ := d["data"].([]any)
			if k.Protocol == "gemini" {
				items, _ = d["models"].([]any)
			}
			for _, v := range items {
				row, _ := v.(map[string]any)
				id, _ := row["id"].(string)
				if k.Protocol == "gemini" {
					id, _ = row["name"].(string)
					id = strings.TrimPrefix(id, "models/")
				}
				if id != "" && len(id) <= 200 && !strings.ContainsAny(id, "/?#") && !seen[id] {
					m.Models = append(m.Models, id)
					seen[id] = true
				}
			}
			sort.Strings(m.Models)
			m.ModelMessage = "模型列表已同步"
			if len(m.Models) == 0 {
				m.ModelMessage = "上游未返回可选模型，可手动输入"
			}
		}
	}
	paths := []string{"/v1/sub2api/billing", "/v1/usage", "/api/usage/token"}
	if k.RatioPath != "" {
		paths = []string{k.RatioPath}
	}
	for _, path := range paths {
		if ctx.Err() != nil {
			break
		}
		d, _, e := s.request(ctx, base, path, raw, "openai", nil)
		if e != nil {
			if k.RatioPath != "" {
				m.RatioMessage = e.Error()
			}
			continue
		}
		if path == "/v1/sub2api/billing" && k.RatioPath == "" {
			body, _ := json.Marshal(d)
			billing, err := parseUpstreamBillingProbeResponse(body)
			if err != nil {
				m.RatioMessage = "上游计费声明校验失败"
				continue
			}
			if rate, ok := upstreamBillingRateAt(billing, time.Now()); ok {
				m.Ratio = &rate
				m.RatioMessage = fmt.Sprintf("已同步当前有效倍率（与账号管理一致）；分组倍率 %v", billing["group_rate_multiplier"])
				if user, ok := billing["user_rate_multiplier"]; ok {
					m.RatioMessage += fmt.Sprintf("；用户专属倍率 %v", user)
				}
				if billing["peak_rate_enabled"] == true {
					m.RatioMessage += "；已计入当前峰时规则"
				}
				return m
			}
			continue
		}
		fields := []string{"group.rate_multiplier", "data.group.rate_multiplier", "group_ratio", "data.group_ratio", "rate_multiplier", "data.rate_multiplier"}
		if k.RatioPath != "" {
			fields = []string{k.RatioField}
		}
		for _, field := range fields {
			if v, ok := assistantNumber(assistantField(d, field)); ok && v >= 0 {
				m.Ratio = &v
				m.RatioMessage = "已同步上游倍率"
				return m
			}
		}
	}
	return m
}
