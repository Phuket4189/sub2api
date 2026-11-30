package service

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"math"
	"net/mail"
	"sort"
	"strings"
	"sync"
	"time"
)

const poolQuotaLock int64 = 798341092

type PoolQuotaConfig struct {
	Enabled          bool    `json:"enabled"`
	RemainingPercent float64 `json:"remaining_percent"`
	Count            int     `json:"count"`
	Scope            string  `json:"scope"`
	Window           string  `json:"window"`
	IntervalSeconds  int     `json:"interval_seconds"`
	Email            string  `json:"email"`
}

func DefaultPoolQuotaConfig() PoolQuotaConfig {
	return PoolQuotaConfig{RemainingPercent: 20, Count: 5, Scope: "group", Window: "any", IntervalSeconds: 300}
}

func (c PoolQuotaConfig) Validate() error {
	if math.IsNaN(c.RemainingPercent) || math.IsInf(c.RemainingPercent, 0) || c.RemainingPercent < 0 || c.RemainingPercent >= 100 || c.Count < 1 || c.Count > 100000 || c.IntervalSeconds < 60 || c.IntervalSeconds > 3600 {
		return errors.New("额度比例须为 0–99.99，触发数量须为 1–100000，检查间隔须为 60–3600 秒")
	}
	if c.Scope != "group" && c.Scope != "all" {
		return errors.New("无效的号池范围")
	}
	if c.Window != "any" && c.Window != "5h" && c.Window != "7d" {
		return errors.New("无效的额度窗口")
	}
	if c.Enabled || c.Email != "" {
		addr, err := mail.ParseAddress(c.Email)
		if err != nil || addr.Address != c.Email || strings.ContainsAny(c.Email, "\r\n") {
			return errors.New("请填写有效的收件邮箱")
		}
	}
	return nil
}

type PoolQuotaEvent struct {
	ID         int64      `json:"id"`
	AccountID  int64      `json:"account_id"`
	Name       string     `json:"name"`
	Pool       string     `json:"pool"`
	Remaining  float64    `json:"remaining"`
	Window     string     `json:"window"`
	CreatedAt  time.Time  `json:"created_at"`
	CheckedAt  time.Time  `json:"checked_at"`
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
	Queued     bool       `json:"queued"`
}

type PoolQuotaMail struct {
	ID          int64            `json:"id"`
	Pool        string           `json:"pool"`
	Email       string           `json:"email"`
	Events      []PoolQuotaEvent `json:"events"`
	Status      string           `json:"status"`
	Attempts    int              `json:"attempts"`
	CreatedAt   time.Time        `json:"created_at"`
	SentAt      *time.Time       `json:"sent_at,omitempty"`
	NextAttempt time.Time        `json:"next_attempt"`
	Error       string           `json:"error,omitempty"`
}

type PoolQuotaState struct {
	Config    PoolQuotaConfig           `json:"config"`
	Active    map[string]PoolQuotaEvent `json:"active"`
	History   []PoolQuotaEvent          `json:"history"`
	Mails     []PoolQuotaMail           `json:"mails"`
	Sequence  int64                     `json:"sequence"`
	LastScan  *time.Time                `json:"last_scan,omitempty"`
	Unknown   int                       `json:"unknown"`
	Checked   int                       `json:"checked"`
	ScanError string                    `json:"scan_error,omitempty"`
	SMTPReady bool                      `json:"smtp_ready"`
}

type poolQuotaSample struct {
	Account   Account
	Remaining float64
	Window    string
	Valid     bool
	Known     map[string]bool
}

type poolQuotaMailer interface {
	GetSMTPConfig(context.Context) (*SMTPConfig, error)
	SendEmail(context.Context, string, string, string) error
}

type PoolQuotaAlertService struct {
	db       *sql.DB
	accounts AccountRepository
	quota    *OpenAIQuotaService
	usage    *AccountUsageService
	email    poolQuotaMailer
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

func ProvidePoolQuotaAlertService(db *sql.DB, accounts AccountRepository, quota *OpenAIQuotaService, usage *AccountUsageService, email *EmailService) *PoolQuotaAlertService {
	ctx, cancel := context.WithCancel(context.Background())
	s := &PoolQuotaAlertService{db: db, accounts: accounts, quota: quota, usage: usage, email: email, cancel: cancel}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := s.scan(ctx); err != nil && ctx.Err() == nil {
					slog.Warn("pool quota scan failed", "error", err)
				}
			}
		}
	}()
	return s
}

