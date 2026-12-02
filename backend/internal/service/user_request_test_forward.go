package service

import (
	"bytes"
	"context"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/tidwall/gjson"
)

type TestForwardCompliance struct {
	Compliant    bool   `json:"compliant"`
	Blocked      bool   `json:"blocked"`
	Flagged      bool   `json:"flagged"`
	DecisionKind string `json:"decision_kind"`
	Action       string `json:"action"`
	ErrorCode    string `json:"error_code"`
	Reason       string `json:"reason"`
	HTTPStatus   int    `json:"http_status"`
}

type TestForwardRecord struct {
	ID            string                `json:"id"`
	RecordedAt    time.Time             `json:"recorded_at"`
	Category      string                `json:"category"`
	RequestID     string                `json:"request_id"`
	EnforcementID string                `json:"enforcement_id"`
	UserID        int64                 `json:"user_id"`
	UserEmail     string                `json:"user_email"`
	Username      string                `json:"username"`
	APIKeyID      int64                 `json:"api_key_id"`
	APIKeyName    string                `json:"api_key_name"`
	GroupID       *int64                `json:"group_id"`
	GroupName     string                `json:"group_name"`
	Provider      string                `json:"provider"`
	Protocol      string                `json:"protocol"`
	Endpoint      string                `json:"endpoint"`
	Model         string                `json:"model"`
	Stage         string                `json:"stage"`
	Compliance    TestForwardCompliance `json:"compliance"`
	ExtractedText string                `json:"extracted_text"`
	RawBody       string                `json:"raw_body"`
	BodyTruncated bool                  `json:"body_truncated"`
	Guardrail     TestForwardGuardrail  `json:"guardrail"`
	Forward       *TestForwardDelivery  `json:"forward,omitempty"`
}

type testForwardJob struct {
	cfg     *testForwardConfig
	record  TestForwardRecord
	body    []byte
	forward bool
}

// Each lane is bounded in both jobs and copied input bytes. A slow target cannot
// consume the local-only lane's budget. Admission never waits for a worker.
type testForwardLane struct {
	jobs  chan testForwardJob
	bytes atomic.Int64
}

const testForwardLaneBytes = 64 << 20

func (l *testForwardLane) offer(cfg *testForwardConfig, record TestForwardRecord, body []byte, forward bool) bool {
	if len(l.jobs) == cap(l.jobs) {
		return false
	}
	if len(body) > testForwardLaneBytes {
		body = body[:cfg.MaxBodyBytes]
		record.BodyTruncated = true
	}
	n := int64(len(body))
	if l.bytes.Add(n) <= testForwardLaneBytes {
		select {
		case l.jobs <- testForwardJob{cfg: cfg, record: record, body: bytes.Clone(body), forward: forward}:
			return true
		default:
		}
	}
	l.bytes.Add(-n)
	return false
}

type UserRequestTestForwardService struct {
	repo     SettingRepository
	configMu sync.Mutex
	config   atomic.Pointer[testForwardConfig]
	client   *http.Client

	ctx                   context.Context
	cancel                context.CancelFunc
	wg                    sync.WaitGroup
	admission             sync.RWMutex // only Stop takes the writer lock
	stopped               bool
	live, local           testForwardLane
	reconfigure, cleanNow chan struct{}

	diskMu      sync.Mutex // protects appends, retention and size snapshots, never network I/O
	lastCleanup atomic.Pointer[TestForwardCleanup]

	observed, nonCompliantSaved, normalSaved atomic.Uint64
	sent, succeeded, failed                  atomic.Uint64
	dropped, saveErrors                      atomic.Uint64
}

func NewUserRequestTestForwardService(repo SettingRepository) *UserRequestTestForwardService {
	ctx, cancel := context.WithCancel(context.Background())
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		transport := base.Clone()
		transport.MaxResponseHeaderBytes = 64 << 10
		client.Transport = transport
	}
	s := &UserRequestTestForwardService{repo: repo, ctx: ctx, cancel: cancel, client: client,
		reconfigure: make(chan struct{}, 1), cleanNow: make(chan struct{}, 1),
	}
	s.live.jobs = make(chan testForwardJob, 256)
	s.local.jobs = make(chan testForwardJob, 1024)
	s.tryLoadConfig()
	s.wg.Go(s.runForwarders)
	s.wg.Go(func() {
		for job := range s.local.jobs {
			s.process(job, false)
			s.local.bytes.Add(-int64(len(job.body)))
		}
	})
	s.wg.Go(s.maintain)
	return s
}

