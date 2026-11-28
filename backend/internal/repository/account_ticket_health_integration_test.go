//go:build integration

package repository

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestTicketHealthConcurrentPauseAndManualReset(t *testing.T) {
	ctx := context.Background()
	cache := &schedulerCacheRecorder{}
	r := newAccountRepositoryWithSQL(integrationEntClient, integrationDB, cache)
	a := mustCreateAccount(t, integrationEntClient, &service.Account{Name: t.Name(), Platform: service.PlatformOpenAI})
	started := time.Now().UTC().Add(-time.Minute)
	observe := func(outcome service.TicketHealthOutcome) {
		t.Helper()
		require.NoError(t, r.RecordTicketObservation(ctx, a.ID, started, outcome))
	}
	health := func() service.AccountTicketHealth {
		t.Helper()
		summaries, err := r.TicketHealthSummaries(ctx, []int64{a.ID}, started)
		require.NoError(t, err)
		return summaries[a.ID]
	}
	observe(service.TicketHealthAnomaly)
	observe(service.TicketHealthIssued)
	observe(service.TicketHealthUnknown)
	require.Equal(t, 1, health().Streak)
	observe(service.TicketHealthStable)
	require.Zero(t, health().Streak)
	observe(service.TicketHealthAnomaly)
	observe(service.TicketHealthAnomaly)
	require.False(t, health().AutoPaused)
	observe(service.TicketHealthAnomaly)
	require.True(t, health().AutoPaused, "missing setting must pause exactly on anomaly three")
	observe(service.TicketHealthStable)
	require.True(t, health().AutoPaused, "stable resets streak but must not re-enable the account")
	require.Zero(t, health().Streak)
	enable := true
	_, err := r.BulkUpdate(ctx, []int64{a.ID}, service.AccountBulkUpdate{Schedulable: &enable})
	require.NoError(t, err)
	oldStart := started
	var resetAt time.Time
	require.NoError(t, integrationDB.QueryRow(`SELECT ticket_health_reset_at FROM accounts WHERE id=$1`, a.ID).Scan(&resetAt))
	started = resetAt.Add(time.Millisecond)
	before := health().Buckets[5]
	cache.setAccounts = nil

	const workers = 16
	start := make(chan struct{})
	done := make(chan error, workers)
	for range workers {
		go func() {
			<-start
			done <- r.RecordTicketObservation(ctx, a.ID, started, service.TicketHealthAnomaly)
		}()
	}
	close(start)
	for range workers {
		require.NoError(t, <-done)
	}
	h := health()
	require.Equal(t, workers, h.Streak)
	require.True(t, h.AutoPaused)
	require.EqualValues(t, before.Anomaly+workers, h.Buckets[5].Anomaly)
	require.Equal(t, before.Stable, h.Buckets[5].Stable)
	require.Equal(t, before.Issued, h.Buckets[5].Issued)
	require.Equal(t, before.Unknown, h.Buckets[5].Unknown)
	require.Len(t, cache.setAccounts, 1)
	require.False(t, cache.setAccounts[0].Schedulable)
	var events int
	err = integrationDB.QueryRow(`SELECT count(*) FROM scheduler_outbox WHERE account_id=$1 AND event_type=$2`, a.ID, service.SchedulerOutboxEventAccountChanged).Scan(&events)
	require.NoError(t, err)
	require.Equal(t, 1, events)

	_, err = r.BulkUpdate(ctx, []int64{a.ID}, service.AccountBulkUpdate{Schedulable: &enable})
	require.NoError(t, err)
	require.NoError(t, r.RecordTicketObservation(ctx, a.ID, oldStart, service.TicketHealthAnomaly))
	reset := health()
	require.False(t, reset.AutoPaused)
	require.Zero(t, reset.Streak)
	require.Equal(t, h.Buckets, reset.Buckets)
	require.NoError(t, integrationDB.QueryRow(`SELECT ticket_health_reset_at FROM accounts WHERE id=$1`, a.ID).Scan(&resetAt))
	require.NoError(t, r.RecordTicketObservation(ctx, a.ID, resetAt.Add(time.Millisecond), service.TicketHealthAnomaly))
	require.Equal(t, 1, health().Streak)
}

