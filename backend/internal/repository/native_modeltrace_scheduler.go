package repository

import (
	"context"
	"database/sql"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Enqueue in the same transaction as the account pause; synchronize the live
// routing snapshot after commit so a successful pause takes effect immediately.
func (r *accountRepository) NativeModelTraceEnqueue(ctx context.Context, tx *sql.Tx, id int64) error {
	return enqueueSchedulerOutbox(ctx, tx, service.SchedulerOutboxEventAccountChanged, &id, nil, nil)
}
func (r *accountRepository) NativeModelTraceSync(ctx context.Context, id int64) {
	r.syncSchedulerAccountSnapshotDetached(ctx, id)
}
