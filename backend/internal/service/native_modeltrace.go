package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"time"

	mt "github.com/Wei-Shaw/sub2api/internal/service/native_modeltrace"
)

type NativeAttributionResult struct {
	Text          string `json:"text"`
	Error         string `json:"error"`
	ObservedModel string `json:"observed_model"`
	UpstreamModel string `json:"upstream_model,omitempty"`
	Transport     string `json:"transport,omitempty"`
	Complete      bool   `json:"complete"`
}
type NativeToolAccount struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Type     string `json:"type"`
}
type NativeModelTraceService struct {
	db       *sql.DB
	accounts AccountRepository
	tester   *AccountTestService
	monitor  *mt.Server
	saveMu   sync.Mutex
}

func NewNativeModelTraceService(db *sql.DB, accounts AccountRepository, tester *AccountTestService) *NativeModelTraceService {
	return &NativeModelTraceService{db: db, accounts: accounts, tester: tester, monitor: mt.New()}
}
func (s *NativeModelTraceService) Start() error {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	c, e := s.Config(context.Background())
	if e != nil {
		return e
	}
	raw, _ := json.Marshal(c)
	if _, e = s.monitor.ApplyConfig(context.Background(), &mt.ApplyConfigRequest{ConfigJson: raw}); e != nil {
		return e
	}
	s.monitor.Start(s)
	return nil
}
func (s *NativeModelTraceService) Stop() { s.monitor.Stop() }
func (s *NativeModelTraceService) Config(ctx context.Context) (mt.Config, error) {
	raw, _, e := nativeToolConfig(ctx, s.db, "modeltrace")
	if e != nil {
		return mt.Config{}, e
	}
	return mt.Parse(raw)
}
func nativeModelTraceEligible(a *Account) bool {
	return a != nil && a.Platform == PlatformOpenAI && a.Type == AccountTypeOAuth && !a.IsCredentialShadow() && !a.IsOpenAIPersonalAccessToken() && !a.IsOpenAIAgentIdentity() && !a.IsExcelBPSEnabled() && a.UsesOpenAICodexProtocol()
}

type NativeModelTraceAccount struct {
	NativeToolAccount
	Available         bool   `json:"available"`
	UnavailableReason string `json:"unavailable_reason,omitempty"`
}

