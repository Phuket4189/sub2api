package main

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestDeskAuditTimeoutClassification(t *testing.T) {
	require.ErrorIs(t, deskTransportError(fmt.Errorf("transport: %w", context.DeadlineExceeded)), deskWaitTimeout)
	require.ErrorIs(t, deskTransportError(errors.New("arbitrary sensitive response")), workerErr)
	require.ErrorIs(t, deskTransportError(context.Canceled), workerErr)
}

func TestDeskAuditStepIsScopedAndRedacted(t *testing.T) {
	db, m, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	appendStep := deskStepWriter(db)
	j := platformJob{Owner: 1, Intake: 8, ID: "history-job"}
	for _, step := range []string{"DESK_AUTH_CHECKED", "DESK_DISPATCHING", "DESK_REPLY_RECEIVED"} {
		m.ExpectExec(`INSERT INTO public.accountdesk_operation_events[\s\S]*WHERE owner_id=\$1 AND intake_id=\$2 AND job_id=\$3 AND status=\$4`).WithArgs(j.Owner, j.Intake, j.ID, "logging_in", step).WillReturnResult(sqlmock.NewResult(1, 1))
		appendStep(context.Background(), j, "logging_in", step)
	}
	require.NoError(t, m.ExpectationsWereMet())
	if got := deskTransportError(errors.New("SECRET")); got.Error() == "SECRET" {
		t.Fatal("raw error leaked")
	}
	// Unknown event text must return before accessing the database.
	deskStepWriter(nil)(context.Background(), j, "logging_in", "arbitrary secret string")
}
