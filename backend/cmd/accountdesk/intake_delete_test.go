package main

import (
	"fmt"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"net/http"
	"testing"
)

func TestIntakeDeleteStrict(t *testing.T) {
	for _, raw := range []string{`{}`, `{"intake_action":"delete"}`, `{"intake_action":"delete","intake_id":1,"items":[]}`, `{"intake_action":"delete","intake_id":1,"owner_id":71}`, `{"intake_action":"delete","intake_id":1,"intake_id":2}`, `{"intake_action":"delete","intake_id":1,"intake_action":"delete"}`, `{"intake_action":"delete","Intake_id":1}`, `{"intake_action":"DELETE","intake_id":1}`, `{"intake_action":"delete","intake_id":1} {}`} {
		_, ok := parseIntakeDelete([]byte(raw))
		require.False(t, ok, raw)
	}
	for _, n := range []string{`null`, `"1"`, `1.0`, `1e1`, `0`, `-1`, `9223372036854775808`} {
		_, ok := parseIntakeDelete([]byte(`{"intake_action":"delete","intake_id":` + n + `}`))
		require.False(t, ok, n)
	}
	id, ok := parseIntakeDelete([]byte(`{"intake_id":9223372036854775807,"intake_action":"delete"}`))
	require.True(t, ok)
	require.EqualValues(t, 9223372036854775807, id)
}

func TestIntakeDeleteHTTP(t *testing.T) {
	s, _, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected core mutation %s", r.Method)
		}
		switch r.URL.Path {
		case mePath:
			fmt.Fprint(w, goodMe)
		case deskPath:
			fmt.Fprint(w, goodDesk)
		default:
			t.Errorf("unexpected upstream %s", r.URL.Path)
		}
	})
	db, m, e := sqlmock.New()
	require.NoError(t, e)
	defer db.Close()
	s.auditDB = db
	const raw = `{"intake_action":"delete","intake_id":2}`
	require.Equal(t, 401, request(s, "POST", intakePath, "", raw).Code)
	require.Equal(t, 400, request(s, "POST", intakePath, "one", `{"intake_action":"delete","intake_id":2,"platform_action":"cancel"}`).Code)
	for _, state := range []string{"missing", "lock busy", "in use", "deleted"} {
		m.ExpectBegin()
		rows := sqlmock.NewRows([]string{"id"})
		if state != "missing" {
			rows.AddRow(2)
		}
		m.ExpectQuery(`^SELECT id FROM public\.account_desk_intake WHERE owner_id=\$1 AND id=\$2 FOR UPDATE$`).WithArgs(71, 2).WillReturnRows(rows)
		if state != "missing" {
			m.ExpectQuery(`^SELECT pg_try_advisory_xact_lock\(\$1\)$`).WithArgs(platformLock).WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(state != "lock busy"))
		}
		if state == "in use" || state == "deleted" {
			m.ExpectQuery(`^SELECT EXISTS\(SELECT 1 FROM public\.accountdesk_platform_jobs .* OR EXISTS\(SELECT 1 FROM public\.accountdesk_platform_issuance WHERE owner_id=\$1 AND intake_id=\$2\)$`).WithArgs(71, 2).WillReturnRows(sqlmock.NewRows([]string{"used"}).AddRow(state == "in use"))
		}
		if state == "deleted" {
			m.ExpectQuery(`^DELETE FROM public\.account_desk_intake WHERE owner_id=\$1 AND id=\$2 RETURNING id$`).WithArgs(71, 2).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(2))
			m.ExpectCommit()
		} else {
			m.ExpectRollback()
		}
		w := request(s, "POST", intakePath, "one", raw)
		switch state {
		case "missing":
			require.Equal(t, 404, w.Code)
		case "deleted":
			require.Equal(t, 200, w.Code)
			require.JSONEq(t, `{"code":0,"data":{"deleted_id":2}}`, w.Body.String())
		default:
			require.Equal(t, 409, w.Code)
			require.Contains(t, w.Body.String(), "INTAKE_IN_USE")
		}
	}
	require.NoError(t, m.ExpectationsWereMet())
}
