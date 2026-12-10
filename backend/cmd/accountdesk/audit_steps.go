package main

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var deskWaitTimeout = errors.New("desk timed out waiting for worker")

func deskTransportError(err error) error {
	var t interface{ Timeout() bool }
	if errors.As(err, &t) && t.Timeout() {
		return deskWaitTimeout
	}
	return workerErr
}

// Record coordinator milestones only, never request or response contents.
func deskStepWriter(db *sql.DB) func(context.Context, platformJob, string, string) {
	return func(parent context.Context, j platformJob, status, code string) {
		switch code {
		case "DESK_AUTH_CHECKED", "DESK_DISPATCHING", "DESK_REPLY_RECEIVED":
		default:
			return
		}
		ctx, cancel := context.WithTimeout(parent, 500*time.Millisecond)
		defer cancel()
		_, _ = db.ExecContext(ctx, `INSERT INTO public.accountdesk_operation_events(owner_id,intake_id,job_id,action,status,message_code)
    SELECT owner_id,intake_id,job_id,'platform',status,$5 FROM public.accountdesk_platform_jobs
    WHERE owner_id=$1 AND intake_id=$2 AND job_id=$3 AND status=$4 FOR SHARE`, j.Owner, j.Intake, j.ID, status, code)
	}
}
