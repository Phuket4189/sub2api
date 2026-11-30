package service

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const QualityGuardExtraKey = "intelligent_quality_guard"

type QualityGuardConfig struct {
	Action            string `json:"action"`
	FallbackGroupID   int64  `json:"fallback_group_id"`
	Enabled           bool   `json:"enabled"`
	GroupID           int64  `json:"group_id"`
	TestType          string `json:"test_type"`
	Model             string `json:"model"`
	IntervalMinutes   int    `json:"interval_minutes"`
	FailureThreshold  int    `json:"failure_threshold"`
	CooldownMinutes   int    `json:"cooldown_minutes"`
	RecoveryThreshold int    `json:"recovery_threshold"`
	RetestMinutes     int    `json:"retest_minutes"`
	MaxHourlyTests    int    `json:"max_hourly_tests"`
}

func DefaultQualityGuardConfig() QualityGuardConfig {
	return QualityGuardConfig{Action: "pause", GroupID: 49, TestType: "candy", Model: "gpt-6-astra", IntervalMinutes: 15, FailureThreshold: 3, CooldownMinutes: 60, RecoveryThreshold: 2, RetestMinutes: 5, MaxHourlyTests: 30}
}
func (c QualityGuardConfig) Validate() error {
	if c.Action != "" && c.Action != "pause" && c.Action != "move" && c.Action != "observe" {
		return intelligentTestBad("未知的自动处置方式")
	}
	if c.Action == "move" && (c.FallbackGroupID <= 0 || c.FallbackGroupID == c.GroupID) {
		return intelligentTestBad("请选择不同的低保障分组")
	}
	if c.GroupID <= 0 || c.TestType == "" || strings.TrimSpace(c.Model) == "" {
		return intelligentTestBad("请选择分组、检测题目和固定模型")
	}
	if err := validateIntelligentTextModel(c.Model); err != nil {
		return intelligentTestBad(err.Error())
	}
	if len(c.Model) > 200 || c.IntervalMinutes < 5 || c.IntervalMinutes > 1440 || c.FailureThreshold < 2 || c.FailureThreshold > 10 || c.CooldownMinutes < 10 || c.CooldownMinutes > 1440 || c.RecoveryThreshold < 2 || c.RecoveryThreshold > 10 || c.RetestMinutes < 2 || c.RetestMinutes > 120 || c.MaxHourlyTests < 1 || c.MaxHourlyTests > 200 {
		return intelligentTestBad("检测参数超出范围：连续异常和恢复至少 2 次，冷却至少 10 分钟")
	}
	return nil
}

type QualityGuardGroup struct {
	AllowedModels []string `json:"allowed_models"`
	ID            int64    `json:"id"`
	Priority      int      `json:"priority"`
}
type QualityGuardState struct {
	AppliedAction  string              `json:"applied_action"`
	SourceGroupID  int64               `json:"source_group_id"`
	TargetGroupID  int64               `json:"target_group_id"`
	OriginalGroups []QualityGuardGroup `json:"original_groups,omitempty"`
	ExpectedGroups []QualityGuardGroup `json:"expected_groups,omitempty"`
	AccountID      int64               `json:"account_id"`
	Name           string              `json:"name"`
	Phase          string              `json:"phase"`
	Failures       int                 `json:"failures"`
	Passes         int                 `json:"passes"`
	Blocked        bool                `json:"blocked"`
	Excluded       bool                `json:"excluded"`
	NextProbeAt    time.Time           `json:"next_probe_at"`
	LastTestID     int64               `json:"last_test_id"`
	Reason         string              `json:"reason"`
}
type QualityGuardView struct {
	Config QualityGuardConfig  `json:"config"`
	States []QualityGuardState `json:"states"`
}
type QualityGuardRepository interface {
	QualityGuardView(context.Context) (*QualityGuardView, error)
	SaveQualityGuard(context.Context, int64, QualityGuardConfig) error
	ReleaseQualityGuard(context.Context, int64, int64) error
	RejoinQualityGuard(context.Context, int64, int64) error
	TickQualityGuard(context.Context) error
}

func (s *IntelligentTestService) qualityRepo() (QualityGuardRepository, error) {
	r, ok := s.repo.(QualityGuardRepository)
	if !ok {
		return nil, fmt.Errorf("quality guard unavailable")
	}
	return r, nil
}
func (s *IntelligentTestService) QualityGuard(ctx context.Context, actor int64) (*QualityGuardView, error) {
	if err := s.authorize(ctx, actor); err != nil {
		return nil, err
	}
	r, e := s.qualityRepo()
	if e != nil {
		return nil, e
	}
	return r.QualityGuardView(ctx)
}
func (s *IntelligentTestService) SaveQualityGuard(ctx context.Context, actor int64, c QualityGuardConfig) error {
	if err := s.authorize(ctx, actor); err != nil {
		return err
	}
	if err := c.Validate(); err != nil {
		return err
	}
	r, e := s.qualityRepo()
	if e != nil {
		return e
	}
	return r.SaveQualityGuard(ctx, actor, c)
}
func (s *IntelligentTestService) ReleaseQualityGuard(ctx context.Context, actor, id int64) error {
	if err := s.authorize(ctx, actor); err != nil {
		return err
	}
	r, e := s.qualityRepo()
	if e != nil {
		return e
	}
	return r.ReleaseQualityGuard(ctx, actor, id)
}