func (s *NativeModelTraceService) Accounts(ctx context.Context) ([]NativeModelTraceAccount, error) {
	rows, e := s.accounts.ListByPlatform(ctx, PlatformOpenAI)
	if e != nil {
		return nil, e
	}
	out := []NativeModelTraceAccount{}
	for _, a := range rows {
		if nativeModelTraceEligible(&a) {
			out = append(out, NativeModelTraceAccount{NativeToolAccount: NativeToolAccount{a.ID, a.Name, a.Platform, a.Type}, Available: a.IsSchedulable(), UnavailableReason: nativeModelTraceReadiness(&a)})
		}
	}
	return out, nil
}
func (s *NativeModelTraceService) Save(ctx context.Context, raw []byte) (mt.Config, error) {
	c, e := mt.Parse(raw)
	if e != nil {
		return c, e
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	if c, e = s.discover(ctx, c); e != nil {
		return c, e
	}
	for _, item := range c.Accounts {
		a, e := s.accounts.GetByID(ctx, item.ID)
		if e != nil || !nativeModelTraceEligible(a) {
			return c, errors.New("仅支持官方 Codex OAuth 账号；不支持 BPS、影子、PAT 或 agent 账号")
		}
	}
	normalized, _ := json.Marshal(c)
	if e = nativeSaveToolConfig(ctx, s.db, "modeltrace", normalized); e != nil {
		return c, e
	}
	_, e = s.monitor.ApplyConfig(ctx, &mt.ApplyConfigRequest{ConfigJson: normalized})
	return c, e
}
func (s *NativeModelTraceService) Status(ctx context.Context) (*mt.HealthResponse, error) {
	return s.monitor.Health(ctx, &mt.HealthRequest{})
}
func (s *NativeModelTraceService) Check(ctx context.Context) (*mt.TestConfigResponse, error) {
	c, e := s.Config(ctx)
	if e != nil {
		return nil, e
	}
	raw, _ := json.Marshal(c)
	return s.monitor.TestConfig(ctx, &mt.TestConfigRequest{ConfigJson: raw})
}
func (s *NativeModelTraceService) KVGet(ctx context.Context, r *mt.KVGetRequest) (*mt.KVGetResponse, error) {
	if r == nil || r.Namespace != "modeltrace-v1" {
		return nil, errors.New("invalid native history namespace")
	}
	var value []byte
	e := s.db.QueryRowContext(ctx, `SELECT value FROM native_modeltrace_kv WHERE key=$1`, r.Key).Scan(&value)
	if errors.Is(e, sql.ErrNoRows) {
		return &mt.KVGetResponse{}, nil
	}
	return &mt.KVGetResponse{Found: e == nil, Value: value}, e
}
func (s *NativeModelTraceService) KVSet(ctx context.Context, r *mt.KVSetRequest) (*mt.KVSetResponse, error) {
	if r == nil || r.Namespace != "modeltrace-v1" || len(r.Key) > 160 || len(r.Value) > 240<<10 {
		return nil, errors.New("invalid native history value")
	}
	_, e := s.db.ExecContext(ctx, `INSERT INTO native_modeltrace_kv(key,value)VALUES($1,$2) ON CONFLICT(key)DO UPDATE SET value=EXCLUDED.value,updated_at=NOW()`, r.Key, r.Value)
	return &mt.KVSetResponse{}, e
}
func (s *NativeModelTraceService) ProbeAccount(ctx context.Context, r *mt.ProbeAccountRequest) (*mt.ProbeAccountResponse, error) {
	if r == nil || r.AccountId <= 0 || !nativeAttributionRunID.MatchString(r.RunId) || len(r.Model) > 200 || len(r.Prompt) == 0 || len(r.Prompt) > 64000 {
		return nil, errors.New("invalid attribution probe")
	}
	a, e := s.accounts.GetByID(ctx, r.AccountId)
	if e != nil || !nativeModelTraceEligible(a) || !a.IsSchedulable() {
		return nil, errors.New("official Codex OAuth account unavailable")
	}
	if e = s.claim(ctx, r); e != nil {
		return nil, e
	}
	out := s.tester.RunNativeAttributionProbe(ctx, r.AccountId, r.Model, r.Prompt)
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, e = s.db.ExecContext(persist, `UPDATE native_modeltrace_runs SET complete=$2,completed_at=NOW() WHERE run_id=$1 AND completed_at IS NULL`, r.RunId, out.Complete && out.Error == ""); e != nil {
		return nil, e
	}
	return &mt.ProbeAccountResponse{Text: out.Text, Error: out.Error, ObservedModel: out.ObservedModel, UpstreamModel: out.UpstreamModel, Transport: out.Transport, Complete: out.Complete}, nil
}

func nativeModelTraceReadiness(a *Account) string {
	if !nativeModelTraceEligible(a) {
		return "account_ineligible"
	}
	if a.AutoPauseOnExpired && a.ExpiresAt != nil && !time.Now().Before(*a.ExpiresAt) {
		return "account_expired"
	}
	if !a.IsSchedulable() {
		return "account_unavailable"
	}
	return ""
}
func (s *NativeModelTraceService) AccountReadiness(ctx context.Context, id int64) string {
	a, e := s.accounts.GetByID(ctx, id)
	if e != nil {
		return "account_unavailable"
	}
	return nativeModelTraceReadiness(a)
}
func (s *NativeModelTraceService) discover(ctx context.Context, c mt.Config) (mt.Config, error) {
	if !c.AutoDiscover {
		return c, nil
	}
	rows, e := s.accounts.ListByPlatform(ctx, PlatformOpenAI)
	if e != nil {
		return c, e
	}
	ids := []int64{}
	for _, a := range rows {
		if nativeModelTraceEligible(&a) {
			ids = append(ids, a.ID)
		}
	}
	out, _, e := mt.Reconcile(c, ids)
	return out, e
}

// Called by the monitor lifecycle, independently of page views and model requests.
func (s *NativeModelTraceService) SyncAccounts(ctx context.Context) error {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	c, e := s.Config(ctx)
	if e != nil {
		return e
	}
	if !c.AutoDiscover {
		return nil
	}
	next, e := s.discover(ctx, c)
	if e != nil {
		return e
	}
	if mt.ConfigHash(c) == mt.ConfigHash(next) {
		return nil
	}
	raw, _ := json.Marshal(next)
	if e = nativeSaveToolConfig(ctx, s.db, "modeltrace", raw); e != nil {
		return e
	}
	_, e = s.monitor.ApplyConfig(ctx, &mt.ApplyConfigRequest{ConfigJson: raw})
	return e
}