func (s *PoolQuotaAlertService) Stop() { s.cancel(); s.wg.Wait() }

type poolQuotaReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readPoolQuota(ctx context.Context, db poolQuotaReader) (*PoolQuotaState, error) {
	var raw []byte
	if err := db.QueryRowContext(ctx, "SELECT document FROM pool_quota_alert_state WHERE id=1").Scan(&raw); err != nil {
		return nil, err
	}
	st := &PoolQuotaState{Config: DefaultPoolQuotaConfig(), Active: map[string]PoolQuotaEvent{}, History: []PoolQuotaEvent{}, Mails: []PoolQuotaMail{}}
	if err := json.Unmarshal(raw, st); err != nil {
		return nil, err
	}
	return st, nil
}
func savePoolQuota(ctx context.Context, conn *sql.Conn, st *PoolQuotaState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, "UPDATE pool_quota_alert_state SET document=$1::jsonb WHERE id=1", string(raw))
	return err
}

// A dedicated connection holds the advisory lock throughout collection and delivery.
// All replicas and configuration writes use the same lock. The outbox is persisted
// before SMTP, and each successful delivery is persisted immediately afterwards.
func (s *PoolQuotaAlertService) locked(ctx context.Context, fn func(*sql.Conn) error) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var acquired bool
	if err = conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", poolQuotaLock).Scan(&acquired); err != nil {
		return err
	}
	if !acquired {
		return nil
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, e := conn.ExecContext(unlockCtx, "SELECT pg_advisory_unlock($1)", poolQuotaLock); e != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	return fn(conn)
}

func (s *PoolQuotaAlertService) Snapshot(ctx context.Context) (*PoolQuotaState, error) {
	st, err := readPoolQuota(ctx, s.db)
	if err != nil {
		return nil, err
	}
	smtp, e := s.email.GetSMTPConfig(ctx)
	st.SMTPReady = e == nil && smtp != nil && smtp.Host != "" && smtp.From != ""
	return st, nil
}

func (s *PoolQuotaAlertService) Update(ctx context.Context, cfg PoolQuotaConfig) error {
	cfg.Email = strings.TrimSpace(cfg.Email)
	if err := cfg.Validate(); err != nil {
		return err
	}
	applied := false
	err := s.locked(ctx, func(conn *sql.Conn) error {
		st, err := readPoolQuota(ctx, conn)
		if err != nil {
			return err
		}
		if st.Config != cfg {
			now := time.Now().UTC()
			// A saved rule starts a new observation cycle; keep an audit trail and cancel
			// unsent messages rather than sending a previous rule to a changed recipient.
			for _, event := range st.Active {
				event.ResolvedAt = &now
				st.History = append(st.History, event)
			}
			st.Active = map[string]PoolQuotaEvent{}
			for i := range st.Mails {
				if st.Mails[i].Status == "pending" {
					st.Mails[i].Status = "cancelled"
				}
			}
			st.LastScan = nil
		}
		st.Config = cfg
		trimPoolQuota(st)
		err = savePoolQuota(ctx, conn, st)
		applied = err == nil
		return err
	})
	if err == nil && !applied {
		return errors.New("正在检查额度，请稍后保存")
	}
	return err
}

