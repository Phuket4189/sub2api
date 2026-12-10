package repository

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

// Eligibility can change while a gateway request is in flight.
const lockTicketHealthAccountSQL = `
 SELECT schedulable, status, ticket_health_streak, ticket_health_reset_at, coalesce(credentials ->> 'auth_mode', '') FROM accounts
 WHERE id = $1 AND deleted_at IS NULL AND platform = 'openai' AND type = 'oauth'
 AND parent_account_id IS NULL AND (extra -> 'synthetic_ui_test') IS DISTINCT FROM 'true'::jsonb
 FOR UPDATE`

const upsertTicketHealthBucketSQL = `
 INSERT INTO account_ticket_health_buckets AS b (account_id, slot, hour_start, issued, stable, anomaly, unknown)
 VALUES ($1, $2, $3, ($4 = 'issued')::int, ($4 = 'stable')::int, ($4 = 'anomaly')::int, ($4 = 'unknown')::int)
 ON CONFLICT (account_id, slot) DO UPDATE SET
 hour_start = excluded.hour_start,
 issued = excluded.issued + CASE WHEN b.hour_start = excluded.hour_start THEN b.issued ELSE 0 END,
 stable = excluded.stable + CASE WHEN b.hour_start = excluded.hour_start THEN b.stable ELSE 0 END,
 anomaly = excluded.anomaly + CASE WHEN b.hour_start = excluded.hour_start THEN b.anomaly ELSE 0 END,
 unknown = excluded.unknown + CASE WHEN b.hour_start = excluded.hour_start THEN b.unknown ELSE 0 END
 WHERE excluded.hour_start >= b.hour_start`

func (r *accountRepository) RecordTicketObservation(ctx context.Context, accountID int64, startedAt time.Time, outcome service.TicketHealthOutcome) error {
	if startedAt.IsZero() || accountID <= 0 {
		return errors.New("ticket health observation requires a start time and account ID")
	}
	switch outcome {
	case service.TicketHealthIssued, service.TicketHealthStable, service.TicketHealthAnomaly, service.TicketHealthUnknown:
	default:
		return errors.New("invalid ticket health outcome")
	}
	db, ok := r.sql.(interface {
		BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
	})
	if !ok {
		return errors.New("ticket health observations require a transactional database")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var schedulable bool
	var status, authMode string
	var streak int
	var resetAt sql.NullTime
	err = tx.QueryRowContext(ctx, lockTicketHealthAccountSQL, accountID).Scan(&schedulable, &status, &streak, &resetAt, &authMode)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if strings.EqualFold(strings.TrimSpace(authMode), service.OpenAIAuthModeAgentIdentity) || (resetAt.Valid && !startedAt.After(resetAt.Time)) {
		return nil
	}
	hour := startedAt.UTC().Truncate(time.Hour)
	slot := (hour.Unix()/3600%6 + 6) % 6
	if _, err := tx.ExecContext(ctx, upsertTicketHealthBucketSQL, accountID, slot, hour, string(outcome)); err != nil {
		return err
	}
	next, pause := streak, false
	switch outcome {
	case service.TicketHealthStable:
		next = 0
	case service.TicketHealthAnomaly:
		if next < math.MaxInt32 {
			next++
		}
		if schedulable && status == service.StatusActive {
			threshold, err := ticketHealthThreshold(ctx, tx)
			if err != nil {
				return err
			}
			pause = threshold > 0 && next >= threshold
		}
	}
	if pause {
		_, err = tx.ExecContext(ctx, `UPDATE accounts SET ticket_health_streak = $2, ticket_health_auto_paused = true,
			schedulable = false, updated_at = now() WHERE id = $1`, accountID, next)
		if err == nil {
			err = enqueueSchedulerOutbox(ctx, tx, service.SchedulerOutboxEventAccountChanged, &accountID, nil, nil)
		}
	} else if next != streak {
		_, err = tx.ExecContext(ctx, `UPDATE accounts SET ticket_health_streak = $2 WHERE id = $1`, accountID, next)
	}
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if pause {
		r.syncSchedulerAccountSnapshotDetached(ctx, accountID)
	}
	return nil
}

func ticketHealthThreshold(ctx context.Context, tx *sql.Tx) (int, error) {
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = $1`, service.SettingKeyTicketHealthThreshold).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return service.DefaultTicketHealthThreshold, nil
	}
	if err != nil {
		return 0, err
	}
	threshold, err := service.ParseTicketHealthThreshold(raw)
	if err != nil {
		return 0, nil // Malformed administrative setting: retain metrics, disable automatic pauses.
	}
	return threshold, nil
}

func (r *accountRepository) TicketHealthSummaries(ctx context.Context, ids []int64, now time.Time) (map[int64]service.AccountTicketHealth, error) {
	out := make(map[int64]service.AccountTicketHealth, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	current := now.UTC().Truncate(time.Hour)
	first := current.Add(-5 * time.Hour)
	rows, err := r.sql.QueryContext(ctx, `
		SELECT a.id, a.ticket_health_streak, a.ticket_health_auto_paused, b.hour_start,
		       coalesce(b.issued,0), coalesce(b.stable,0), coalesce(b.anomaly,0), coalesce(b.unknown,0)
		FROM accounts a LEFT JOIN account_ticket_health_buckets b
		  ON a.id = b.account_id AND b.hour_start BETWEEN $2 AND $3
		WHERE a.id = ANY($1) AND a.deleted_at IS NULL`, pq.Array(ids), first, current)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var streak int
		var paused bool
		var hour sql.NullTime
		var bucket service.TicketHealthBucket
		if err := rows.Scan(&id, &streak, &paused, &hour, &bucket.Issued, &bucket.Stable, &bucket.Anomaly, &bucket.Unknown); err != nil {
			return nil, err
		}
		h, ok := out[id]
		if !ok {
			h = service.EmptyAccountTicketHealth(now)
			h.Streak, h.AutoPaused = streak, paused
		}
		if hour.Valid {
			bucket.Start = hour.Time.UTC()
			h.Buckets[int(bucket.Start.Sub(first)/time.Hour)] = bucket
		}
		out[id] = h
	}
	return out, rows.Err()
}
