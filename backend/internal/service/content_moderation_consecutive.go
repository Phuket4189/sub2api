package service

import (
	"context"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"log/slog"
	"strings"
	"time"
)

// Optional extension keeps legacy repositories/configurations backwards compatible.
// Implementations commit the log, streak, user disable and outbox in one transaction.
type ConsecutiveModerationRepository interface {
	RecordConsecutiveDecision(context.Context, *ContentModerationLog, *ContentModerationConfig) (ConsecutiveModerationResult, error)
	ClaimModerationWarning(context.Context) (*ModerationWarning, error)
	FinishModerationWarning(context.Context, int64, string, bool) error
}

var ErrConsecutiveAccountDisabled = errors.New("account disabled by confirmed moderation")

type ConsecutiveModerationResult struct{ Duplicate, BanApplied, AccountDisabled bool }
type ModerationWarning struct {
	ID         int64
	LeaseToken string
	Log        ContentModerationLog
	Threshold  int
}

func (s *ContentModerationService) persistConsecutiveDecision(ctx context.Context, cfg *ContentModerationConfig, log *ContentModerationLog) error {
	repo, ok := s.repo.(ConsecutiveModerationRepository)
	if !ok {
		return fmt.Errorf("durable consecutive enforcement is unavailable")
	}
	if log.EnforcementID == "" {
		log.EnforcementID = uuid.NewString()
	}
	// Do not retain ordinary prompts merely to support streak resets.
	if !log.Flagged {
		log.InputExcerpt = ""
	}
	durableCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	result, err := repo.RecordConsecutiveDecision(durableCtx, log, cfg)
	if err != nil {
		return err
	}
	if result.BanApplied && s.authCacheInvalidator != nil && log.UserID != nil {
		s.authCacheInvalidator.InvalidateAuthCacheByUserID(durableCtx, *log.UserID)
	}
	if result.AccountDisabled && !log.Flagged {
		return ErrConsecutiveAccountDisabled
	}
	return nil
}

func (s *ContentModerationService) consecutiveEmailWorker() {
	if _, ok := s.repo.(ConsecutiveModerationRepository); !ok {
		return
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		for i := 0; i < 20; i++ {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			more := s.deliverConsecutiveWarning(ctx)
			cancel()
			if !more {
				break
			}
		}
	}
}

func (s *ContentModerationService) deliverConsecutiveWarning(ctx context.Context) bool {
	repo, ok := s.repo.(ConsecutiveModerationRepository)
	if !ok || s.emailService == nil {
		return false
	}
	notice, err := repo.ClaimModerationWarning(ctx)
	if err != nil {
		slog.Warn("moderation.warning_claim_failed", "error", err)
		return false
	}
	if notice == nil {
		return false
	}
	cfg := &ContentModerationConfig{BanCountMode: "consecutive", BanThreshold: notice.Threshold}
	// Exactly one message per confirmed event; the ninth includes the disabled state.
	// SMTP is at-least-once: a crash after provider acceptance can cause a duplicate.
	subject := fmt.Sprintf("[%s] 连续违规警告 %d/%d", sanitizeEmailHeader(s.siteName(ctx)), notice.Log.ViolationCount, notice.Threshold)
	body := buildContentModerationViolationEmailBody(s.siteName(ctx), &notice.Log, cfg)
	if notice.Log.AutoBanned {
		subject = fmt.Sprintf("[%s] 连续违规达到 %d 次，账号已封禁", sanitizeEmailHeader(s.siteName(ctx)), notice.Threshold)
		body = buildContentModerationAccountDisabledEmailBody(s.siteName(ctx), &notice.Log, cfg)
	}
	body = strings.Replace(body, "此邮件由", "计数规则：按平台用户账号合并全部 API 密钥，完整审核通过的正常请求清零；审核错误不记次。如有异议，请联系平台管理员。此邮件由", 1)
	err = s.emailService.SendEmail(ctx, notice.Log.UserEmail, subject, body)
	if finishErr := repo.FinishModerationWarning(ctx, notice.ID, notice.LeaseToken, err == nil); finishErr != nil {
		slog.Warn("moderation.warning_finish_failed", "id", notice.ID, "error", finishErr)
	}
	if err != nil {
		slog.Warn("moderation.warning_delivery_pending", "id", notice.ID)
	}
	return true
}