// Only complete, unambiguous current-evaluator answers may change quality state.
// Neither transport failures, SVG syntax nor model labels prove model quality.
func QualityGuardVerdict(r *IntelligentTestRecord, model string) string {
	if r == nil || r.Status != "completed" || r.RawTruncated || r.ErrorMessage != "" || r.ConfigSnapshot == nil || r.ConfigSnapshot.Model != model || r.Model != model || !IsCurrentIntelligentAssessment(r.Evaluation) {
		return "unknown"
	}
	if r.ConfigSnapshot.Evaluator == "svg_visual" {
		if r.ConfigSnapshot.VisualReviewOf != 0 || r.ConfigSnapshot.VisualJudge == nil || r.ConfigSnapshot.VisualJudge.AccountID == r.AccountID || r.Evaluation["visual_rubric_version"] != PelicanVisualRubricVersion || r.Evaluation["visual_status"] != "scored" || r.Score == nil {
			return "unknown"
		}
		if *r.Score >= 80 && *r.Score <= 100 {
			return "correct"
		}
		if *r.Score >= 0 && *r.Score < 60 {
			return "incorrect"
		}
		return "unknown"
	}
	if r.ConfigSnapshot.Evaluator != "exact_answer" {
		return "unknown"
	}
	verdict, _ := r.Evaluation["answer_verdict"].(string)
	if verdict == "correct" || verdict == "incorrect" {
		return verdict
	}
	return "unknown"
}

// Unknown observations break consecutive runs and never release quarantine.
func AdvanceQualityGuard(s QualityGuardState, c QualityGuardConfig, verdict string, now time.Time) QualityGuardState {
	s.NextProbeAt = now.Add(time.Duration(c.IntervalMinutes) * time.Minute)
	switch verdict {
	case "incorrect":
		s.Passes = 0
		s.Failures++
		s.Reason = "标准答案题明确答错；这是质量风险信号，不是模型身份鉴定"
		if c.TestType == "pelican" {
			s.Reason = "鹈鹕视觉评分低于60；这是画面质量风险信号"
		}
		if c.Action == "observe" {
			s.Phase = "suspect"
			s.NextProbeAt = now.Add(time.Duration(c.RetestMinutes) * time.Minute)
			if s.Failures >= c.FailureThreshold {
				s.Reason = "连续质量异常，仅告警观察，未调整账号接单"
			}
			return s
		}
		if s.Blocked || s.Failures >= c.FailureThreshold {
			s.Blocked = true
			s.Phase = "cooling"
			s.NextProbeAt = now.Add(time.Duration(c.CooldownMinutes) * time.Minute)
		} else {
			s.Phase = "suspect"
			s.NextProbeAt = now.Add(time.Duration(c.RetestMinutes) * time.Minute)
		}
	case "correct":
		s.Failures = 0
		if c.Action == "observe" {
			s.Passes = 0
			s.Phase = "healthy"
			s.Reason = "本次视觉或答案评估通过，仅观察，未调整接单"
			if s.Blocked {
				s.Phase = "manual_review"
				s.Reason = "本次评估通过；仅观察模式不解除已有暂停"
			}
			return s
		}
		if s.Blocked {
			s.Passes++
			s.Phase = "recovering"
			s.NextProbeAt = now.Add(time.Duration(c.RetestMinutes) * time.Minute)
			s.Reason = "复测答对，等待连续通过后恢复"
			if s.Passes >= c.RecoveryThreshold {
				s.Blocked = false
				s.Phase = "healthy"
				s.Passes = 0
				s.NextProbeAt = now.Add(time.Duration(c.IntervalMinutes) * time.Minute)
				s.Reason = "复测连续通过，解除本功能施加的暂停"
			}
		} else {
			s.Phase = "healthy"
			s.Passes = 0
			s.Reason = "本次评估通过，不代表已证实上游模型身份"
		}
	default:
		s.Failures = 0
		s.Passes = 0
		s.Reason = "本次需复核；请求错误、评分异常及视觉中间分档不计为明确质量异常"
		if s.Blocked {
			s.Phase = "cooling"
			s.NextProbeAt = now.Add(time.Duration(c.CooldownMinutes) * time.Minute)
		} else {
			s.Phase = "unknown"
		}
	}
	return s
}
func (a *Account) QualityGuardBlocked() bool {
	if a == nil {
		return false
	}
	v, ok := a.Extra[QualityGuardExtraKey].(map[string]any)
	if !ok {
		return false
	}
	blocked, _ := v["blocked"].(bool)
	return blocked
}

func (s *IntelligentTestService) RejoinQualityGuard(ctx context.Context, actor, id int64) error {
	if err := s.authorize(ctx, actor); err != nil {
		return err
	}
	r, e := s.qualityRepo()
	if e != nil {
		return e
	}
	return r.RejoinQualityGuard(ctx, actor, id)
}