func (s *PoolQuotaAlertService) sample(ctx context.Context, a Account, window string) poolQuotaSample {
	out := poolQuotaSample{Account: a}
	now := time.Now()
	candidates := map[string]*UsageProgress{}
	if a.IsOpenAIOAuth() && !a.IsShadow() {
		u, err := s.quota.QueryUsage(ctx, a.ID)
		if err != nil || u == nil || u.RateLimit == nil {
			return out
		}
		for _, w := range []*OpenAIRateLimitWindow{u.RateLimit.PrimaryWindow, u.RateLimit.SecondaryWindow} {
			if w == nil || w.ResetAt <= now.Unix() {
				continue
			}
			key := ""
			switch w.LimitWindowSeconds {
			case 18000:
				key = "5h"
			case 604800:
				key = "7d"
			}
			if key != "" {
				reset := time.Unix(w.ResetAt, 0)
				candidates[key] = &UsageProgress{Utilization: w.UsedPercent, ResetsAt: &reset}
			}
		}
	} else if a.Platform == "anthropic" && a.Type == "oauth" {
		raw, err := s.usage.fetchOAuthUsageRaw(ctx, &a)
		if err != nil || raw == nil {
			return out
		}
		u := s.usage.buildUsageInfo(raw, &now)
		candidates["5h"] = u.FiveHour
		candidates["7d"] = u.SevenDay
	} else {
		return out
	}
	out.Remaining, out.Window, out.Valid = poolQuotaRemaining(candidates, window, now)
	out.Known = map[string]bool{}
	for key := range candidates {
		_, _, valid := poolQuotaRemaining(candidates, key, now)
		out.Known[key] = valid
	}
	return out
}

func poolQuotaRemaining(windows map[string]*UsageProgress, selected string, now time.Time) (float64, string, bool) {
	remaining, name, valid := 100.0, "", false
	for _, key := range []string{"5h", "7d"} {
		w := windows[key]
		if selected != "any" && selected != key {
			continue
		}
		if w == nil || math.IsNaN(w.Utilization) || math.IsInf(w.Utilization, 0) || w.Utilization < 0 || (w.ResetsAt != nil && !w.ResetsAt.After(now)) {
			continue
		}
		r := math.Max(0, 100-w.Utilization)
		if !valid || r < remaining {
			remaining, name, valid = r, key, true
		}
	}
	return remaining, name, valid
}

func poolQuotaPools(a Account, scope string) []string {
	if scope == "all" {
		return []string{"全站"}
	}
	pools := []string{}
	seen := map[int64]bool{}
	for _, id := range a.GroupIDs {
		if !seen[id] {
			pools = append(pools, fmt.Sprintf("分组 #%d", id))
			seen[id] = true
		}
	}
	if len(pools) == 0 {
		pools = append(pools, "未分组")
	}
	return pools
}

func reducePoolQuota(st *PoolQuotaState, samples []poolQuotaSample, now time.Time) {
	seen := map[string]bool{}
	fresh := map[string]bool{}
	st.Unknown = 0
	st.Checked = 0
	for _, sample := range samples {
		if sample.Valid {
			st.Checked++
		} else {
			st.Unknown++
		}
		for _, pool := range poolQuotaPools(sample.Account, st.Config.Scope) {
			key := fmt.Sprintf("%s/%d", pool, sample.Account.ID)
			seen[key] = true
			if !sample.Valid {
				continue
			}
			event, exists := st.Active[key]
			if sample.Remaining > st.Config.RemainingPercent {
				// A missing previously-low window is unknown, not evidence of recovery.
				if exists && !sample.Known[event.Window] {
					continue
				}
				if exists {
					event.ResolvedAt = &now
					st.History = append(st.History, event)
					delete(st.Active, key)
				}
				continue
			}
			if !exists {
				st.Sequence++
				event = PoolQuotaEvent{ID: st.Sequence, AccountID: sample.Account.ID, Pool: pool, CreatedAt: now}
			}
			event.Name = sample.Account.Name
			event.Remaining = sample.Remaining
			event.Window = sample.Window
			event.CheckedAt = now
			st.Active[key] = event
			fresh[key] = true
		}
	}
	for key, event := range st.Active {
		if !seen[key] {
			event.ResolvedAt = &now
			st.History = append(st.History, event)
			delete(st.Active, key)
		}
	}
	buckets := map[string][]string{}
	for key, event := range st.Active {
		if fresh[key] && !event.Queued {
			buckets[event.Pool] = append(buckets[event.Pool], key)
		}
	}
	pools := []string{}
	for pool := range buckets {
		pools = append(pools, pool)
	}
	sort.Strings(pools)
	for _, pool := range pools {
		keys := buckets[pool]
		if len(keys) < st.Config.Count {
			continue
		}
		sort.Strings(keys)
		st.Sequence++
		m := PoolQuotaMail{ID: st.Sequence, Pool: pool, Email: st.Config.Email, Status: "pending", CreatedAt: now, NextAttempt: now, Events: []PoolQuotaEvent{}}
		for _, key := range keys {
			event := st.Active[key]
			event.Queued = true
			st.Active[key] = event
			m.Events = append(m.Events, event)
		}
		st.Mails = append(st.Mails, m)
	}
	st.LastScan = &now
	st.ScanError = ""
	trimPoolQuota(st)
}

