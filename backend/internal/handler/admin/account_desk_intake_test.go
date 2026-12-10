package admin

import (
	"database/sql/driver"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func intakeRequest(h *AccountDeskHandler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(method, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("auth_method", "jwt")
	c.Set(string(middleware.ContextKeyUserRole), "admin")
	c.Set(middleware.ContextKeySessionID, "test-session")
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 17})
	if method == "POST" {
		h.ImportIntake(c)
	} else {
		h.ListIntake(c)
	}
	return w
}

func TestAccountDeskIntakeStrictHTTP(t *testing.T) {
	const valid = `{"items":[{"account":"demo","password":"synthetic-password","second_factor":"test factor"}]}`
	const unknown = `synthetic-private-unknown`
	tests := []struct {
		body    string
		status  int
		message string
	}{
		{`{"items":null}`, 400, "Invalid intake request"},
		{`{"items":{}}`, 400, "Invalid intake request"},
		{`{"items":[null]}`, 400, "Invalid items[0]"},
		{`{"Items":[]}`, 400, "Invalid intake request"},
		{`{"items":[],"items":[]}`, 400, "Invalid intake request"},
		{`{"items":[{"account":"demo","Password":"` + unknown + `"}]}`, 400, "Invalid field in items[0]"},
		{`{"items":[{"account":"demo","` + unknown + `":"x"}]}`, 400, "Invalid field in items[0]"},
		{`{"items":[{"account":"demo","password":"x","password":"` + unknown + `"}]}`, 400, "Invalid field in items[0]"},
		{`{"items":[{"account":"demo","note":null}]}`, 400, "Invalid items[0].note"},
		{`{"items":[{"account":"demo","password":42}]}`, 400, "Invalid items[0].password"},
		{`{"items":[{"account":"demo","password":"` + unknown + `","second_factor":""}]}`, 400, "Invalid items[0].second_factor"},
		{`{"items":[{"account":"demo","password":"ok","second_factor":"free text","mailbox_url":"https://` + unknown + `@mail.invalid/"}]}`, 400, "Invalid items[0].mailbox_url"},
		{valid + ` {}`, 400, "Invalid intake request"},
		{strings.Replace(valid, "test factor", `\ud800`, 1), 400, "Invalid intake request"},
		{strings.Replace(valid, "test factor", string([]byte{0xff}), 1), 400, "Invalid intake request"},
		{`{"items":[` + strings.Repeat(`{},`, 100) + `{}]}`, 400, "Expected 1 to 100 items"},
		{valid + strings.Repeat(" ", intakeBodyLimit-len(valid)+1), 413, "Intake request exceeds 1 MiB"},
	}
	for _, tc := range tests {
		w := intakeRequest(NewAccountDeskHandler(nil), "POST", "/intake", tc.body)
		require.Equal(t, tc.status, w.Code)
		require.Contains(t, w.Body.String(), tc.message)
		require.NotContains(t, w.Body.String(), unknown)
		require.NotContains(t, w.Body.String(), "synthetic-password")
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	}
	for _, q := range []string{"?page=bad-private-data", "?page_size=101", "?page=0", "?page=999999999999999999999999"} {
		w := intakeRequest(NewAccountDeskHandler(nil), "GET", "/intake"+q, "")
		require.Equal(t, 400, w.Code)
		require.NotContains(t, w.Body.String(), "bad-private-data")
	}
	items, e := decodeIntake([]byte(strings.Replace(valid, "test factor", `\ud83e\uddea\\ud800`, 1)))
	require.NoError(t, e)
	require.Equal(t, "\U0001F9EA\\ud800", items[0].SecondFactor)
}

type intakeCipherFixture struct{ enc service.SecretEncryptor }

