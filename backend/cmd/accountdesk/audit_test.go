package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestAuditReadOnlyHTTP(t *testing.T) {
	s, _, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case mePath:
			fmt.Fprint(w, goodMe)
		case deskPath:
			fmt.Fprint(w, goodDesk)
		default:
			t.Errorf("unexpected upstream %s", r.URL.Path)
		}
	})
	db, m, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	s.auditDB = db
	for _, q := range []string{"audit=0", "audit=1&audit=1", "audit=1&owner_id=22", "audit=1&page=1", "audit=1&platform_record_id=1", "audit=1&intake_id=-1", "audit=1&before_id=0", "audit=1&before_id=1&before_id=2", "audit=1&job_id=", "audit=1&job_id=j%2Fq", "audit=1&timezone=../secret", "job_id=123"} {
		require.Equal(t, 400, request(s, "GET", intakePath+"?"+q, "one", "").Code, q)
	}
	require.Equal(t, 401, request(s, "GET", intakePath+"?audit=1", "", "").Code)
	for _, filter := range []string{"action=", "action=account", "action=platform&action=platform", "result=ready", "result=", "from_date=2025-02-29", "from_date=2026-2-01", "from_date=0000-01-01", "to_date=", "to_date=2026-01-01T12:00:00Z", "from_date=2026-01-02&to_date=2026-01-01", "timezone=", "timezone=Local", "timezone=Missing/Zone"} {
		w := request(s, "GET", intakePath+"?audit=1&"+filter, "one", "")
		require.Equal(t, 400, w.Code, filter)
	}
	for _, method := range []string{"POST", "PATCH"} {
		require.Equal(t, 400, request(s, method, intakePath+"?audit=1", "one", "").Code)
	}
	m.ExpectBegin()
	m.ExpectQuery(regexp.QuoteMeta(auditCountsSQL)).WithArgs(71, 12, "job-demo", "platform", "success", "2026-04-10", "2026-04-10", "Asia/Shanghai").WillReturnRows(sqlmock.NewRows([]string{"success", "failed", "processing"}).AddRow(1, 0, 0))
	rows := sqlmock.NewRows([]string{"id", "ts", "intake", "job", "action", "status", "message", "fields"})
	at := time.Date(2026, 4, 10, 0, 0, 0, 0, time.UTC)
	for i := 0; i < auditPageSize+1; i++ {
		rows.AddRow(500-i, at, 12, "job-demo", "platform", "completed", "KEY_SAVED", "{}")
	}
	m.ExpectQuery(regexp.QuoteMeta(auditEventsSQL)).WithArgs(71, 12, "job-demo", "platform", "success", "2026-04-10", "2026-04-10", "Asia/Shanghai", 501, auditPageSize+1).WillReturnRows(rows)
	m.ExpectCommit()
	w := request(s, "GET", intakePath+"?audit=1&intake_id=12&job_id=job-demo&before_id=501&timezone=Asia%2FShanghai&action=platform&result=success&from_date=2026-04-10&to_date=2026-04-10", "one", "")
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Header().Get("Cache-Control"), "no-store")
	var v struct {
		Data auditData `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &v))
	require.Len(t, v.Data.Events, auditPageSize)
	require.EqualValues(t, 451, v.Data.Next)
	require.Equal(t, auditCounts{Success: 1}, v.Data.Counts)
	require.Equal(t, "2026-04-10T08:00:00+08:00", v.Data.Events[0].Timestamp)
	require.Equal(t, []string{}, v.Data.Events[0].Fields)
	require.NoError(t, m.ExpectationsWereMet())
}

// Runs against a fresh socket-only PostgreSQL cluster when the local server tools are installed.
// No DSN override: this test cannot select a deployed database.
func TestAuditPostgres(t *testing.T) {
	initdb, err := exec.LookPath("initdb")
	if err != nil {
		t.Skip("local PostgreSQL initdb and pg_ctl required")
	}
	ctl := filepath.Join(filepath.Dir(initdb), "pg_ctl")
	root, err := os.MkdirTemp("/tmp", "desk-audit-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	run := func(bin string, args ...string) {
		t.Helper()
		out, e := exec.Command(bin, args...).CombinedOutput()
		require.NoError(t, e, "%s", out)
	}
	data := filepath.Join(root, "db")
	run(initdb, "-D", data, "-A", "trust", "-U", "audit_test", "--no-locale")
	run(ctl, "-D", data, "-l", filepath.Join(root, "log"), "-o", "-k "+root+" -c listen_addresses=''", "-w", "start")
	t.Cleanup(func() { run(ctl, "-D", data, "-m", "immediate", "-w", "stop") })
	conn := func(name string) *sql.DB {
		d, e := sql.Open("postgres", fmt.Sprintf("host=%s user=audit_test dbname=%s sslmode=disable", root, name))
		require.NoError(t, e)
		t.Cleanup(func() { _ = d.Close() })
		return d
	}
	boot := conn("postgres")
	_, err = boot.Exec("CREATE DATABASE accountdesk")
	require.NoError(t, err)
	db := conn("accountdesk")
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		require.NoError(t, migrate(ctx, db, "../../../deploy/accountdesk/desk-schema.sql"))
	}
	var ok bool
	require.NoError(t, db.QueryRow(auditReady).Scan(&ok))
	require.True(t, ok)
	execSQL := func(q string) { t.Helper(); _, e := db.Exec(q); require.NoError(t, e) }
	execSQL(`INSERT INTO public.account_desk_intake(id,owner_id,account,account_key,has_mailbox,sealed_material) VALUES(1,71,'private-account','private-account',false,'private-sealed'),(2,72,'other','other',false,'private-other')`)
	execSQL(`UPDATE public.account_desk_intake SET note='private-note',cost_cents=349 WHERE id=1; UPDATE public.account_desk_intake SET note=note WHERE id=1; DELETE FROM public.account_desk_intake WHERE id=1`)
	tx, e := db.Begin()
	require.NoError(t, e)
	_, e = tx.Exec(`DELETE FROM public.account_desk_intake WHERE id=2`)
	require.NoError(t, e)
	require.NoError(t, tx.Rollback())
	execSQL(`INSERT INTO public.accountdesk_platform_jobs(owner_id,intake_id,job_id,actor_session,instance_id,status,expires_at) VALUES(71,1,'j1','private-session','private-instance','logging_in',now()); UPDATE public.accountdesk_platform_jobs SET status='failed',message_code='LOGIN_FAILED'; UPDATE public.accountdesk_platform_jobs SET organization_id='private-org'; UPDATE public.accountdesk_platform_jobs SET job_id='j2',status='logging_in',message_code=''; UPDATE public.accountdesk_platform_jobs SET status='ready',message_code='private-code'`)
	q := auditQuery{zone: time.UTC}
	get := func(owner int64, q auditQuery) auditData {
		d, e := readAudit(ctx, db, owner, q)
		require.NoError(t, e)
		return d
	}
	d := get(71, q)
	require.Len(t, d.Events, 7)
	require.Equal(t, auditCounts{Success: 4, Failed: 1}, d.Counts)
	raw, e := json.Marshal(d)
	require.NoError(t, e)
	require.NotContains(t, string(raw), "private-")
	require.Equal(t, "account_deleted", d.Events[4].Action)
	require.EqualValues(t, 1, d.Events[4].Intake)
	require.Equal(t, []string{"note", "cost_cents"}, d.Events[5].Fields)
	q.intake = 1
	q.job = "j1"
	d = get(71, q)
	require.Len(t, d.Events, 2)
	require.Equal(t, auditCounts{Failed: 1}, d.Counts)
	q.before = d.Events[0].ID
	d = get(71, q)
	require.Len(t, d.Events, 1)
	require.Equal(t, auditCounts{Failed: 1}, d.Counts)
	require.Empty(t, get(72, q).Events)
	q = auditQuery{zone: time.UTC}
	d = get(72, q)
	require.Len(t, d.Events, 1)
	require.Equal(t, "account_added", d.Events[0].Action)
	execSQL(`UPDATE public.account_desk_intake SET admin_note='phase-0' WHERE id=2; DO $$ BEGIN FOR i IN 1..51 LOOP UPDATE public.account_desk_intake SET admin_note='phase-'||i WHERE id=2; END LOOP; END $$;`)
	d = get(72, q)
	require.Len(t, d.Events, auditPageSize)
	require.NotZero(t, d.Next)
	q.before = d.Next
	older := get(72, q)
	require.Len(t, older.Events, 3)
	require.Zero(t, older.Next)
	require.Less(t, older.Events[0].ID, d.Next)
	require.Equal(t, d.Counts, older.Counts)
	require.EqualValues(t, 53, d.Counts.Success)
	// Every value in changed_fields is a literal column label, including sensitive-column changes.
	require.False(t, strings.Contains(fmt.Sprint(older.Events), "phase-"))
	// March 8 in New York spans [05:00Z, 04:00Z), a 23-hour local day.
	insert := func(owner int, job, action, status, stamp string) {
		t.Helper()
		_, e := db.Exec(`INSERT INTO public.accountdesk_operation_events(owner_id,intake_id,job_id,action,status,occurred_at) VALUES($1,9,$2,$3,$4,$5)`, owner, job, action, status, stamp)
		require.NoError(t, e)
	}
	insert(73, "a", "platform", "logging_in", "2026-03-08 04:59:59Z")
	insert(73, "a", "platform", "logging_in", "2026-03-08 05:00:00Z")
	insert(73, "a", "platform", "failed", "2026-03-08 07:00:00Z")
	insert(73, "a", "platform", "outcome_unknown", "2026-03-09 03:59:59.999999Z")
	insert(73, "b", "platform", "cancelled", "2026-03-09 04:00:00Z")
	insert(73, "", "account_added", "completed", "2026-03-08 08:00:00Z")
	insert(74, "a", "platform", "ready", "2026-03-08 08:00:00Z")
	for _, tc := range []struct {
		filter string
		rows   int
		counts auditCounts
	}{
		{"&action=platform", 3, auditCounts{Failed: 1}},
		{"&result=processing", 0, auditCounts{}},
		{"&action=platform&result=failed", 3, auditCounts{Failed: 1}},
		{"&result=success", 1, auditCounts{Success: 1}},
		{"&action=account_deleted", 0, auditCounts{}},
		{"&intake_id=10", 0, auditCounts{}},
	} {
		params, err := url.ParseQuery("audit=1&timezone=America/New_York&from_date=2026-03-08&to_date=2026-03-08" + tc.filter)
		require.NoError(t, err)
		query, ok := parseAudit(params)
		require.True(t, ok)
		d := get(73, query)
		require.Len(t, d.Events, tc.rows, tc.filter)
		require.Equal(t, tc.counts, d.Counts, tc.filter)
		for _, event := range d.Events {
			require.True(t, strings.HasPrefix(event.Timestamp, "2026-03-08"))
		}
	}
}
