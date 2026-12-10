package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

type reserveArgument struct{ seen *atomic.Bool }

func (a reserveArgument) Match(v driver.Value) bool {
	s, ok := v.(string)
	if ok && len(s) == 48 {
		a.seen.Store(true)
		return true
	}
	return false
}

type sealedArgument struct {
	p      *platformManager
	t      *testing.T
	secret string
}

func (a sealedArgument) Match(v driver.Value) bool {
	s, ok := v.(string)
	if !ok || strings.Contains(s, a.secret) {
		return false
	}
	plain, e := a.p.enc.Decrypt(s)
	return e == nil && strings.Contains(plain, a.secret) && strings.Contains(plain, `"purpose":"accountdesk_platform_admin/v1"`) && strings.Contains(plain, `"intake_id":2`)
}

func TestCreateReservesBeforeWorkerAndStoresEncryptedReceipt(t *testing.T) {
	p, m := platformFixture(t)
	m.MatchExpectationsInOrder(false)
	p.recovery = t.TempDir()
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "GET", r.Method)
		if r.URL.Path == mePath {
			fmt.Fprint(w, goodMe)
		} else {
			require.Equal(t, deskPath, r.URL.Path)
			fmt.Fprint(w, goodDesk)
		}
	}))
	defer core.Close()
	var err error
	p.core, err = newCore(core.URL, netip.MustParsePrefix("127.0.0.1/32"))
	require.NoError(t, err)
	j := platformJob{Owner: 71, Intake: 2, ID: "job-fixture", Session: "session", Instance: p.instance, Status: "ready", Org: "org-fixture", Role: "owner", Expires: time.Now().Add(time.Minute)}
	secret := "sk-admin-" + strings.Repeat("K", 32)
	var reserved, called atomic.Bool
	ack := make(chan struct{})
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer "+strings.Repeat("t", 32), r.Header.Get("Authorization"))
		require.Equal(t, "POST", r.Method)
		var body map[string]string
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, j.ID, body["session_id"])
		switch r.URL.Path {
		case "/create-key":
			require.True(t, reserved.Load())
			require.False(t, called.Swap(true))
			require.Len(t, body["issuance_id"], 48)
			require.Equal(t, "org-fixture", body["organization_id"])
			require.Equal(t, "fixture@example.invalid", body["email"])
			_ = json.NewEncoder(w).Encode(workerResult{Status: "created", Email: "fixture@example.invalid", OrganizationID: j.Org, OrganizationRole: "owner", KeyID: "key-fixture", AdminKey: secret})
		case "/ack":
			close(ack)
			fmt.Fprint(w, `{"status":"failed","code":"ACKNOWLEDGED"}`)
		default:
			t.Error("unexpected worker endpoint")
			w.WriteHeader(500)
		}
	}))
	defer worker.Close()
	p.worker = &platformWorker{origin: worker.URL, token: strings.Repeat("t", 32), http: worker.Client()}
	for i := 0; i < 2; i++ {
		expectPlatformExists(m, 71, 2, true)
	}
	noIssuance(m, 71, 2)
	m.ExpectQuery(`^SELECT issuance_id`).WithArgs(int64(71), int64(2)).WillReturnRows(sqlmock.NewRows([]string{"id", "job", "org", "name", "state"}).AddRow("reserved", j.ID, j.Org, "test key", "reserved"))
	for i := 0; i < 3; i++ {
		m.ExpectQuery(`^SELECT owner_id`).WithArgs(int64(71), int64(2)).WillReturnRows(jobRows(j))
	}
	running := j
	running.Status = "creating_admin_key"
	m.ExpectQuery(`^SELECT owner_id`).WithArgs(int64(71), int64(2)).WillReturnRows(jobRows(running))
	m.ExpectQuery(`^SELECT pg_try_advisory_lock`).WithArgs(platformLock).WillReturnRows(sqlmock.NewRows([]string{"ok"}).AddRow(true))
	payload, _ := json.Marshal(map[string]any{"purpose": "account_desk_intake/v1", "owner": 71, "account_key": "fixture@example.invalid", "password": "pw", "second_factor": "factor"})
	cipher, err := p.enc.Encrypt(string(payload))
	require.NoError(t, err)
	m.ExpectQuery(`^SELECT account,account_key,sealed_material`).WithArgs(int64(71), int64(2)).WillReturnRows(sqlmock.NewRows([]string{"account", "key", "sealed"}).AddRow("fixture@example.invalid", "fixture@example.invalid", cipher))
	m.ExpectBegin()
	m.ExpectExec(`^INSERT INTO public.accountdesk_platform_issuance`).WithArgs(int64(71), int64(2), reserveArgument{&reserved}, j.ID, j.Org, "test key").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectExec(`^UPDATE public.accountdesk_platform_jobs SET status='creating_admin_key'`).WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectCommit()
	m.ExpectBegin()
	m.ExpectExec(`^UPDATE public.accountdesk_platform_issuance SET state='saved'`).WithArgs(int64(71), int64(2), sqlmock.AnyArg(), sealedArgument{p, t, secret}, sqlmock.AnyArg(), "key-fixture").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectExec(`^UPDATE public.account_desk_intake SET admin_key_count=1`).WithArgs(int64(71), int64(2)).WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectExec(`^UPDATE public.accountdesk_platform_jobs SET status='completed'`).WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectCommit()
	m.ExpectExec(`^SELECT pg_advisory_unlock`).WithArgs(platformLock).WillReturnResult(sqlmock.NewResult(0, 1))
	_, err = p.start(context.Background(), 71, j.Session, credentials{bearer: "actor", ip: "192.0.2.11", agent: "fixture"}, platformRequest{Action: "create_admin_key", Intake: 2, Org: j.Org, Name: "test key"})
	require.NoError(t, err)
	select {
	case <-ack:
	case <-time.After(3 * time.Second):
		t.Fatal("creation did not finish")
	}
	require.Eventually(t, func() bool { p.mu.Lock(); defer p.mu.Unlock(); return len(p.active) == 0 }, time.Second, 10*time.Millisecond)
	require.True(t, called.Load())
}