func (m intakeCipherFixture) Match(value driver.Value) bool {
	cipher, ok := value.(string)
	if !ok {
		return false
	}
	for _, secret := range []string{"synthetic-password", "physical recovery fixture", "mail.invalid", "synthetic-query"} {
		if strings.Contains(cipher, secret) {
			return false
		}
	}
	raw, e := m.enc.Decrypt(cipher)
	if e != nil {
		return false
	}
	var d struct {
		Purpose  string
		Owner    int64
		Key      string `json:"account_key"`
		Password string
		Factor   string `json:"second_factor"`
		Mailbox  string `json:"mailbox_url"`
	}
	return json.Unmarshal([]byte(raw), &d) == nil && d.Purpose == "account_desk_intake/v1" && d.Owner == 17 && d.Key == "demo" && d.Password == " synthetic-password " && d.Factor == "physical recovery fixture" && d.Mailbox == "https://mail.invalid/path?k=synthetic-query"
}

func TestAccountDeskIntakeHTTPOnlyReturnsSummary(t *testing.T) {
	db, m, e := sqlmock.New()
	require.NoError(t, e)
	t.Cleanup(func() { defer db.Close(); require.NoError(t, m.ExpectationsWereMet()) })
	cfg := &config.Config{}
	cfg.Totp.EncryptionKey = strings.Repeat("12", 32)
	enc, e := repository.NewAESEncryptor(cfg)
	require.NoError(t, e)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	h := NewAccountDeskHandler(service.NewAccountDeskService(service.NewEntAccountDeskStore(client), nil, enc, nil))
	const body = `{"items":[{"account":"Demo","password":" synthetic-password ","second_factor":"physical recovery fixture","mailbox_url":"https://mail.invalid/path?k=synthetic-query","note":"fixture note"}]}`
	for _, inserted := range []int{1, 0} {
		m.ExpectBegin()
		m.ExpectExec(`INSERT INTO account_desk_intake .* ON CONFLICT \(owner_id,account_key\) DO NOTHING$`).WithArgs(17, "Demo", "demo", "fixture note", true, intakeCipherFixture{enc}).WillReturnResult(sqlmock.NewResult(0, int64(inserted)))
		m.ExpectCommit()
		w := intakeRequest(h, "POST", "/intake", body+strings.Repeat(" ", intakeBodyLimit-len(body)))
		require.Equal(t, 200, w.Code)
		expected, err := json.Marshal(map[string]any{"code": 0, "message": "success", "data": map[string]int{"inserted": inserted, "skipped": 1 - inserted}})
		require.NoError(t, err)
		require.JSONEq(t, string(expected), w.Body.String())
	}
	m.ExpectBegin()
	m.ExpectQuery(`SELECT COUNT\(\*\) FROM account_desk_intake WHERE owner_id=\$1$`).WithArgs(17).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	m.ExpectQuery(`SELECT id,account,note,has_mailbox,created_at,oauth_row_id,admin_note,recharge_cards,stock_status,cost_cents,revenue_cents,quota_5h_percent,quota_7d_percent,quota_checked_at,admin_key_count,project_key_count FROM account_desk_intake WHERE owner_id=\$1 ORDER BY id DESC NULLS LAST LIMIT \$2 OFFSET \$3$`).WithArgs(17, 25, 0).WillReturnRows(sqlmock.NewRows([]string{"id", "account", "note", "has_mailbox", "created_at", "oauth_row_id", "admin_note", "recharge_cards", "stock_status", "cost_cents", "revenue_cents", "quota_5h_percent", "quota_7d_percent", "quota_checked_at", "admin_key_count", "project_key_count"}).AddRow(9, "Demo", "fixture note", true, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), nil, "", nil, "in_stock", nil, nil, nil, nil, nil, 0, 0))
	m.ExpectCommit()
	w := intakeRequest(h, "GET", "/intake", "")
	require.Equal(t, 200, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.JSONEq(t, `{"code":0,"message":"success","data":{"total":1,"items":[{"id":9,"account":"Demo","note":"fixture note","has_mailbox":true,"created_at":"2026-01-01T00:00:00Z","admin_note":"","recharge_cards":null,"stock_status":"in_stock","cost_cents":null,"revenue_cents":null,"quota_5h_percent":null,"quota_7d_percent":null,"quota_checked_at":null,"admin_key_count":0,"project_key_count":0}]}}`, w.Body.String())
}
