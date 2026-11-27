package service

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
)

const (
	channelCandyMaxProbes               = 64
	ChannelMonitorV2CandyHistoryDefault = 100
	ChannelMonitorV2CandyHistoryMin     = 15
	ChannelMonitorV2CandyHistoryMax     = 100
	ChannelMonitorV2CandyRetention      = 24 * time.Hour
)

type ChannelMonitorV2CandyProbe struct {
	GroupID         int64  `json:"group_id"`
	Enabled         bool   `json:"enabled"`
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoning_effort"`
	IntervalMinutes int    `json:"interval_minutes"`
}

func (p ChannelMonitorV2CandyProbe) key() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("candy-v1:%s:%s:%d", p.Model, p.ReasoningEffort, p.IntervalMinutes))))
}

type ChannelMonitorV2CandyResult struct {
	ID            int64     `json:"-"`
	GroupID       int64     `json:"-"`
	ConfigKey     string    `json:"-"`
	CheckedAt     time.Time `json:"checked_at"`
	Verdict       string    `json:"verdict"`
	LatencyMs     int64     `json:"latency_ms"`
	AnswerPreview string    `json:"answer_preview,omitempty"`
	Reason        string    `json:"reason,omitempty"`
}

type ChannelMonitorV2CandyHistory struct {
	Model           string                        `json:"model"`
	ReasoningEffort string                        `json:"reasoning_effort"`
	IntervalMinutes int                           `json:"interval_minutes"`
	HistoryLimit    int                           `json:"history_limit"`
	Results         []ChannelMonitorV2CandyResult `json:"results"`
}

// ChannelMonitorV2CandyScope selects one active probe's retained samples.
type ChannelMonitorV2CandyScope struct {
	GroupID   int64
	ConfigKey string
}

type ChannelMonitorV2CandyRepository interface {
	ClaimCandyProbe(context.Context, ChannelMonitorV2CandyProbe, string, time.Time, int) (int64, error)
	FinishCandyProbe(context.Context, ChannelMonitorV2CandyResult) error
	CandyHistory(context.Context, []ChannelMonitorV2CandyScope, time.Time, int) ([]ChannelMonitorV2CandyResult, error)
	PruneCandyHistory(context.Context, time.Time) error
}

type ChannelMonitorV2CandyService struct {
	config   ChannelMonitorV2Repository
	repo     ChannelMonitorV2CandyRepository
	groups   GroupRepository
	gateway  *GatewayService
	openAI   *OpenAIGatewayService
	tests    *AccountTestService
	settings channelMonitorRuntimeReader
	tick     sync.Mutex
	now      func() time.Time
}

func ProvideChannelMonitorV2CandyService(repo ChannelMonitorV2Repository, groups GroupRepository, settings *SettingService, gateway *GatewayService, openAI *OpenAIGatewayService, tests *AccountTestService) *ChannelMonitorV2CandyService {
	store, ok := repo.(ChannelMonitorV2CandyRepository)
	if !ok || groups == nil {
		return nil
	}
	return &ChannelMonitorV2CandyService{config: repo, repo: store, groups: groups, settings: settings, now: time.Now, gateway: gateway, openAI: openAI, tests: tests}
}

func candyProbeIdentity(p ChannelMonitorV2CandyProbe) string {
	return fmt.Sprintf("%d\x00%s\x00%s", p.GroupID, p.Model, p.ReasoningEffort)
}

func (s *ChannelMonitorV2CandyService) runLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.RunDue(ctx, now)
		}
	}
}

func normalizeChannelMonitorV2CandyHistoryLimit(limit int) (int, error) {
	if limit == 0 {
		return ChannelMonitorV2CandyHistoryDefault, nil
	}
	if limit < ChannelMonitorV2CandyHistoryMin || limit > ChannelMonitorV2CandyHistoryMax {
		return 0, fmt.Errorf("%w: candy history limit must be %d-%d", ErrChannelMonitorV2InvalidConfig, ChannelMonitorV2CandyHistoryMin, ChannelMonitorV2CandyHistoryMax)
	}
	return limit, nil
}

// EffectiveChannelMonitorV2CandyHistoryLimit maps a missing or out-of-range
// value to the default so reads and queries stay inside the stored range.
func EffectiveChannelMonitorV2CandyHistoryLimit(limit int) int {
	normalized, err := normalizeChannelMonitorV2CandyHistoryLimit(limit)
	if err != nil {
		return ChannelMonitorV2CandyHistoryDefault
	}
	return normalized
}

