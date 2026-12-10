package service

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/stretchr/testify/require"
)

func intakeFixture(t *testing.T) (*AccountDeskService, sqlmock.Sqlmock, deskTestVault) {
	t.Helper()
	db, m, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	t.Cleanup(func() { defer db.Close(); require.NoError(t, m.ExpectationsWereMet()) })
	v := deskTestVault{}
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	return NewAccountDeskService(NewEntAccountDeskStore(client), nil, v, nil), m, v
}

const intakeInsertPrefix = `INSERT INTO account_desk_intake (owner_id,account,account_key,note,has_mailbox,sealed_material) VALUES `
const intakeNoUpdate = ` ON CONFLICT (owner_id,account_key) DO NOTHING`

func TestAccountDeskIntakeAtomicInsertDeduplicatesAndSeals(t *testing.T) {
	svc, m, v := intakeFixture(t)
	rows := []AccountDeskIntakeItem{
		{Account: "  Example One  ", Password: "   synthetic password  ", SecondFactor: "  physical recovery card  ", MailboxURL: "https://box.invalid/private?a=synthetic#fragment", Note: "public note"},
		{Account: "EXAMPLE ONE", Password: "discarded password", SecondFactor: "discarded factor", Note: "discarded note"},
		{Account: "Existing", Password: "existing password", SecondFactor: "existing factor", Note: "ignored on conflict"},
	}
	// The complete statement and every argument are matched. Only the opaque handle may reach SQL;
	// the second unique row simulates a concurrent or pre-existing database conflict.
	m.ExpectBegin()
	m.ExpectExec(intakeInsertPrefix+`($1,$2,$3,$4,$5,$6),($1,$7,$8,$9,$10,$11)`+intakeNoUpdate).
		WithArgs(int64(7), "Example One", "example one", "public note", true, "sealed-A", "Existing", "existing", "ignored on conflict", false, "sealed-B").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectCommit()
	got, err := svc.ImportIntake(context.Background(), 7, rows)
	require.NoError(t, err)
	require.Equal(t, &AccountDeskIntakeResult{Inserted: 1, Skipped: 2}, got)
	require.Len(t, v, 2)
	require.JSONEq(t, `{"purpose":"account_desk_intake/v1","owner":7,"account_key":"example one","password":"   synthetic password  ","second_factor":"  physical recovery card  ","mailbox_url":"https://box.invalid/private?a=synthetic#fragment"}`, v["sealed-A"])
	encoded, err := json.Marshal(got)
	require.NoError(t, err)
	require.JSONEq(t, `{"inserted":1,"skipped":2}`, string(encoded))
	m.ExpectBegin()
	m.ExpectExec(intakeInsertPrefix+`($1,$2,$3,$4,$5,$6)`+intakeNoUpdate).WithArgs(int64(8), "Example One", "example one", "public note", true, "sealed-C").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectCommit()
	got, err = svc.ImportIntake(context.Background(), 8, rows[:1])
	require.NoError(t, err)
	require.Equal(t, 1, got.Inserted)
}

func TestAccountDeskIntakeValidationBeforeEncryptionOrSQL(t *testing.T) {
	cases := []struct {
		field string
		set   func(*AccountDeskIntakeItem)
	}{
		{"account", func(r *AccountDeskIntakeItem) { r.Account = "   " }},
		{"password", func(r *AccountDeskIntakeItem) { r.Password = "" }},
		{"second_factor", func(r *AccountDeskIntakeItem) { r.SecondFactor = "" }},
		{"note", func(r *AccountDeskIntakeItem) { r.Note = "abc\x00xyz" }},
	}
	for _, s := range []string{"http://not-https.invalid/secret", "https://user:password@box.invalid", "//box.invalid/private", "https:///missing-host", "https://:443/", "https:opaque", "https://host.invalid/a b", " https://box.invalid/"} {
		cases = append(cases, struct {
			field string
			set   func(*AccountDeskIntakeItem)
		}{"mailbox_url", func(r *AccountDeskIntakeItem) { r.MailboxURL = s }})
	}
	svc, _, v := intakeFixture(t)
	first := AccountDeskIntakeItem{Account: "fixture", Password: "fixture-password", SecondFactor: "fixture-recovery"}
	for _, tc := range cases {
		second := first // a duplicate must also be validated
		tc.set(&second)
		result, err := svc.ImportIntake(context.Background(), 1, []AccountDeskIntakeItem{first, second})
		require.Nil(t, result)
		require.ErrorContains(t, err, "Invalid items[1]."+tc.field)
		require.NotContains(t, err.Error(), "fixture")
		require.Empty(t, v)
	}
	for _, rows := range [][]AccountDeskIntakeItem{nil, make([]AccountDeskIntakeItem, 101)} {
		r, e := svc.ImportIntake(context.Background(), 1, rows)
		require.Error(t, e)
		require.Nil(t, r)
	}
	require.Empty(t, v)
}

