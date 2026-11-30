package native_modeltrace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"
)

const historyNamespace = "modeltrace-v1"

type Record struct {
	RunID         string `json:"run_id"`
	AccountID     int64  `json:"account_id"`
	Model         string `json:"model"`
	ExpectedModel string `json:"expected_model"`
	StartedAt     int64  `json:"started_at"`
	FinishedAt    int64  `json:"finished_at"`
	Score
	Paused   bool            `json:"paused"`
	Action   string          `json:"action"`
	Evidence []ProbeEvidence `json:"evidence,omitempty"`
}

// ProbeEvidence is the synthetic challenge and the exact response captured for
// an administrator. It contains no user conversation. Bounds keep the shared
// history document small even when an upstream ignores the output limit.
type ProbeEvidence struct {
	Index             int    `json:"index"`
	ChallengeID       string `json:"challenge_id"`
	Prompt            string `json:"prompt"`
	ExpectedCount     int    `json:"expected_count"`
	Response          string `json:"response,omitempty"`
	ObservedModel     string `json:"observed_model,omitempty"`
	UpstreamModel     string `json:"upstream_model,omitempty"`
	Transport         string `json:"transport,omitempty"`
	Complete          bool   `json:"complete"`
	Error             string `json:"error,omitempty"`
	PromptTruncated   bool   `json:"prompt_truncated,omitempty"`
	ResponseTruncated bool   `json:"response_truncated,omitempty"`
}

const (
	maxEvidencePromptBytes   = 4 << 10
	maxEvidenceResponseBytes = 8 << 10
	maxEvidenceRecords       = 5
)

func boundEvidence(value string, limit int) (string, bool) {
	if len(value) <= limit {
		return value, false
	}
	value = value[:limit]
	for len(value) > 0 && value[len(value)-1]&0xc0 == 0x80 {
		value = value[:len(value)-1]
	}
	return value, true
}

func evidenceFor(index int, challenge Challenge, result *ProbeAccountResponse, err error) ProbeEvidence {
	evidence := ProbeEvidence{Index: index, ChallengeID: challenge.ID, ExpectedCount: challenge.ExpectedCount}
	evidence.Prompt, evidence.PromptTruncated = boundEvidence(challenge.Prompt, maxEvidencePromptBytes)
	if result != nil {
		var truncated bool
		evidence.Response, truncated = boundEvidence(result.Text, maxEvidenceResponseBytes)
		evidence.ResponseTruncated = truncated
		evidence.ObservedModel, evidence.UpstreamModel, evidence.Transport = result.ObservedModel, result.UpstreamModel, result.Transport
		evidence.Complete = result.Complete
		evidence.Error = result.Error
	}
	if err != nil && evidence.Error == "" {
		evidence.Error = "probe request failed"
	}
	return evidence
}

