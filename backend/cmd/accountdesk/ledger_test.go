package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"net/http"
	"testing"
)

func TestDeskReceiptMustAlreadyBelongToActor(t *testing.T) {
	s, _, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "GET", r.Method)
		switch r.URL.Path {
		case mePath:
			fmt.Fprint(w, goodMe)
		case deskPath:
			fmt.Fprint(w, `{"code":0,"data":{"items":[{"id":4,"status":"staged"},{"id":5,"status":"reauth_required"}]}}`)
		default:
			t.Fatalf("unexpected route %s", r.URL.Path)
		}
	})
	n := 0
	s.link = func(_ context.Context, owner, intake, oauth int64) error {
		n++
		require.EqualValues(t, 71, owner)
		require.EqualValues(t, 4, oauth)
		if intake != 9 {
			return errLinkConflict
		}
		return nil
	}
	for _, tc := range []struct {
		data   string
		status int
	}{
		{`{"intake_id":9,"oauth_row_id":4}`, 200}, {`{"intake_id":9,"oauth_row_id":4}`, 200},
		{`{"intake_id":9,"oauth_row_id":5}`, 403}, {`{"intake_id":9,"oauth_row_id":77}`, 403},
		{`{"intake_id":22,"oauth_row_id":4}`, 409}, {`{"intake_id":-1,"oauth_row_id":4}`, 400}, {`{"intake_id":9,"oauth_row_id":4,"owner":22}`, 400},
	} {
		require.Equal(t, tc.status, request(s, "PATCH", intakePath, "one", tc.data).Code)
	}
	require.Equal(t, 3, n)
	require.Equal(t, 401, request(s, "PATCH", intakePath, "", `{}`).Code)
}

func TestPersistDeskLinkNeverOverwritesOrUsesCoreDB(t *testing.T) {
	db, m, e := sqlmock.New()
	require.NoError(t, e)
	defer db.Close()
	link := persistLink(db)
	const query = `^UPDATE public.account_desk_intake SET oauth_row_id=\$3 WHERE owner_id=\$1 AND id=\$2 AND \(oauth_row_id IS NULL OR oauth_row_id=\$3\)$`
	m.ExpectExec(query).WithArgs(int64(71), int64(9), int64(4)).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, link(context.Background(), 71, 9, 4))
	m.ExpectExec(query).WithArgs(int64(71), int64(9), int64(6)).WillReturnResult(sqlmock.NewResult(0, 0))
	require.ErrorIs(t, link(context.Background(), 71, 9, 6), errLinkConflict)
	m.ExpectExec(query).WillReturnError(errors.New("mock db unavailable"))
	require.Error(t, link(context.Background(), 71, 9, 4))
	require.NoError(t, m.ExpectationsWereMet())
}