// Return adversarial dependency failures on the second row. No SQL expectations
// are registered: sealing must complete for the entire batch before a write.
type intakeFailingVault struct {
	SecretEncryptor
	calls int
	mode  string
}

func (v *intakeFailingVault) Encrypt(plain string) (string, error) {
	v.calls++
	if v.calls == 1 {
		return "sealed-first", nil
	}
	switch v.mode {
	case "plaintext":
		return plain, nil
	case "empty":
		return "", nil
	default:
		return "", errors.New(plain)
	}
}

func TestAccountDeskIntakeEncryptionFailureRejectsEntireBatch(t *testing.T) {
	for _, mode := range []string{"error", "plaintext", "empty"} {
		t.Run(mode, func(t *testing.T) {
			svc, _, _ := intakeFixture(t)
			vault := &intakeFailingVault{mode: mode}
			svc.enc = vault
			rows := []AccountDeskIntakeItem{{Account: "First", Password: "first fixture secret", SecondFactor: "x"}, {Account: "Second", Password: "second fixture secret", SecondFactor: "y"}}
			result, err := svc.ImportIntake(context.Background(), 7, rows)
			require.Equal(t, 2, vault.calls)
			require.ErrorIs(t, err, deskUnavailable)
			require.Nil(t, result)
			require.NotContains(t, err.Error(), "fixture secret")
		})
	}
}

func TestAccountDeskIntakeSQLFailureRollsBackAndScrubs(t *testing.T) {
	svc, m, _ := intakeFixture(t)
	m.ExpectBegin()
	m.ExpectExec(intakeInsertPrefix + `($1,$2,$3,$4,$5,$6),($1,$7,$8,$9,$10,$11)` + intakeNoUpdate).WillReturnError(errors.New("synthetic database details"))
	m.ExpectRollback()
	r, e := svc.ImportIntake(context.Background(), 1, []AccountDeskIntakeItem{{Account: "B", Password: " b ", SecondFactor: "x"}, {Account: "A", Password: " a ", SecondFactor: "y"}})
	require.ErrorIs(t, e, deskUnavailable)
	require.Nil(t, r)
	require.NotContains(t, e.Error(), "synthetic database details")
}

func TestAccountDeskIntakeListReadsOnlyPublicFields(t *testing.T) {
	svc, m, _ := intakeFixture(t)
	svc.enc = nil // listing never decrypts or depends on the OAuth/account subsystems
	utc := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ owner, total, page int }{{7, 9, 2}, {8, 0, 1}, {7, 9, 100}} {
		m.ExpectBegin()
		m.ExpectQuery(`SELECT COUNT(*) FROM account_desk_intake WHERE owner_id=$1`).WithArgs(tc.owner).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(tc.total))
		populated := tc.total > (tc.page-1)*2
		if populated {
			m.ExpectQuery(intakeListSQL).WithArgs(tc.owner, 2, (tc.page-1)*2).WillReturnRows(sqlmock.NewRows([]string{"id", "account", "note", "has_mailbox", "created_at", "oauth_row_id", "admin_note", "recharge_cards", "stock_status", "cost_cents", "revenue_cents", "quota_5h_percent", "quota_7d_percent", "quota_checked_at", "admin_key_count", "project_key_count"}).AddRow(10, "Example One", "public note", true, utc, nil, "", nil, "in_stock", nil, nil, nil, nil, nil, 0, 0))
		}
		m.ExpectCommit()
		r, e := svc.ListIntake(context.Background(), int64(tc.owner), tc.page, 2)
		require.NoError(t, e)
		require.EqualValues(t, tc.total, r.Total)
		require.NotNil(t, r.Items)
		if populated {
			b, e := json.Marshal(r.Items)
			require.NoError(t, e)
			require.JSONEq(t, `[{"id":10,"account":"Example One","note":"public note","has_mailbox":true,"created_at":"2026-01-01T00:00:00Z","admin_note":"","recharge_cards":null,"stock_status":"in_stock","cost_cents":null,"revenue_cents":null,"quota_5h_percent":null,"quota_7d_percent":null,"quota_checked_at":null,"admin_key_count":0,"project_key_count":0}]`, string(b))
		} else {
			require.Empty(t, r.Items)
		}
	}
	for _, p := range [][2]int{{0, 25}, {1, 0}, {1, 101}, {math.MaxInt, 100}} {
		result, err := svc.ListIntake(context.Background(), 7, p[0], p[1])
		require.Nil(t, result)
		require.Error(t, err)
	}
}
