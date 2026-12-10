package main

import (
	"context"
	"database/sql/driver"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const goodMe = `{"code":0,"data":{"id":71,"role":"admin","status":"active","totp_enabled":false}}`
const goodDesk = `{"code":0,"data":{"items":[]}}`
const body = `{"items":[{"account":"Fixture","password":"sample private pw","second_factor":"sample imported factor","mailbox_url":"https://mail.invalid/private"}]}`

func fixture(t *testing.T, up http.HandlerFunc) (*runtimeHTTP, sqlmock.Sqlmock, *httptest.Server) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	server := httptest.NewServer(up)
	t.Cleanup(server.Close)
	client, e := newCore(server.URL, netip.MustParsePrefix("127.0.0.1/32"))
	require.NoError(t, e)
	t.Cleanup(client.http.CloseIdleConnections)
	db, m, e := sqlmock.New()
	require.NoError(t, e)
	t.Cleanup(func() { assert.NoError(t, m.ExpectationsWereMet()); _ = db.Close() })
	store := service.NewEntAccountDeskStore(ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db))))
	return newRuntime(client, service.NewAccountDeskService(store, nil, fixtureCipher(t), nil), func(context.Context) error { return nil }), m, server
}

func fixtureCipher(t *testing.T) service.SecretEncryptor {
	t.Helper()
	var cfg config.Config
	cfg.Totp.EncryptionKey = strings.Repeat("ab", 32)
	enc, e := repository.NewAESEncryptor(&cfg)
	require.NoError(t, e)
	return enc
}
func request(s http.Handler, method, path, token, body string, headers ...string) *httptest.ResponseRecorder {
	return requestBody(s, method, path, token, strings.NewReader(body), headers...)
}
func requestBody(s http.Handler, method, path, token string, body io.Reader, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, body)
	r.RemoteAddr = "127.0.0.1:3333"
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	r.Header.Set("User-Agent", "desk-fixture")
	r.Header.Set("X-Accountdesk-Client-IP", "192.0.2.11")
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

type ciphertext string

func (c *ciphertext) Match(v driver.Value) bool {
	s, ok := v.(string)
	if ok {
		*c = ciphertext(s)
	}
	return ok
}

func TestNonEnrolledAdminCanImportWithoutUpstreamMutation(t *testing.T) {
	var nMe, nDesk atomic.Int32
	var revoked atomic.Bool
	s, m, core := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Empty(t, r.URL.RawQuery)
		assert.Equal(t, "desk-fixture", r.UserAgent())
		assert.Equal(t, "192.0.2.11", r.Header.Get("X-Forwarded-For"))
		assert.Empty(t, r.Header.Get("Cookie"))
		assert.Empty(t, r.Header.Get("X-Role"))
		b, e := io.ReadAll(r.Body)
		assert.NoError(t, e)
		assert.Equal(t, "Bearer one", r.Header.Get("Authorization"))
		switch r.URL.Path {
		case mePath:
			nMe.Add(1)
			assert.Equal(t, "GET", r.Method)
			assert.Empty(t, b)
			if revoked.Load() {
				w.WriteHeader(401)
				return
			}
			fmt.Fprint(w, goodMe)
		case deskPath:
			nDesk.Add(1)
			assert.Equal(t, "GET", r.Method)
			assert.Empty(t, b)
			fmt.Fprint(w, goodDesk)
		default:
			t.Errorf("unexpected outbound route %q", r.URL.Path)
			w.WriteHeader(404)
		}
	})
	m.ExpectBegin()
	m.ExpectQuery(`^SELECT COUNT\(\*\) FROM account_desk_intake WHERE owner_id=\$1$`).WithArgs(int64(71)).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
	m.ExpectCommit()
	w := request(s, "GET", intakePath+"?page=1&page_size=25&timezone=Asia/Shanghai", "one", "", "X-Role", "super_admin", "Cookie", "ignored", "X-Forwarded-For", "192.0.2.222")
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"code":0,"message":"success","data":{"items":[],"total":0}}`, w.Body.String())
	var sealed ciphertext
	m.ExpectBegin()
	m.ExpectExec(`^INSERT INTO account_desk_intake .* ON CONFLICT \(owner_id,account_key\) DO NOTHING$`).WithArgs(int64(71), "Fixture", "fixture", "", true, &sealed).WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectCommit()
	w = request(s, "POST", intakePath, "one", body)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"code":0,"message":"success","data":{"inserted":1,"skipped":0}}`, w.Body.String())
	plain, err := fixtureCipher(t).Decrypt(string(sealed))
	require.NoError(t, err)
	require.JSONEq(t, `{"purpose":"account_desk_intake/v1","owner":71,"account_key":"fixture","password":"sample private pw","second_factor":"sample imported factor","mailbox_url":"https://mail.invalid/private"}`, plain)
	revoked.Store(true)
	require.Equal(t, 401, request(s, "POST", intakePath, "one", body).Code)
	require.EqualValues(t, 3, nMe.Load())
	require.EqualValues(t, 2, nDesk.Load())
	core.Close()
	require.Equal(t, 503, request(s, "POST", intakePath, "one", body).Code)
}