func trimPoolQuota(st *PoolQuotaState) {
	if len(st.History) > 1000 {
		st.History = st.History[len(st.History)-1000:]
	}
	// Never drop the durable outbox when trimming delivery history.
	keep := make([]PoolQuotaMail, 0, len(st.Mails))
	done := 0
	for i := len(st.Mails) - 1; i >= 0; i-- {
		m := st.Mails[i]
		if m.Status == "pending" || done < 200 {
			keep = append(keep, m)
			if m.Status != "pending" {
				done++
			}
		}
	}
	for i, j := 0, len(keep)-1; i < j; i, j = i+1, j-1 {
		keep[i], keep[j] = keep[j], keep[i]
	}
	st.Mails = keep
}

func (s *PoolQuotaAlertService) scan(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, 4*time.Minute)
	defer cancel()
	return s.locked(ctx, func(conn *sql.Conn) error {
		st, err := readPoolQuota(ctx, conn)
		if err != nil {
			return err
		}
		if !st.Config.Enabled {
			return nil
		}
		if err = st.Config.Validate(); err != nil {
			return err
		}
		now := time.Now().UTC()
		if st.LastScan == nil || now.Sub(*st.LastScan) >= time.Duration(st.Config.IntervalSeconds)*time.Second {
			accounts, err := s.accounts.ListAllWithFilters(ctx, "", "", "", "", 0, "")
			if err != nil {
				return err
			}
			samples := make([]poolQuotaSample, len(accounts))
			jobs := make(chan int)
			var workers sync.WaitGroup
			for n := 0; n < 4; n++ {
				workers.Add(1)
				go func() {
					defer workers.Done()
					for i := range jobs {
						samples[i] = s.sample(ctx, accounts[i], st.Config.Window)
					}
				}()
			}
			for i := range accounts {
				jobs <- i
			}
			close(jobs)
			workers.Wait()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			reducePoolQuota(st, samples, time.Now().UTC())
			if err = savePoolQuota(ctx, conn, st); err != nil {
				return err
			}
		}
		return s.deliver(ctx, conn, st)
	})
}

func (s *PoolQuotaAlertService) deliver(ctx context.Context, conn *sql.Conn, st *PoolQuotaState) error {
	var err error
	for i := range st.Mails {
		m := &st.Mails[i]
		if m.Status != "pending" || time.Now().Before(m.NextAttempt) {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		m.Attempts++
		m.NextAttempt = time.Now().UTC().Add(5 * time.Minute)
		// Persist the retry deadline before making an external side effect.
		if err = savePoolQuota(ctx, conn, st); err != nil {
			return err
		}
		body := fmt.Sprintf("<h2>PhuketAI 号池额度告警</h2><p>%s：%d 个账号剩余额度低于或等于 %.2f%%。</p><p>记录时间：%s（UTC）。以下为触发时快照。</p><ul>", html.EscapeString(m.Pool), len(m.Events), st.Config.RemainingPercent, m.CreatedAt.Format(time.RFC3339))
		for _, e := range m.Events {
			body += fmt.Sprintf("<li>%s (#%d)：剩余 %.2f%%，%s 窗口</li>", html.EscapeString(e.Name), e.AccountID, e.Remaining, html.EscapeString(e.Window))
		}
		body += "</ul>"
		if e := s.email.SendEmail(ctx, m.Email, "PhuketAI 号池额度告警", body); e != nil {
			m.Error = "SMTP 发送失败，请检查邮件配置；5 分钟后重试"
		} else {
			sent := time.Now().UTC()
			m.Status = "sent"
			m.SentAt = &sent
			m.Error = ""
		}
		persistCtx, finish := context.WithTimeout(context.Background(), 10*time.Second)
		err = savePoolQuota(persistCtx, conn, st)
		finish()
		if err != nil {
			return err
		}
	}
	return nil
}