func TestTicketHealthThresholdAndRollback(t *testing.T) {
	ctx := context.Background()
	r := newAccountRepositoryWithSQL(integrationEntClient, integrationDB, nil)
	now := time.Now().UTC()
	t.Cleanup(func() {
		_, _ = integrationDB.Exec(`DELETE FROM settings WHERE key=$1`, service.SettingKeyTicketHealthThreshold)
	})
	for _, raw := range []string{"0", "garbage", "21", "1"} {
		t.Run(raw, func(t *testing.T) {
			_, err := integrationDB.Exec(`INSERT INTO settings(key,value) VALUES ($1,$2) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, service.SettingKeyTicketHealthThreshold, raw)
			require.NoError(t, err)
			a := mustCreateAccount(t, integrationEntClient, &service.Account{Name: t.Name(), Platform: service.PlatformOpenAI})
			for range 4 {
				require.NoError(t, r.RecordTicketObservation(ctx, a.ID, now, service.TicketHealthAnomaly))
			}
			h, err := r.TicketHealthSummaries(ctx, []int64{a.ID}, now)
			require.NoError(t, err)
			require.Equal(t, 4, h[a.ID].Streak)
			require.Equal(t, raw == "1", h[a.ID].AutoPaused)
		})
	}

	// An outbox error must roll back the pause, the streak, and the bucket write.
	a := mustCreateAccount(t, integrationEntClient, &service.Account{Name: "outbox-rollback", Platform: service.PlatformOpenAI})
	_, err := integrationDB.Exec(fmt.Sprintf(`ALTER TABLE scheduler_outbox ADD CONSTRAINT ticket_health_fail_outbox CHECK (account_id <> %d) NOT VALID`, a.ID))
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = integrationDB.Exec(`ALTER TABLE scheduler_outbox DROP CONSTRAINT ticket_health_fail_outbox`)
	})
	require.Error(t, r.RecordTicketObservation(ctx, a.ID, now, service.TicketHealthAnomaly))
	sums, err := r.TicketHealthSummaries(ctx, []int64{a.ID}, now)
	require.NoError(t, err)
	require.Equal(t, service.EmptyAccountTicketHealth(now), sums[a.ID])
	account, err := r.GetByID(ctx, a.ID)
	require.NoError(t, err)
	require.True(t, account.Schedulable)
}

func TestTicketHealthRingAndEligibility(t *testing.T) {
	ctx := context.Background()
	r := newAccountRepositoryWithSQL(integrationEntClient, integrationDB, nil)
	a := mustCreateAccount(t, integrationEntClient, &service.Account{Name: t.Name(), Platform: service.PlatformOpenAI})
	now := time.Date(2026, 2, 1, 2, 17, 0, 0, time.FixedZone("+530", 19800))
	for i := 7; i >= 0; i-- {
		require.NoError(t, r.RecordTicketObservation(ctx, a.ID, now.Add(-time.Duration(i)*time.Hour), service.TicketHealthIssued))
	}
	require.NoError(t, r.RecordTicketObservation(ctx, a.ID, now.Add(-6*time.Hour), service.TicketHealthUnknown))
	var count int
	require.NoError(t, integrationDB.QueryRow(`SELECT count(*) FROM account_ticket_health_buckets WHERE account_id=$1`, a.ID).Scan(&count))
	require.Equal(t, 6, count)
	ids := []int64{a.ID}
	for _, other := range []*service.Account{
		{Name: "other-platform"},
		{Name: "api-key", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey},
		{Name: "synthetic", Platform: service.PlatformOpenAI, Extra: map[string]any{"synthetic_ui_test": true}},
		{Name: "identity", Platform: service.PlatformOpenAI, Credentials: map[string]any{"auth_mode": "\tAGENTIDENTITY\n"}},
		{Name: "shadow", Platform: service.PlatformOpenAI, ParentAccountID: &a.ID, QuotaDimension: "spark"},
	} {
		other = mustCreateAccount(t, integrationEntClient, other)
		ids = append(ids, other.ID)
		require.NoError(t, r.RecordTicketObservation(ctx, other.ID, now, service.TicketHealthAnomaly))
	}
	h, err := r.TicketHealthSummaries(ctx, ids, now)
	require.NoError(t, err)
	require.Len(t, h[a.ID].Buckets, 6)
	for i, b := range h[a.ID].Buckets {
		require.True(t, b.Start.Equal(now.UTC().Truncate(time.Hour).Add(time.Duration(i-5)*time.Hour)))
		require.EqualValues(t, 1, b.Issued)
		require.Zero(t, b.Unknown)
	}
	for _, id := range ids[1:] {
		require.Equal(t, service.EmptyAccountTicketHealth(now), h[id])
	}
}
