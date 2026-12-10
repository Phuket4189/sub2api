package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func platformFixture(t *testing.T) (*platformManager, sqlmock.Sqlmock) {
	t.Helper()
	db, m, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, m.ExpectationsWereMet()); db.Close() })
	return &platformManager{db: db, enc: fixtureCipher(t), instance: "instance-a", life: context.Background(), active: map[string]context.CancelFunc{}}, m
}
func expectPlatformExists(m sqlmock.Sqlmock, owner, intake int64, exists bool) {
	m.ExpectQuery(`^SELECT EXISTS\(SELECT 1 FROM public.account_desk_intake`).WithArgs(owner, intake).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(exists))
}
func noIssuance(m sqlmock.Sqlmock, owner, intake int64) {
	m.ExpectQuery(`^SELECT issuance_id`).WithArgs(owner, intake).WillReturnError(sql.ErrNoRows)
}
func jobRows(j platformJob) *sqlmock.Rows {
	return sqlmock.NewRows(strings.Split(platformJobColumns, ",")).AddRow(j.Owner, j.Intake, j.ID, j.Session, j.Instance, j.Status, j.Message, j.Org, j.Role, j.Kind, j.Expires)
}

func TestPlatformActionsBodyStrictAndNeverEchoesSecrets(t *testing.T) {
	for _, raw := range []string{
		`{"platform_action":"login","intake_id":2,"items":[]}`,
		`{"platform_action":"login","platform_action":"cancel","intake_id":2}`,
		`{"platform_action":"login","intake_id":2,"url":"https://attacker.invalid"}`,
		`{"platform_action":"verify","intake_id":2,"verification_code":"123"}`,
		`{"platform_action":"create_admin_key","intake_id":2,"organization_id":"org-x/escape","key_name":"x"}`,
		`{"platform_action":"create_admin_key","intake_id":2,"organization_id":"org-x","key_name":"bad\nvalue"}`,
		`{"platform_action":"login","intake_id":0}`, `{} {}`, `[]`,
	} {
		_, err := parsePlatformRequest([]byte(raw))
		require.Error(t, err)
	}
	a, err := parsePlatformRequest([]byte(`{"platform_action":"verify","intake_id":2,"verification_code":"123456"}`))
	require.NoError(t, err)
	require.Equal(t, "123456", a.Code)
	b, err := json.Marshal(platformView{Status: "ready", IntakeID: 2})
	require.NoError(t, err)
	for _, key := range []string{"password", "second_factor", "\"admin_key\"", "ciphertext", "verification_code"} {
		require.NotContains(t, string(b), key)
	}
}

func TestPlatformStatusIsOwnerScopedReadOnlyAndRestartSafe(t *testing.T) {
	p, m := platformFixture(t)
	owner, intake := int64(71), int64(2)
	expectPlatformExists(m, owner, intake, false)
	_, err := p.status(context.Background(), owner, intake, "s")
	require.ErrorIs(t, err, sql.ErrNoRows)
	expectPlatformExists(m, owner, intake, true)
	noIssuance(m, owner, intake)
	m.ExpectQuery(`^SELECT owner_id`).WithArgs(owner, intake).WillReturnError(sql.ErrNoRows)
	v, err := p.status(context.Background(), owner, intake, "s")
	require.NoError(t, err)
	require.Equal(t, "disabled", v.Status)
	j := platformJob{Owner: owner, Intake: intake, ID: "j", Session: "s", Instance: "old-instance", Status: "creating_admin_key", Org: "org-fixture", Role: "owner", Expires: time.Now().Add(time.Minute)}
	expectPlatformExists(m, owner, intake, true)
	m.ExpectQuery(`^SELECT issuance_id`).WithArgs(owner, intake).WillReturnRows(sqlmock.NewRows([]string{"id", "job", "org", "name", "state"}).AddRow("a", "j", "org-fixture", "named", "reserved"))
	m.ExpectQuery(`^SELECT owner_id`).WithArgs(owner, intake).WillReturnRows(jobRows(j))
	v, err = p.status(context.Background(), owner, intake, "s")
	require.NoError(t, err)
	require.Equal(t, "outcome_unknown", v.Status)
	require.False(t, v.CanCreate)
	expectPlatformExists(m, owner, intake, true)
	noIssuance(m, owner, intake)
	m.ExpectQuery(`^SELECT owner_id`).WithArgs(owner, intake).WillReturnRows(jobRows(j))
	_, err = p.status(context.Background(), owner, intake, "other-session")
	require.ErrorIs(t, err, errPlatformSession)
	// No ExpectExec here: polling must be entirely read-only, including stale jobs.
}

func TestSavedPlatformReceiptIsIdempotent(t *testing.T) {
	p, m := platformFixture(t)
	expectPlatformExists(m, 71, 2, true)
	m.ExpectQuery(`^SELECT issuance_id`).WithArgs(int64(71), int64(2)).WillReturnRows(sqlmock.NewRows([]string{"id", "job", "org", "name", "state"}).AddRow("a", "j", "org-fixture", "named", "saved"))
	v, err := p.start(context.Background(), 71, "new-owner-session", credentials{}, platformRequest{Action: "create_admin_key", Intake: 2})
	require.NoError(t, err)
	require.Equal(t, "completed", v.Status)
	require.True(t, v.HasKey)
	require.Equal(t, 1, v.Count)
	require.False(t, v.CanCreate)
}