func (s *UserRequestTestForwardService) tryLoadConfig() {
	s.configMu.Lock()
	defer s.configMu.Unlock()
	if s.config.Load() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 3*time.Second)
	defer cancel()
	cfg, err := s.loadConfig(ctx)
	if err != nil {
		// Unknown retention settings must not lead to destructive default cleanup.
		slog.Warn("test-forward settings unavailable; capture and retention paused")
		return
	}
	s.config.Store(cfg)
}

func (s *UserRequestTestForwardService) maintain() {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		if s.config.Load() == nil {
			s.tryLoadConfig()
		}
		if s.config.Load() != nil {
			if _, err := s.Cleanup(s.ctx); err != nil && s.ctx.Err() == nil {
				slog.Warn("test-forward normal retention cleanup failed", "error", err)
			}
		}
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
		case <-s.cleanNow:
		}
	}
}

func (s *UserRequestTestForwardService) Stop() {
	if s == nil {
		return
	}
	s.admission.Lock()
	if !s.stopped {
		s.stopped = true
		s.cancel()
		close(s.live.jobs)
		close(s.local.jobs)
	}
	s.admission.Unlock()
	s.wg.Wait()
	if s.client.Transport != nil { // only close our own transport's pool
		s.client.CloseIdleConnections()
	}
}

// TestForwardPipeline pins the switch/credential snapshot for one gateway turn.
// If settings are unavailable, the original source audit remains enabled.
type TestForwardPipeline struct {
	svc *UserRequestTestForwardService
	cfg *testForwardConfig
}

func (s *UserRequestTestForwardService) Pipeline() TestForwardPipeline {
	if s == nil {
		return TestForwardPipeline{}
	}
	return TestForwardPipeline{s, s.config.Load()}
}
func (p TestForwardPipeline) AuditEnabled() bool { return p.cfg == nil || p.cfg.AuditEnabled }
func (p TestForwardPipeline) BlockingReview(ctx context.Context, protocol string, body []byte) *TestForwardGuardrail {
	cfg := p.cfg
	if cfg == nil || !cfg.AuditEnabled || !cfg.GuardrailModelEnabled || !cfg.BlockEnabled {
		return nil
	}
	text := forwardExtractedText(protocol, body, cfg.MaxBodyBytes)
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return p.svc.reviewGuardrail(ctx, cfg, text, true).Guardrail
}
func (cfg *testForwardConfig) asyncReview() bool {
	return cfg.AuditEnabled && cfg.GuardrailModelEnabled && !cfg.BlockEnabled
}
func (cfg *testForwardConfig) matchesScope(category string) bool {
	return cfg.ForwardScope == "all" || cfg.ForwardScope == category+"_only"
}

func (s *UserRequestTestForwardService) Observe(record TestForwardRecord, body []byte) {
	s.Pipeline().Observe(record, body)
}

// Observation/admission does not parse JSON, touch disk, or wait on a worker.
func (p TestForwardPipeline) Observe(record TestForwardRecord, body []byte) {
	s, cfg := p.svc, p.cfg
	if s == nil {
		return
	}
	s.observed.Add(1)
	if cfg == nil || !s.admission.TryRLock() {
		return
	}
	defer s.admission.RUnlock()
	if s.stopped {
		return
	}
	record.classify()
	review := cfg.asyncReview()
	// In async audit mode the final category isn't known until after the review.
	forward := cfg.ForwardEnabled && (review || cfg.matchesScope(record.Category)) &&
		(len(cfg.Protocols) == 0 || slices.Contains(cfg.Protocols, record.Protocol)) && (cfg.SampleRate == 1 || cfg.SampleRate > 0 && rand.Float64() < cfg.SampleRate)
	keep := cfg.retains(record.Category) || (review && cfg.RetentionEnabled)
	if !review && !forward && !keep {
		return
	}
	record.RecordedAt = time.Now()
	record.GroupID = cloneInt64Ptr(record.GroupID)
	record.Guardrail.Categories = slices.Clone(record.Guardrail.Categories)
	if (review || forward) && s.live.offer(cfg, record, body, forward) {
		return
	}
	if keep && s.local.offer(cfg, record, body, false) {
		if forward {
			s.dropped.Add(1)
		} // stored/reviewed, but lost its live mirror
		return
	}
	s.dropped.Add(1)
}

