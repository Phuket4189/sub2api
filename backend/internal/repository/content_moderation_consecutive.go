package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	"strings"
)

func (r *contentModerationRepository) RecordConsecutiveDecision(ctx context.Context, log *service.ContentModerationLog, cfg *service.ContentModerationConfig) (result service.ConsecutiveModerationResult, err error) {
	if log == nil || log.UserID == nil || *log.UserID <= 0 || log.EnforcementID == "" || len(log.EnforcementID) > 100 {
		return result, fmt.Errorf("invalid enforcement identity")
	}
	if cfg == nil || cfg.BanCountMode != "consecutive" || cfg.BanThreshold < 1 {
		return result, fmt.Errorf("invalid consecutive policy")
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	// The same user lock serializes requests across instances and API keys.
	var role, status, email string
	if err = tx.QueryRowContext(ctx, `SELECT role,status,email FROM users WHERE id=$1 AND deleted_at IS NULL FOR UPDATE`, *log.UserID).Scan(&role, &status, &email); err != nil {
		return result, err
	}
	result.AccountDisabled = status == service.StatusDisabled
	var existing int64
	err = tx.QueryRowContext(ctx, `SELECT log_id FROM moderation_enforcement_events WHERE user_id=$1 AND event_id=$2`, *log.UserID, log.EnforcementID).Scan(&existing)
	if err == nil {
		result.Duplicate = true
		return result, tx.Commit()
	}
	if err != sql.ErrNoRows {
		return result, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO moderation_user_streaks(user_id) VALUES($1) ON CONFLICT DO NOTHING`, *log.UserID); err != nil {
		return result, err
	}
	var count int
	var previouslyBanned bool
	if err = tx.QueryRowContext(ctx, `SELECT consecutive_hits,auto_banned FROM moderation_user_streaks WHERE user_id=$1`, *log.UserID).Scan(&count, &previouslyBanned); err != nil {
		return result, err
	}
	// An administrator explicitly reactivating the user starts a new probation streak.
	if previouslyBanned && status == service.StatusActive {
		count = 0
		previouslyBanned = false
	}
	if status == service.StatusActive {
		if log.Flagged {
			if count < 1000000 {
				count++
			}
		} else {
			count = 0
		}
	}
	log.ViolationCount = count
	log.UserEmail = email
	if log.Flagged && cfg.AutoBanEnabled && count >= cfg.BanThreshold && !service.IsAdminRole(role) {
		log.AutoBanned = status == service.StatusDisabled
		if status == service.StatusActive {
			if _, err = tx.ExecContext(ctx, `UPDATE users SET status=$2,updated_at=NOW() WHERE id=$1`, *log.UserID, service.StatusDisabled); err != nil {
				return result, err
			}
			result.BanApplied = true
			log.AutoBanned = true
			previouslyBanned = true
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE moderation_user_streaks SET consecutive_hits=$2,auto_banned=$3,updated_at=NOW() WHERE user_id=$1`, *log.UserID, count, previouslyBanned); err != nil {
		return result, err
	}
	if err = createModerationLog(ctx, tx, log); err != nil {
		return result, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO moderation_enforcement_events(user_id,event_id,log_id) VALUES($1,$2,$3)`, *log.UserID, log.EnforcementID, log.ID); err != nil {
		return result, err
	}
	if log.Flagged && (cfg.EmailOnHit || result.BanApplied) && strings.TrimSpace(email) != "" && (status == service.StatusActive || result.BanApplied) {
		snapshot := *log
		snapshot.InputExcerpt = ""
		snapshot.Error = ""
		snapshot.MatchedKeyword = ""
		payload, e := json.Marshal(service.ModerationWarning{Log: snapshot, Threshold: cfg.BanThreshold})
		if e != nil {
			return result, e
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO moderation_warning_outbox(log_id,payload) VALUES($1,$2::jsonb)`, log.ID, string(payload)); err != nil {
			return result, err
		}
	}
	return result, tx.Commit()
}

func (r *contentModerationRepository) ClaimModerationWarning(ctx context.Context) (*service.ModerationWarning, error) {
	token := uuid.NewString()
	var id int64
	var raw []byte
	err := r.db.QueryRowContext(ctx, `UPDATE moderation_warning_outbox SET attempts=attempts+1,lease_token=$1,next_attempt_at=NOW()+INTERVAL '2 minutes'
 WHERE id=(SELECT id FROM moderation_warning_outbox WHERE sent_at IS NULL AND next_attempt_at<=NOW() ORDER BY id FOR UPDATE SKIP LOCKED LIMIT 1)
 RETURNING id,payload`, token).Scan(&id, &raw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var warning service.ModerationWarning
	if err = json.Unmarshal(raw, &warning); err != nil {
		return nil, err
	}
	warning.ID = id
	warning.LeaseToken = token
	return &warning, nil
}
func (r *contentModerationRepository) FinishModerationWarning(ctx context.Context, id int64, token string, sent bool) error {
	// Retry failures indefinitely with a bounded backoff; no secrets/provider response in the DB.
	_, err := r.db.ExecContext(ctx, `WITH completed AS (
 UPDATE moderation_warning_outbox SET sent_at=CASE WHEN $3 THEN NOW() ELSE NULL END,
 next_attempt_at=NOW()+make_interval(secs=>LEAST(3600,30*power(2,LEAST(attempts,7)))::double precision),
 last_error=CASE WHEN $3 THEN '' ELSE 'delivery_failed_retry_pending' END,lease_token=''
 WHERE id=$1 AND lease_token=$2 AND sent_at IS NULL RETURNING log_id)
 UPDATE content_moderation_logs SET email_sent=$3 WHERE id IN (SELECT log_id FROM completed)`, id, token, sent)
	return err
}