func TestPlatformMaterialDecryptsOnlyMatchingOwnerAndPurpose(t *testing.T) {
	p, m := platformFixture(t)
	envelope := map[string]any{"purpose": "account_desk_intake/v1", "owner": 71, "account_key": "fixture@example.invalid", "password": "fixture-password", "second_factor": "fixture-factor", "mailbox_url": "https://never-fetch.invalid/private"}
	for _, tc := range []struct {
		purpose string
		owner   int
		key     string
		valid   bool
	}{
		{"account_desk_intake/v1", 71, "fixture@example.invalid", true}, {"oauth", 71, "fixture@example.invalid", false}, {"account_desk_intake/v1", 72, "fixture@example.invalid", false}, {"account_desk_intake/v1", 71, "other@example.invalid", false},
	} {
		envelope["purpose"], envelope["owner"], envelope["account_key"] = tc.purpose, tc.owner, tc.key
		raw, _ := json.Marshal(envelope)
		sealed, err := p.enc.Encrypt(string(raw))
		require.NoError(t, err)
		m.ExpectQuery(`^SELECT account,account_key,sealed_material`).WithArgs(int64(71), int64(2)).WillReturnRows(sqlmock.NewRows([]string{"account", "key", "sealed"}).AddRow("Fixture@example.invalid", "fixture@example.invalid", sealed))
		v, err := p.material(context.Background(), 71, 2)
		if tc.valid {
			require.NoError(t, err)
			require.Equal(t, "fixture-password", v.Password)
			require.Equal(t, "Fixture@example.invalid", v.Email)
		} else {
			require.ErrorIs(t, err, errPlatformMaterial)
		}
	}
	m.ExpectQuery(`^SELECT account,account_key,sealed_material`).WithArgs(int64(71), int64(2)).WillReturnRows(sqlmock.NewRows([]string{"account", "key", "sealed"}).AddRow("Fixture@example.invalid", "fixture@example.invalid", "damaged"))
	_, err := p.material(context.Background(), 71, 2)
	require.ErrorIs(t, err, errPlatformMaterial)
	m.ExpectQuery(`^SELECT account,account_key,sealed_material`).WithArgs(int64(71), int64(9)).WillReturnError(sql.ErrNoRows)
	_, err = p.material(context.Background(), 71, 9)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestPlatformWorkerRejectsRedirectsAndUnknownPaths(t *testing.T) {
	var sink atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { sink.Add(1) }))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 307) }))
	defer source.Close()
	p := &platformWorker{origin: source.URL, token: strings.Repeat("a", 32), http: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	_, err := p.call(context.Background(), "/login", map[string]string{"password": "fixture-secret"})
	require.Error(t, err)
	require.Zero(t, sink.Load())
	_, err = p.call(context.Background(), "/anything", nil)
	require.Error(t, err)
}

func TestPlatformWorkerConfigFailsClosed(t *testing.T) {
	t.Setenv("ACCOUNTDESK_PLATFORM_WORKER_TOKEN", strings.Repeat("a", 32))
	t.Setenv("ACCOUNTDESK_PLATFORM_WORKER_TOKEN_FILE", "")
	for _, url := range []string{"https://worker:8092", "http://worker:80", "http://worker:8092/path", "http://u:p@worker:8092", "http://worker:8092?url=other", "http://worker:8092#x"} {
		t.Setenv("ACCOUNTDESK_PLATFORM_WORKER_URL", url)
		_, err := configuredPlatformWorker()
		require.Error(t, err)
	}
	t.Setenv("ACCOUNTDESK_PLATFORM_WORKER_URL", "")
	w, err := configuredPlatformWorker()
	require.NoError(t, err)
	require.Nil(t, w)
	t.Setenv("ACCOUNTDESK_PLATFORM_WORKER_URL", "http://worker:8092")
	w, err = configuredPlatformWorker()
	require.NoError(t, err)
	require.NotNil(t, w)
	w.http.CloseIdleConnections()
}