func consecutiveUnavailableDecision() *ContentModerationDecision {
	return &ContentModerationDecision{Blocked: true, StatusCode: 503, Message: "安全审核暂不可用，请稍后重试", Action: ContentModerationActionError}
}

func (s *ContentModerationService) FinalizeGatewayEnforcement(ctx context.Context, in ContentModerationCheckInput, log *ContentModerationLog, guardBlocked, guardUncertain, guardClean bool, category string) error {
	if log == nil && !guardBlocked && !guardClean {
		return nil
	}
	snapshot, err := s.loadRuntimeSnapshot(ctx)
	if err != nil {
		return err
	}
	cfg := snapshot.config
	if !snapshot.riskControlEnabled || cfg.BanCountMode != "consecutive" || !cfg.includesGroup(in.GroupID) || !cfg.includesModel(in.Model) {
		return nil
	}
	if _, allowed := snapshot.allowlistedUsers[in.UserID]; allowed {
		return nil
	}
	if guardBlocked && (log == nil || !log.Flagged) {
		log = s.buildLog(in, cfg, ContentModerationActionBlock, true, trimRunes(category, 64), 1, nil, "", nil, nil, "")
	}
	if log == nil && guardClean {
		log = s.buildLog(in, cfg, ContentModerationActionAllow, false, "prompt_guard:pass", 0, nil, "", nil, nil, "")
	}
	if log == nil || (!log.Flagged && guardUncertain) {
		return nil
	}
	return s.persistConsecutiveDecision(ctx, cfg, log)
}

// Confirmed moderation replaces keyword-only account penalties in the new mode.
func (s *ContentModerationService) UsesConsecutiveEnforcement(ctx context.Context) bool {
	if s == nil {
		return false
	}
	snapshot, err := s.loadRuntimeSnapshot(ctx)
	return err == nil && snapshot.riskControlEnabled && snapshot.config.BanCountMode == "consecutive"
}

// Never silently truncate text, strip client reminder blocks, or randomly sample
// images when a successful audit can reset a user's streak.
func (s *ContentModerationService) callConsecutiveModeration(ctx context.Context, cfg *ContentModerationConfig, input ContentModerationInput, track bool) (*moderationAPIResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	runes := []rune(input.Text)
	result := &moderationAPIResult{CategoryScores: map[string]float64{}}
	textPos, imagePos := 0, 0
	for textPos < len(runes) || imagePos < len(input.Images) {
		part := ContentModerationInput{}
		if textPos < len(runes) {
			end := min(textPos+maxModerationInputRunes, len(runes))
			part.Text = string(runes[textPos:end])
			textPos = end
			if end < len(runes) {
				textPos -= 256
			}
		}
		if imagePos < len(input.Images) {
			end := min(imagePos+maxContentModerationInputImages, len(input.Images))
			part.Images = input.Images[imagePos:end]
			imagePos = end
		}
		next, err := s.callModeration(ctx, cfg, part.ModerationInput(), track)
		if err != nil {
			return nil, err
		}
		// An engine that cannot inspect supplied media must not certify a clean input.
		if next.EngineMeta != nil && next.EngineMeta.SkippedImages > 0 {
			return nil, fmt.Errorf("audit engine did not inspect all supplied images")
		}
		result.EngineMeta = next.EngineMeta
		for category, score := range next.CategoryScores {
			if score > result.CategoryScores[category] {
				result.CategoryScores[category] = score
			}
		}
		if flagged, _, _ := evaluateModerationScores(result.CategoryScores, cfg.Thresholds); flagged {
			return result, nil
		}
	}
	return result, nil
}