func normalizeChannelMonitorV2CandyProbes(probes []ChannelMonitorV2CandyProbe) error {
	if len(probes) > channelCandyMaxProbes {
		return fmt.Errorf("%w: at most %d candy probes", ErrChannelMonitorV2InvalidConfig, channelCandyMaxProbes)
	}
	seen := map[string]bool{}
	for i := range probes {
		p := &probes[i]
		if p.GroupID <= 0 {
			return fmt.Errorf("%w: invalid candy group", ErrChannelMonitorV2InvalidConfig)
		}
		p.Model = strings.TrimSpace(p.Model)
		if p.Model == "" || len(p.Model) > 100 {
			return fmt.Errorf("%w: candy model is required (maximum 100 bytes)", ErrChannelMonitorV2InvalidConfig)
		}
		if p.ReasoningEffort == "" {
			p.ReasoningEffort = "medium"
		}
		if !slices.Contains([]string{"none", "minimal", "low", "medium", "high", "xhigh"}, p.ReasoningEffort) {
			return fmt.Errorf("%w: invalid candy reasoning effort", ErrChannelMonitorV2InvalidConfig)
		}
		if seen[candyProbeIdentity(*p)] {
			return fmt.Errorf("%w: duplicate candy model %q for group %d", ErrChannelMonitorV2InvalidConfig, p.Model, p.GroupID)
		}
		seen[candyProbeIdentity(*p)] = true
		if p.IntervalMinutes == 0 {
			p.IntervalMinutes = 1
		}
		if p.IntervalMinutes < 1 || p.IntervalMinutes > 1440 {
			return fmt.Errorf("%w: candy interval must be 1-1440 minutes", ErrChannelMonitorV2InvalidConfig)
		}
	}
	return nil
}

func (s *ChannelMonitorV2CandyService) validateGroups(ctx context.Context, probes []ChannelMonitorV2CandyProbe) error {
	for _, p := range probes {
		group, err := s.groups.GetByID(ctx, p.GroupID)
		if err != nil || group == nil {
			return fmt.Errorf("%w: candy group %d is unavailable", ErrChannelMonitorV2InvalidConfig, p.GroupID)
		}
	}
	return nil
}

// RunDue runs explicitly enabled group checks on the cadence saved by the admin.
func (s *ChannelMonitorV2CandyService) RunDue(ctx context.Context, now time.Time) {
	if s == nil || !s.tick.TryLock() {
		return
	}
	defer s.tick.Unlock()
	if err := s.repo.PruneCandyHistory(ctx, now); err != nil {
		logger.LegacyPrintf("service.channel_monitor_v2", "candy retention failed: %v", err)
	}
	if s.settings == nil || !s.settings.GetChannelMonitorRuntime(ctx).PassiveAggregationAllowed() {
		return
	}
	cfg, err := s.config.GetConfig(ctx)
	if err != nil || cfg == nil || !cfg.Enabled {
		return
	}
	jobs := make(chan ChannelMonitorV2CandyProbe)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for probe := range jobs {
				s.runOne(ctx, probe, cfg, now)
			}
		}()
	}
	for _, probe := range cfg.CandyProbes {
		if !probe.Enabled || (len(cfg.GroupIDs) > 0 && !slices.Contains(cfg.GroupIDs, probe.GroupID)) {
			continue
		}
		select {
		case jobs <- probe:
		case <-ctx.Done():
			close(jobs)
			wg.Wait()
			return
		}
	}
	close(jobs)
	wg.Wait()
}

func (s *ChannelMonitorV2CandyService) runOne(ctx context.Context, probe ChannelMonitorV2CandyProbe, cfg *ChannelMonitorV2Config, tick time.Time) {
	if ctx.Err() != nil || !s.settings.GetChannelMonitorRuntime(ctx).PassiveAggregationAllowed() {
		return
	}
	group, err := s.groups.GetByID(ctx, probe.GroupID)
	if err != nil || group == nil || group.Status != StatusActive {
		return
	}
	platformEnabled := false
	for _, p := range cfg.Platforms {
		if p.Enabled && (p.Platform == group.Platform || group.Platform == PlatformComposite) {
			platformEnabled = true
			break
		}
	}
	if !platformEnabled {
		return
	}
	slot := tick.UTC().Truncate(time.Duration(probe.IntervalMinutes) * time.Minute)
	id, err := s.repo.ClaimCandyProbe(ctx, probe, probe.key(), slot, cfg.Version)
	if err != nil {
		logger.LegacyPrintf("service.channel_monitor_v2", "candy claim group=%d model=%s failed: %v", probe.GroupID, probe.Model, err)
		return
	}
	if id == 0 {
		return
	}
	result := ChannelMonitorV2CandyResult{ID: id, GroupID: probe.GroupID, ConfigKey: probe.key(), CheckedAt: s.now(), Verdict: "error", Reason: "interrupted"}
	defer func() {
		if recover() != nil {
			result.Verdict = "error"
			result.Reason = "probe_failed"
		}
		saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.repo.FinishCandyProbe(saveCtx, result); err != nil {
			logger.LegacyPrintf("service.channel_monitor_v2", "candy save group=%d failed: %v", probe.GroupID, err)
		}
	}()
	runCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	answer, sampleErr := s.runGroupSample(runCtx, probe, group)
	result.LatencyMs = s.now().Sub(result.CheckedAt).Milliseconds()
	if runCtx.Err() != nil {
		result.Reason = "timeout"
		return
	}
	if sampleErr != nil {
		result.Reason = "probe_failed"
		return
	}
	answer = strings.TrimSpace(answer)
	preview := []rune(answer)
	result.AnswerPreview = string(preview[:min(len(preview), 512)])
	if answer == "" {
		result.Reason = "empty_answer"
		return
	}
	result.Reason = ""
	result.Verdict = "incorrect"
	if CandyAnswerCorrect(answer) {
		result.Verdict = "correct"
	}
}