func (s *Server) loop(ctx context.Context) {
	defer s.wg.Done()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var lastSync time.Time
	for {
		var now time.Time
		select {
		case <-ctx.Done():
			return
		case now = <-ticker.C:
		}
		s.mu.Lock()
		host := s.host
		loaded := s.historyLoaded
		s.mu.Unlock()
		if host == nil {
			continue
		}
		if syncer, ok := host.(interface{ SyncAccounts(context.Context) error }); ok && now.Sub(lastSync) >= 30*time.Second {
			syncCtx, done := context.WithTimeout(ctx, 10*time.Second)
			err := syncer.SyncAccounts(syncCtx)
			done()
			if err != nil {
				s.setError("自动同步账号失败：" + err.Error())
				continue
			}
			lastSync = now
		}
		if !loaded {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			s.loadHistory(ctx, host)
			cancel()
		}
		s.mu.Lock()
		if !s.config.Enabled || s.running || s.next.IsZero() || now.Before(s.next) || !s.historyLoaded {
			s.mu.Unlock()
			continue
		}
		c := s.config
		c.Accounts = append([]Account(nil), c.Accounts...)
		gen := s.generation
		window := s.next.Truncate(10 * time.Minute)
		s.next = now.Truncate(10 * time.Minute).Add(10 * time.Minute)
		s.running = true
		ctx, cancel := context.WithTimeout(ctx, 9*time.Minute+30*time.Second)
		s.cancel = cancel
		s.mu.Unlock()
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer cancel()
			s.runCycle(ctx, host, c, gen, window)
			s.mu.Lock()
			s.running = false
			s.cancel = nil
			s.mu.Unlock()
		}()
	}
}
func (s *Server) loadHistory(ctx context.Context, host Host) {
	s.historyMu.Lock()
	defer s.historyMu.Unlock()
	r, e := host.KVGet(ctx, &KVGetRequest{Namespace: historyNamespace, Key: "history"})
	if e != nil || r == nil {
		s.setError("历史存储暂不可用，暂不发起检测")
		return
	}
	rows := []Record{}
	if r.Found && (len(r.Value) > 240<<10 || json.Unmarshal(r.Value, &rows) != nil) {
		s.setError("历史记录无法读取，暂不发起检测")
		return
	}
	if len(rows) > 100 {
		rows = rows[:100]
	}
	s.mu.Lock()
	s.recent = rows
	s.historyLoaded = true
	s.lastError = ""
	s.mu.Unlock()
}
func (s *Server) setError(value string) { s.mu.Lock(); s.lastError = value; s.mu.Unlock() }
func (s *Server) active(ctx context.Context, gen uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return ctx.Err() == nil && s.config.Enabled && s.generation == gen
}
func runKey(a Account, window time.Time, c Config) string {
	b, _ := json.Marshal([]any{a.ID, a.Model, a.ExpectedModel, window.Unix(), c, AlgorithmCommit, BankSHA256})
	sum := sha256.Sum256(b)
	return "mt-" + hex.EncodeToString(sum[:24])
}

// Each account receives at most one three-challenge batch per window. A
// durable cursor changes the next starting account when the shared time budget
// runs out, so slow accounts cannot permanently starve the tail of the list.
func (s *Server) runCycle(ctx context.Context, host Host, c Config, gen uint64, window time.Time) {
	s.setError("")
	cursor, err := host.KVGet(ctx, &KVGetRequest{Namespace: historyNamespace, Key: "rotation-next-account"})
	if err != nil || cursor == nil {
		s.setError("轮转检查点不可用，暂不发起检测")
		return
	}
	var nextID int64
	if cursor.Found && json.Unmarshal(cursor.Value, &nextID) != nil {
		s.setError("轮转检查点无效，暂不发起检测")
		return
	}
	start := 0
	for i, a := range c.Accounts {
		if a.ID == nextID {
			start = i
			break
		}
	}
	s.mu.Lock()
	s.cycleWindow, s.cycleAttempted, s.cycleDeferred = window.Unix(), 0, nil
	s.mu.Unlock()
	for n := 0; n < len(c.Accounts); n++ {
		index := (start + n) % len(c.Accounts)
		a := c.Accounts[index]
		if !s.active(ctx, gen) {
			if ctx.Err() != nil {
				deferred := make([]int64, 0, len(c.Accounts)-n)
				for k := n; k < len(c.Accounts); k++ {
					deferred = append(deferred, c.Accounts[(start+k)%len(c.Accounts)].ID)
				}
				s.mu.Lock()
				s.cycleDeferred = deferred
				s.mu.Unlock()
				persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				for _, id := range deferred {
					for _, item := range c.Accounts {
						if item.ID != id {
							continue
						}
						s.persistRecord(persist, host, Record{RunID: runKey(item, window, c), AccountID: id, Model: item.Model, ExpectedModel: item.ExpectedModel, StartedAt: time.Now().Unix(), FinishedAt: time.Now().Unix(), Score: Score{Status: "inconclusive", Reason: "cycle_budget_exhausted"}, Action: "deferred"})
						break
					}
				}
				cancel()
			}
			break
		}
		// Claim the next start before model work. A restart will advance instead
		// of starting with the same slow account again.
		value, _ := json.Marshal(c.Accounts[(index+1)%len(c.Accounts)].ID)
		if _, err := host.KVSet(ctx, &KVSetRequest{Namespace: historyNamespace, Key: "rotation-next-account", Value: value}); err != nil {
			s.setError("轮转检查点写入失败，跳过本轮剩余账号")
			return
		}
		s.runAccount(ctx, host, c, a, gen, window)
		s.mu.Lock()
		s.cycleAttempted++
		s.mu.Unlock()
	}
	if ctx.Err() != nil {
		s.setError("本轮达到时间预算或配置已变更；未完成账号延期检测，不重复调用")
	}
}