func TestNewJWTCanReadTerminalJobButCannotTakeActiveSession(t *testing.T) {
	p, m := platformFixture(t)
	for _, tc := range []struct {
		status   string
		expired  bool
		conflict bool
	}{{"failed", false, false}, {"cancelled", false, false}, {"ready", true, false}, {"ready", false, true}} {
		expires := time.Now().Add(time.Minute)
		if tc.expired {
			expires = time.Now().Add(-time.Minute)
		}
		expectPlatformExists(m, 71, 2, true)
		noIssuance(m, 71, 2)
		m.ExpectQuery(`^SELECT owner_id`).WithArgs(int64(71), int64(2)).WillReturnRows(jobRows(platformJob{Owner: 71, Intake: 2, ID: "old", Session: "old-jwt", Instance: p.instance, Status: tc.status, Expires: expires, Org: "org-private"}))
		v, err := p.status(context.Background(), 71, 2, "new-jwt")
		if tc.conflict {
			require.ErrorIs(t, err, errPlatformSession)
		} else {
			require.NoError(t, err)
			require.Equal(t, "SESSION_EXPIRED", v.Message)
			require.Empty(t, v.OrganizationID)
			require.Empty(t, v.JobID)
		}
	}
}

func TestIssuancePendingAcrossActorRefreshRemainsUnknown(t *testing.T) {
	p, m := platformFixture(t)
	expectPlatformExists(m, 71, 2, true)
	m.ExpectQuery(`^SELECT issuance_id`).WithArgs(int64(71), int64(2)).WillReturnRows(sqlmock.NewRows([]string{"id", "job", "org", "name", "state"}).AddRow("a", "old", "org-private", "name", "reserved"))
	m.ExpectQuery(`^SELECT owner_id`).WithArgs(int64(71), int64(2)).WillReturnRows(jobRows(platformJob{Owner: 71, Intake: 2, ID: "old", Session: "old-jwt", Status: "creating_admin_key", Expires: time.Now().Add(time.Minute)}))
	v, err := p.status(context.Background(), 71, 2, "fresh-jwt")
	require.NoError(t, err)
	require.Equal(t, "outcome_unknown", v.Status)
	require.False(t, v.CanCreate)
	require.Empty(t, v.OrganizationID)
}

func TestUnknownIssuanceBlocksWorkerEvenAfterRestart(t *testing.T) {
	p, m := platformFixture(t)
	expectPlatformExists(m, 71, 2, true)
	m.ExpectQuery(`^SELECT issuance_id`).WithArgs(int64(71), int64(2)).WillReturnRows(sqlmock.NewRows([]string{"id", "job", "org", "name", "state"}).AddRow("a", "old", "org-private", "name", "outcome_unknown"))
	m.ExpectQuery(`^SELECT owner_id`).WithArgs(int64(71), int64(2)).WillReturnError(sql.ErrNoRows)
	_, err := p.start(context.Background(), 71, "fresh-jwt", credentials{}, platformRequest{Action: "login", Intake: 2})
	require.ErrorIs(t, err, errPlatformUnknown)
}