const channelCandyReasoningEffort = "channel_monitor_candy_reasoning_effort"

func (s *ChannelMonitorV2CandyService) runGroupSample(ctx context.Context, probe ChannelMonitorV2CandyProbe, group *Group) (string, error) {
	var selected *AccountSelectionResult
	var err error
	if group.Platform == PlatformOpenAI {
		selected, err = s.openAI.SelectAccountWithLoadAwareness(ctx, &group.ID, "", probe.Model, nil)
	} else {
		selected, err = s.gateway.SelectAccountWithLoadAwareness(ctx, &group.ID, "", probe.Model, nil, "", 0)
	}
	if err != nil || selected == nil || selected.Account == nil {
		return "", fmt.Errorf("no schedulable account for group candy check")
	}
	if selected.ReleaseFunc != nil {
		defer selected.ReleaseFunc()
	}
	if !selected.Acquired {
		return "", fmt.Errorf("group candy check could not acquire an account slot")
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = (&http.Request{}).WithContext(ctx)
	c.Set(accountTestBackgroundKey, true)
	c.Set(channelCandyReasoningEffort, probe.ReasoningEffort)
	err = s.tests.TestIntelligence(c, selected.Account.ID, probe.Model, "candy")
	answer, streamError := parseTestSSEOutput(w.Body.String())
	if streamError != "" && err == nil {
		err = fmt.Errorf("group candy check did not complete")
	}
	return answer, err
}

func (s *ChannelMonitorV2CandyService) attachHistory(ctx context.Context, matrix *ChannelMonitorV2Matrix, cfg *ChannelMonitorV2Config, admin bool) error {
	enabled := make([]ChannelMonitorV2CandyProbe, 0, len(cfg.CandyProbes))
	for _, p := range cfg.CandyProbes {
		if p.Enabled {
			enabled = append(enabled, p)
		}
	}
	present := map[int64]bool{}
	for _, row := range matrix.Items {
		if row.GroupID != nil {
			present[*row.GroupID] = true
		}
	}
	scopes := make([]ChannelMonitorV2CandyScope, 0, len(enabled))
	byGroup := map[int64][]ChannelMonitorV2CandyProbe{}
	for _, p := range enabled {
		if !present[p.GroupID] {
			continue
		}
		scopes = append(scopes, ChannelMonitorV2CandyScope{GroupID: p.GroupID, ConfigKey: p.key()})
		byGroup[p.GroupID] = append(byGroup[p.GroupID], p)
	}
	if len(scopes) == 0 {
		return nil
	}
	limit := EffectiveChannelMonitorV2CandyHistoryLimit(cfg.CandyHistoryLimit)
	// Only groups already admitted by the matrix's server-side scope are read.
	history, err := s.repo.CandyHistory(ctx, scopes, s.now().Add(-ChannelMonitorV2CandyRetention), limit)
	if err != nil {
		return err
	}
	allowed := map[string]bool{}
	for _, scope := range scopes {
		allowed[fmt.Sprintf("%d\x00%s", scope.GroupID, scope.ConfigKey)] = true
	}
	byProbe := map[string][]ChannelMonitorV2CandyResult{}
	for _, r := range history {
		key := fmt.Sprintf("%d\x00%s", r.GroupID, r.ConfigKey)
		if !allowed[key] {
			continue
		}
		if !admin {
			r.AnswerPreview = ""
			r.Reason = ""
		}
		byProbe[key] = append(byProbe[key], r)
	}
	for i := range matrix.Items {
		row := &matrix.Items[i]
		if row.GroupID == nil {
			continue
		}
		probes := byGroup[*row.GroupID]
		if len(probes) == 0 {
			continue
		}
		checks := make([]ChannelMonitorV2CandyHistory, 0, len(probes))
		for _, p := range probes {
			results := byProbe[fmt.Sprintf("%d\x00%s", p.GroupID, p.key())]
			if results == nil {
				results = []ChannelMonitorV2CandyResult{}
			}
			checks = append(checks, ChannelMonitorV2CandyHistory{
				Model: p.Model, ReasoningEffort: p.ReasoningEffort, IntervalMinutes: p.IntervalMinutes,
				HistoryLimit: limit, Results: results,
			})
		}
		row.CandyChecks = checks
		first := checks[0]
		row.Candy = &first
	}
	return nil
}