func (s *Server) runAccount(ctx context.Context, host Host, c Config, a Account, gen uint64, window time.Time) {
	if !s.active(ctx, gen) {
		return
	}
	id := runKey(a, window, c)
	key := fmt.Sprintf("checkpoint-%d", a.ID)
	checkpoint, e := host.KVGet(ctx, &KVGetRequest{Namespace: historyNamespace, Key: key})
	if e != nil || checkpoint == nil {
		s.setError("检查点存储不可用，跳过本轮")
		return
	}
	var previous int64
	if checkpoint.Found && json.Unmarshal(checkpoint.Value, &previous) != nil {
		s.setError("检查点无效，跳过本轮")
		return
	}
	if previous >= window.Unix() {
		s.mu.Lock()
		exists := false
		for _, r := range s.recent {
			if r.RunID == id {
				exists = true
				break
			}
		}
		s.mu.Unlock()
		if previous == window.Unix() && !exists {
			s.persistRecord(ctx, host, Record{RunID: id, AccountID: a.ID, Model: a.Model, ExpectedModel: a.ExpectedModel, StartedAt: time.Now().Unix(), FinishedAt: time.Now().Unix(), Score: Score{Status: "inconclusive", Reason: "checkpoint_already_claimed"}, Action: "skipped_after_restart"})
		}
		return
	}
	value, _ := json.Marshal(window.Unix())
	if _, e = host.KVSet(ctx, &KVSetRequest{Namespace: historyNamespace, Key: key, Value: value}); e != nil {
		s.setError("检查点写入失败，跳过本轮")
		return
	}
	record := Record{RunID: id, AccountID: a.ID, Model: a.Model, ExpectedModel: a.ExpectedModel, StartedAt: time.Now().Unix(), Score: Score{Status: "inconclusive", Reason: "not_completed"}, Action: "none"}
	finish := func() {
		record.FinishedAt = time.Now().Unix()
		persist, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer done()
		if !s.persistRecord(persist, host, record) {
			s.setError("归因历史写入失败")
		}
	}
	if readiness, ok := host.(interface {
		AccountReadiness(context.Context, int64) string
	}); ok {
		if reason := readiness.AccountReadiness(ctx, a.ID); reason != "" {
			record.Reason = reason
			record.Action = "skipped_unavailable"
			finish()
			return
		}
	}
	workerCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	generated, e := s.worker(workerCtx, map[string]any{"op": "challenges"})
	cancel()
	if e != nil || len(generated.Challenges) != 3 || generated.BankSHA256 != BankSHA256 || generated.AlgorithmCommit != AlgorithmCommit {
		record.Reason = "scorer_unavailable"
		finish()
		return
	}
	outputs := make([]Output, 0, 3)
	record.Evidence = make([]ProbeEvidence, 0, len(generated.Challenges))
	lastRun := ""
	for i, ch := range generated.Challenges {
		if !s.active(ctx, gen) {
			record.Reason = "configuration_changed"
			if ctx.Err() == context.DeadlineExceeded {
				record.Reason = "cycle_budget_exhausted"
				record.Action = "deferred"
			}
			finish()
			return
		}
		lastRun = fmt.Sprintf("%s-%d", id, i+1)
		probeCtx, done := context.WithTimeout(ctx, 120*time.Second)
		r, err := host.ProbeAccount(probeCtx, &ProbeAccountRequest{AccountId: a.ID, Model: a.Model, Prompt: ch.Prompt, RunId: lastRun, ConfigHash: ConfigHash(c)})
		done()
		record.Evidence = append(record.Evidence, evidenceFor(i+1, ch, r, err))
		if err != nil || r == nil || !r.Complete || r.Error != "" {
			record.Reason = "probe_error_or_incomplete"
			if ctx.Err() != nil {
				record.Reason = "cycle_budget_exhausted"
				record.Action = "deferred"
			}
			finish()
			return
		}
		outputs = append(outputs, Output{ChallengeID: ch.ID, ExpectedCount: ch.ExpectedCount, Text: r.Text, Complete: true})
	}
	workerCtx, cancel = context.WithTimeout(ctx, 20*time.Second)
	scored, e := s.worker(workerCtx, map[string]any{"op": "score", "expected_model": a.ExpectedModel, "outputs": outputs, "min_probability": c.MinProbability, "min_margin": c.MinMargin})
	cancel()
	outputs = nil
	if e != nil {
		record.Reason = "scorer_unavailable"
		finish()
		return
	}
	record.Score = scored.Score
	if record.Status != "consistent" && record.Status != "mismatch" && record.Status != "inconclusive" {
		record.Score = Score{Status: "inconclusive", Reason: "invalid_scorer_result"}
	}
	if record.BankSHA256 != BankSHA256 || record.AlgorithmCommit != AlgorithmCommit {
		record.Score = Score{Status: "inconclusive", Reason: "scorer_provenance_mismatch"}
	}
	if record.Status == "mismatch" {
		if !s.active(ctx, gen) || record.UsedOutputs != 3 || record.AttributedModel == "" || record.AttributedModel == a.ExpectedModel {
			record.Status = "inconclusive"
			record.Reason = "stale_or_invalid_evidence"
			finish()
			return
		}
		if c.Action != "pause" {
			record.Action = "observed_mismatch"
			finish()
			return
		}
		record.Action = "pause_pending"
		record.FinishedAt = time.Now().Unix()
		if !s.persistRecord(ctx, host, record) {
			s.setError("证据写入失败，未暂停账号")
			return
		}
		if !s.active(ctx, gen) {
			record.Action = "pause_skipped_config_changed"
			finish()
			return
		}
		pauseCtx, done := context.WithTimeout(ctx, 10*time.Second)
		r, err := host.PauseAccount(pauseCtx, &PauseAccountRequest{AccountId: a.ID, RunId: lastRun, ConfigHash: ConfigHash(c), Reason: fmt.Sprintf("ModelTrace closed-set mismatch: expected=%s attributed=%s; batch=%s", a.ExpectedModel, record.AttributedModel, id)})
		done()
		if err != nil || r == nil {
			record.Action = "pause_rejected"
		} else {
			record.Paused = r.Paused
			if r.Paused {
				record.Action = "paused"
			} else {
				record.Action = "already_paused_or_state_changed"
			}
		}
	}
	finish()
}
func (s *Server) persistRecord(ctx context.Context, host Host, record Record) bool {
	s.historyMu.Lock()
	defer s.historyMu.Unlock()
	s.mu.Lock()
	next := make([]Record, 0, 100)
	next = append(next, record)
	for _, r := range s.recent {
		if r.RunID != record.RunID && len(next) < 100 {
			next = append(next, r)
		}
	}
	for index := range next {
		if index >= maxEvidenceRecords {
			next[index].Evidence = nil
		}
	}
	s.mu.Unlock()
	raw, e := json.Marshal(next)
	// Rich rankings/calibration must not make the newest evidence impossible
	// to persist. Keep as many recent records as the shared bound permits.
	for e == nil && len(raw) > 240<<10 && len(next) > 1 {
		next = next[:len(next)-1]
		raw, e = json.Marshal(next)
	}
	if e != nil || len(raw) > 240<<10 {
		return false
	}
	if _, e = host.KVSet(ctx, &KVSetRequest{Namespace: historyNamespace, Key: "history", Value: raw}); e != nil {
		return false
	}
	s.mu.Lock()
	s.recent = next
	s.mu.Unlock()
	return true
}