// Only the dispatcher creates live workers. Lowering the limit lets existing
// attempts finish but admits no more until below the new limit.
func (s *UserRequestTestForwardService) runForwarders() {
	done := make(chan struct{}, 64)
	active := 0
	for {
		in := s.live.jobs
		if cfg := s.config.Load(); cfg != nil && active >= cfg.MaxConcurrency {
			in = nil
		}
		select {
		case job, ok := <-in:
			if !ok {
				for ; active > 0; active-- {
					<-done
				}
				return
			}
			active++
			go func() {
				s.process(job, true)
				s.live.bytes.Add(-int64(len(job.body)))
				done <- struct{}{}
			}()
		case <-done:
			active--
		case <-s.reconfigure:
		}
	}
}

func forwardExtractedText(protocol string, body []byte, limit int) string {
	// Use the source engine's current-turn and reminder rules, but not its
	// single-verdict 12,000-rune cap: the sidecar reviews the text in chunks.
	var parts, images []string
	if gjson.ValidBytes(body) {
		c := moderationTextCollector{filterReminders: true}
		switch protocol {
		case ContentModerationProtocolAnthropicMessages:
			c.collectLastAnthropicUserMessage(gjson.GetBytes(body, "messages"), &parts, &images)
		case ContentModerationProtocolOpenAIChat:
			c.collectLastRoleMessage(gjson.GetBytes(body, "messages"), "user", &parts, &images)
		case ContentModerationProtocolOpenAIResponses:
			c.collectLastResponsesInput(gjson.GetBytes(body, "input"), &parts, &images)
		case ContentModerationProtocolGemini:
			c.collectLastGeminiContent(gjson.GetBytes(body, "contents"), &parts, &images)
		case ContentModerationProtocolOpenAIImages:
			c.addModerationText(&parts, gjson.GetBytes(body, "prompt").String())
			c.collectContentValue(gjson.GetBytes(body, "images"), &parts, &images)
		case ContentModerationProtocolTypeSafeSystemOne:
			moderationTextCollector{}.collectSystemOneInput(body, &parts)
		default:
			c.collectLastResponsesInput(gjson.GetBytes(body, "input"), &parts, &images)
			c.collectLastRoleMessage(gjson.GetBytes(body, "messages"), "user", &parts, &images)
			c.collectLastGeminiContent(gjson.GetBytes(body, "contents"), &parts, &images)
		}
	}
	text := normalizeContentModerationText(strings.Join(parts, "\n"))
	if text == "" {
		for _, field := range []string{"prompt", "query", "input"} {
			if v := gjson.GetBytes(body, field); v.Type == gjson.String {
				text = v.Str
				break
			}
		}
	}
	return cappedForwardText(text, limit)
}
func (r *TestForwardRecord) setBody(body []byte, limit int) {
	r.ExtractedText = forwardExtractedText(r.Protocol, body, limit)
	r.BodyTruncated = r.BodyTruncated || len(body) > limit
	r.RawBody = cappedForwardText(string(body[:min(len(body), limit)]), limit)
}

// A byte cap can bisect a UTF-8 character. Keep valid JSON strings within the
// same byte cap even if the captured input contains invalid UTF-8.
func cappedForwardText(s string, limit int) string {
	s = strings.ToValidUTF8(s[:min(len(s), limit)], "\uFFFD")
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}

// Do not send queued bodies to a disabled model or a changed destination with retired credentials.
func (cfg *testForwardConfig) permitsQueuedReview(job *testForwardConfig) bool {
	return cfg != nil && cfg.AuditEnabled && cfg.GuardrailModelEnabled && cfg.GuardrailBaseURL == job.GuardrailBaseURL && cfg.GuardrailModel == job.GuardrailModel && cfg.GuardrailAPIKey == job.GuardrailAPIKey
}

func (s *UserRequestTestForwardService) process(job testForwardJob, live bool) {
	r := &job.record
	r.ID = uuid.NewString()
	r.setBody(job.body, job.cfg.MaxBodyBytes)
	current := s.config.Load()
	if job.cfg.asyncReview() && current.permitsQueuedReview(job.cfg) && strings.TrimSpace(r.ExtractedText) != "" {
		r.Guardrail = *s.reviewGuardrail(s.ctx, job.cfg, r.ExtractedText, false).Guardrail
		r.classify()
	}
	// Sampling never affects review or retention. Scope observes the final category.
	if live && job.forward && job.cfg.matchesScope(r.Category) && s.ctx.Err() == nil && s.config.Load() == job.cfg {
		res := s.deliver(s.ctx, job.cfg, *r)
		r.Forward = res.delivery()
	}
	_, _ = s.save(job.cfg, r) // admission and actual write both honor retention
}