func TestPlatformRoutesKeepInteractiveAuthAndOriginalImport(t *testing.T) {
	for _, tc := range []struct {
		me     string
		status int
	}{
		{`{"code":0,"data":{"id":71,"role":"user","status":"active"}}`, 403},
		{`{"code":0,"data":{"id":71,"role":"admin","status":"disabled"}}`, 403}, {goodMe, 503},
	} {
		s, _, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, "GET", r.Method)
			switch r.URL.Path {
			case mePath:
				fmt.Fprint(w, tc.me)
			case deskPath:
				fmt.Fprint(w, goodDesk)
			default:
				t.Fatal("core mutation")
			}
		})
		for _, path := range []string{intakePath, intakePath + "?platform_record_id=2"} {
			method := "GET"
			body := ""
			if path == intakePath {
				method = "POST"
				body = `{"platform_action":"login","intake_id":2}`
			}
			require.Equal(t, tc.status, request(s, method, path, "one", body).Code)
		}
		require.Equal(t, 401, request(s, "POST", intakePath, "", `{"platform_action":"login","intake_id":2}`).Code)
		require.Equal(t, 401, request(s, "POST", intakePath, "one", `{"platform_action":"login","intake_id":2}`, "X-Api-Key", "machine").Code)
		require.Equal(t, 400, request(s, "GET", intakePath+"?platform_record_id=2&page=1", "one", "").Code)
	}
}

func TestPlatformReceiptSealedBeforeDatabaseAndRetainedOnFailure(t *testing.T) {
	p, m := platformFixture(t)
	p.recovery = t.TempDir()
	j := platformJob{Owner: 71, Intake: 2, ID: "session"}
	a := platformIssuance{ID: "attempt", Org: "org-fixture", Name: "named"}
	secret := "sk-admin-" + strings.Repeat("Z", 32)
	// Force database failure. The encrypted emergency file must remain recoverable.
	for n := 0; n < 3; n++ {
		m.ExpectBegin().WillReturnError(errors.New("DB offline"))
	}
	err := p.saveKey(context.Background(), j, a, workerResult{AdminKey: secret, KeyID: "key-fixture"})
	require.Error(t, err)
	file := filepath.Join(p.recovery, "attempt.sealed.json")
	b, err := os.ReadFile(file)
	require.NoError(t, err)
	require.NotContains(t, string(b), secret)
	st, err := os.Stat(file)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0600), st.Mode().Perm())
	var v struct {
		Sealed string `json:"sealed_key"`
	}
	require.NoError(t, json.Unmarshal(b, &v))
	plain, err := p.enc.Decrypt(v.Sealed)
	require.NoError(t, err)
	require.Contains(t, plain, `"purpose":"accountdesk_platform_admin/v1"`)
	require.Contains(t, plain, `"owner":71`)
	require.Contains(t, plain, `"intake_id":2`)
	require.Contains(t, plain, secret)
	// A repeated persistence attempt uses the verified ciphertext without overwriting it.
	for n := 0; n < 3; n++ {
		m.ExpectBegin().WillReturnError(errors.New("still offline"))
	}
	require.Error(t, p.saveKey(context.Background(), j, a, workerResult{AdminKey: secret, KeyID: "key-fixture"}))
	after, e := os.ReadFile(file)
	require.NoError(t, e)
	require.Equal(t, b, after)
	// A same-name recovery file for another key never reaches SQL.
	require.Error(t, p.saveKey(context.Background(), j, a, workerResult{AdminKey: "sk-admin-" + strings.Repeat("Y", 32), KeyID: "key-fixture"}))
}

func TestPlatformSchemaNeverUpdatesLiveJobs(t *testing.T) {
	require.NotContains(t, strings.ToUpper(platformDDL), "UPDATE ")
	require.Contains(t, platformDDL, "PRIMARY KEY(owner_id,intake_id)")
	require.NotContains(t, platformDDL, "REFERENCES users")
	p, m := platformFixture(t)
	m.ExpectQuery(regexp.QuoteMeta(platformReadySQL)).WillReturnRows(sqlmock.NewRows([]string{"ready"}).AddRow(true))
	require.NoError(t, platformSchemaCheck(context.Background(), p.db))
}

func TestCorruptIntakeCannotContactWorkerOrCreateJob(t *testing.T) {
	p, m := platformFixture(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer srv.Close()
	p.worker = &platformWorker{origin: srv.URL, token: strings.Repeat("t", 32), http: srv.Client()}
	expectPlatformExists(m, 71, 2, true)
	noIssuance(m, 71, 2)
	m.ExpectQuery(`^SELECT owner_id`).WithArgs(int64(71), int64(2)).WillReturnError(sql.ErrNoRows)
	m.ExpectQuery(`^SELECT pg_try_advisory_lock`).WithArgs(platformLock).WillReturnRows(sqlmock.NewRows([]string{"ok"}).AddRow(true))
	m.ExpectQuery(`^SELECT owner_id`).WithArgs(int64(71), int64(2)).WillReturnError(sql.ErrNoRows)
	m.ExpectQuery(`^SELECT account,account_key,sealed_material`).WithArgs(int64(71), int64(2)).WillReturnRows(sqlmock.NewRows([]string{"account", "key", "sealed"}).AddRow("fixture@example.invalid", "fixture@example.invalid", "corrupt"))
	m.ExpectExec(`^SELECT pg_advisory_unlock`).WithArgs(platformLock).WillReturnResult(sqlmock.NewResult(0, 1))
	_, err := p.start(context.Background(), 71, "s", credentials{}, platformRequest{Action: "login", Intake: 2})
	require.ErrorIs(t, err, errPlatformMaterial)
	require.Zero(t, calls.Load())
}