func TestCoreFailuresDenyIntakeWrite(t *testing.T) {
	cases := []struct {
		name, path, reply string
		status, want      int
		reason            string
	}{
		{"user", mePath, `{"code":0,"data":{"id":71,"role":"user","status":"active"}}`, 200, 403, "FORBIDDEN"},
		{"no code", mePath, `{"data":{"id":71,"role":"admin","status":"active"}}`, 200, 503, "CORE_UNAVAILABLE"},
		{"denied token", mePath, `{}`, 401, 401, "UNAUTHORIZED"},
		{"desk compliance", deskPath, `{"code":403}`, 403, 403, "FORBIDDEN"},
		{"desk malformed", deskPath, `{"code":0,"data":{}}`, 200, 503, "CORE_UNAVAILABLE"},
		{"redirect", deskPath, ``, 307, 503, "CORE_UNAVAILABLE"},
		{"oversize", deskPath, strings.Repeat("x", coreBodyLimit+1), 200, 503, "CORE_UNAVAILABLE"},
		{"disabled admin", mePath, `{"code":0,"data":{"id":71,"role":"admin","status":"disabled"}}`, 200, 403, "FORBIDDEN"},
		{"missing owner", mePath, `{"code":0,"data":{"role":"admin","status":"active"}}`, 200, 403, "FORBIDDEN"},
		{"scoped token", deskPath, `{"code":403,"reason":"FORBIDDEN"}`, 403, 403, "FORBIDDEN"},
		{"desk nonzero code", deskPath, `{"code":403,"data":{"items":[]}}`, 200, 503, "CORE_UNAVAILABLE"},
		{"desk throttled", deskPath, ``, 429, 429, "RATE_LIMITED"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "GET", r.Method)
				if r.URL.Path == tc.path {
					if tc.status == 307 {
						w.Header().Set("Location", "/unexpected")
					}
					w.WriteHeader(tc.status)
					fmt.Fprint(w, tc.reply)
					return
				}
				switch r.URL.Path {
				case mePath:
					fmt.Fprint(w, goodMe)
				case deskPath:
					fmt.Fprint(w, goodDesk)
				default:
					t.Error("unexpected upstream call")
					w.WriteHeader(500)
				}
			})
			w := request(s, "POST", intakePath, "unsigned.fake.admin", body, "X-Role", "super_admin")
			require.Equal(t, tc.want, w.Code)
			require.Contains(t, w.Body.String(), tc.reason)
			require.NotContains(t, w.Body.String(), "sample private pw")
		})
	}
}

type unreadBody struct{ t *testing.T }

func (b unreadBody) Read([]byte) (int, error) {
	b.t.Error("retired route read the request body")
	return 0, io.EOF
}

func TestExactRoutesAndRetiredStep(t *testing.T) {
	var calls atomic.Int32
	s, _, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "GET", r.Method)
		data, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Empty(t, data)
		switch r.URL.Path {
		case mePath:
			fmt.Fprint(w, goodMe)
		case deskPath:
			fmt.Fprint(w, goodDesk)
		default:
			t.Error("unexpected upstream write")
			w.WriteHeader(500)
		}
	})
	for _, p := range []string{deskPath, intakePath + "/", deskPath + "/1/publish", deskPath + "/oauth/start", deskPath + "/%69ntake"} {
		require.Equal(t, 404, request(s, "POST", p, "one", body).Code)
	}
	require.Equal(t, 401, request(s, "POST", intakePath, "", body).Code)
	require.Equal(t, 401, requestBody(s, "POST", stepPath, "", unreadBody{t}).Code)
	for _, method := range []string{"GET", "POST"} {
		require.Equal(t, 401, request(s, method, intakePath, "one", "", "X-Api-Key", "machine").Code)
	}
	for _, p := range []string{intakePath + "?role=admin", intakePath + "?", stepPath + "?code=123456"} {
		require.Equal(t, 400, request(s, "POST", p, "one", body).Code)
	}
	for _, query := range []string{"timezone=Etc%2FUTC&timezone=Asia%2FShanghai", "timezone=" + strings.Repeat("a", 65), "timezone=UTC&role=admin", "page=%zz", "page=1;role=admin"} {
		require.Equal(t, 400, request(s, "GET", intakePath+"?"+query, "one", "").Code)
	}
	require.Equal(t, 405, request(s, "GET", stepPath, "one", "").Code)
	require.Zero(t, calls.Load())
	now := time.Unix(1000, 0)
	s.now = func() time.Time { return now }
	for i := 0; i < 12; i++ {
		w := requestBody(s, "POST", stepPath, "one", unreadBody{t})
		require.Equal(t, http.StatusGone, w.Code)
		require.JSONEq(t, `{"code":"GONE","reason":"GONE","message":"GONE"}`, w.Body.String())
	}
	require.Equal(t, 429, requestBody(s, "POST", stepPath, "one", unreadBody{t}).Code)
	require.Equal(t, 200, request(s, "GET", "/healthz", "", "").Code)
	require.Equal(t, 200, request(s, "GET", "/readyz", "", "").Code)
	require.EqualValues(t, 26, calls.Load())
}
