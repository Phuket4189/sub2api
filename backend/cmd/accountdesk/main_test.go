package main

import (
	"context"
	"fmt"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestOnlyNewPrivateDBIsMigrated(t *testing.T) {
	p := "../../../deploy/accountdesk/desk-schema.sql"
	ddl, e := os.ReadFile(p)
	require.NoError(t, e)
	require.NotContains(t, strings.ToUpper(string(ddl)), "REFERENCES")
	require.Contains(t, string(ddl), "current_database() <> 'accountdesk'")
	require.Contains(t, string(ddl), "owner_id BIGINT NOT NULL CHECK (owner_id > 0)")
	for _, tc := range []struct {
		name    string
		marker  bool
		version int
	}{{"new private store", false, 1}, {"repeated v1 skips DDL", true, 1}, {"unknown version rolls back", true, 2}} {
		t.Run(tc.name, func(t *testing.T) {
			db, m, e := sqlmock.New()
			require.NoError(t, e)
			defer db.Close()
			m.ExpectBegin()
			m.ExpectExec(`^SELECT pg_advisory_xact_lock`).WillReturnResult(sqlmock.NewResult(0, 0))
			m.ExpectQuery(`^SELECT to_regclass`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(tc.marker))
			if !tc.marker {
				m.ExpectExec(`CREATE TABLE public.account_desk_intake`).WillReturnResult(sqlmock.NewResult(0, 0))
			}
			m.ExpectQuery(`^SELECT version FROM public.accountdesk_schema_version`).WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(tc.version))
			if tc.version == 1 {
				m.ExpectQuery(`^SELECT NOT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"empty"}).AddRow(true))
				m.ExpectQuery(`FROM pg_attribute`).WillReturnRows(sqlmock.NewRows([]string{"ready"}).AddRow(tc.marker))
				if !tc.marker {
					m.ExpectExec(`^ALTER TABLE public.account_desk_intake`).WillReturnResult(sqlmock.NewResult(0, 0))
				}
				m.ExpectExec(`^CREATE TABLE IF NOT EXISTS public.accountdesk_platform_jobs`).WillReturnResult(sqlmock.NewResult(0, 0))
				m.ExpectExec(`CREATE TABLE IF NOT EXISTS public.accountdesk_operation_events`).WillReturnResult(sqlmock.NewResult(0, 0))
				m.ExpectCommit()
			} else {
				m.ExpectRollback()
			}
			err := migrate(context.Background(), db, p)
			if tc.version == 1 {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			require.NoError(t, m.ExpectationsWereMet())
		})
	}
	db, m, e := sqlmock.New()
	require.NoError(t, e)
	defer db.Close()
	m.ExpectQuery(`^SELECT version`).WillReturnError(fmt.Errorf("sensitive DB detail"))
	err := schemaCheck(context.Background(), db)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "sensitive")
	require.NoError(t, m.ExpectationsWereMet())
}

func TestConfigurationIsExplicitAndPrivate(t *testing.T) {
	const env = "ACCOUNTDESK_ENCRYPTION_KEY"
	path := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(path, []byte(strings.Repeat("a", 64)+"\n"), 0600))
	t.Setenv(env, "")
	t.Setenv(env+"_FILE", path)
	v, e := secret(env)
	require.NoError(t, e)
	require.Equal(t, 64, len(v))
	t.Setenv(env, "second")
	_, e = secret(env)
	require.Error(t, e)
	t.Setenv("ACCOUNTDESK_LISTEN", "")
	v, e = listenAddr()
	require.NoError(t, e)
	require.Equal(t, "127.0.0.1:8091", v)
	t.Setenv("ACCOUNTDESK_LISTEN", "0.0.0.0:8091")
	t.Setenv("ACCOUNTDESK_CONTAINER", "")
	_, e = listenAddr()
	require.Error(t, e)
	t.Setenv("ACCOUNTDESK_CONTAINER", "1")
	v, e = listenAddr()
	require.NoError(t, e)
	require.Equal(t, "0.0.0.0:8091", v)
	for _, dsn := range []string{"host=core", "postgres://user:pass@core/sub2api", "postgres://u:p@private/accountdesk?host=other", "postgres://private/accountdesk", "postgres://u:p@private/accountdesk?options=command"} {
		_, e = openPrivate(dsn)
		require.Error(t, e)
	}
	for _, origin := range []string{"http://user:pass@private:8080", "http://private/other", "//private", "http://private?other=true", "ftp://private", "http://private#host"} {
		_, e = coreOrigin(origin)
		require.Error(t, e)
	}
	// Literal TEST-NET addresses fail validation before any connect or DNS traffic.
	_, e = (privateDialer{}).DialContext(context.Background(), "tcp", "192.0.2.9:99")
	require.ErrorIs(t, e, errConfig)
	_, e = (privateDialer{}).DialContext(context.Background(), "unix", "/var/run/docker.sock")
	require.ErrorIs(t, e, errConfig)
	c := coreClient{trusted: netip.MustParsePrefix("127.0.0.1/32")}
	r := httptest.NewRequest("GET", intakePath, nil)
	r.Header.Set("Authorization", "Bearer session")
	r.RemoteAddr = "127.0.0.1:42"
	_, ok := c.credentials(r)
	require.False(t, ok)
	r.Header.Set("X-Accountdesk-Client-IP", "192.0.2.5")
	a, ok := c.credentials(r)
	require.True(t, ok)
	require.Equal(t, "192.0.2.5", a.ip)
	r.RemoteAddr = "192.0.2.22:42"
	a, ok = c.credentials(r)
	require.True(t, ok)
	require.Equal(t, "192.0.2.22", a.ip)
	r.Header.Add("Authorization", "Bearer second")
	_, ok = c.credentials(r)
	require.False(t, ok)
}
func TestRateWindowBounds(t *testing.T) {
	now := time.Unix(1000, 0)
	var b window
	for i := 0; i < 12; i++ {
		require.True(t, b.allow(now, 12))
	}
	require.False(t, b.allow(now, 12))
	require.True(t, b.allow(now.Add(time.Minute), 12))
}
