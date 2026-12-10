package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
)

type deskTestOAuth struct {
	OpenAIOAuthClient
	exchanges, refreshes int
	verify               string
	challenge            string
	refreshFail          bool
	email                string
	verified             bool
}

func (f *deskTestOAuth) ExchangeCode(_ context.Context, code, v, redirect, proxy, client string) (*openai.TokenResponse, error) {
	f.exchanges++
	if openai.GenerateCodeChallenge(v) != f.challenge || redirect != openai.DefaultRedirectURI || client != openai.ClientID || proxy != "" || code != "test-code" {
		return nil, errors.New("test failure")
	}
	b, _ := json.Marshal(openai.IDTokenClaims{Email: f.email, EmailVerified: f.verified, Iss: "https://auth.openai.com", Aud: []string{openai.ClientID}, Exp: time.Now().Add(time.Hour).Unix(), OpenAIAuth: &openai.OpenAIAuthClaims{ChatGPTAccountID: "acct", ChatGPTUserID: "user"}})
	return &openai.TokenResponse{AccessToken: "private-access", RefreshToken: "private-refresh", ExpiresIn: 3600, IDToken: "test." + base64.RawURLEncoding.EncodeToString(b) + ".test"}, nil
}
func (f *deskTestOAuth) RefreshTokenWithClientID(_ context.Context, r, proxy, client string) (*openai.TokenResponse, error) {
	f.refreshes++
	if f.refreshFail || r != "private-refresh" || client != openai.ClientID || proxy != "" {
		return nil, errors.New("provider raw secret")
	}
	return &openai.TokenResponse{AccessToken: "rotated", ExpiresIn: 3600}, nil
}

// A synthetic vault with opaque handles; no AEAD key, network or real credentials are needed.
type deskTestVault map[string]string

func (v deskTestVault) Encrypt(p string) (string, error) {
	k := "sealed-" + string(rune('A'+len(v)))
	v[k] = p
	return k, nil
}
func (v deskTestVault) Decrypt(k string) (string, error) {
	p, ok := v[k]
	if !ok {
		return "", errors.New("not found")
	}
	return p, nil
}

type deskTestCreator struct {
	AdminService
	count int
}

func (f *deskTestCreator) CreateAccount(ctx context.Context, i *CreateAccountInput) (*Account, error) {
	tx := dbent.TxFromContext(ctx)
	if tx == nil || !shouldSkipOpenAIPrivacyEnsure(i.Extra) || i.Platform != PlatformOpenAI || i.Type != AccountTypeOAuth || i.Credentials["access_token"] != "private-access" {
		return nil, errors.New("incorrect transaction or grant")
	}
	_, e := tx.Client().ExecContext(ctx, `INSERT INTO accounts /* synthetic creation */`)
	f.count++
	return &Account{ID: 99}, e
}

type deskFixture struct {
	s       *AccountDeskService
	db      sqlmock.Sqlmock
	creator *deskTestCreator
	oauth   *deskTestOAuth
	v       deskTestVault
}

func deskSetup(t *testing.T) *deskFixture {
	t.Helper()
	db, m, e := sqlmock.New()
	require.NoError(t, e)
	t.Cleanup(func() { require.NoError(t, m.ExpectationsWereMet()); db.Close() })
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	c := &deskTestCreator{}
	o := &deskTestOAuth{}
	svc := NewOpenAIOAuthService(nil, o)
	t.Cleanup(svc.Stop)
	v := deskTestVault{}
	s := NewAccountDeskService(NewEntAccountDeskStore(client), svc, v, c)
	return &deskFixture{s, m, c, o, v}
}
func deskTestGrant() *OpenAITokenInfo {
	return &OpenAITokenInfo{AccessToken: "private-access", RefreshToken: "private-refresh", ExpiresAt: time.Now().Add(time.Hour).Unix(), ClientID: openai.ClientID, ChatGPTAccountID: "acct", ChatGPTUserID: "user"}
}
func (f *deskFixture) lock(status, enc string, receipt any, checked any, rev int) {
	f.db.ExpectBegin()
	f.db.ExpectQuery(`SELECT .* FROM account_desk_entries WHERE owner_id=\$1 AND id=\$2 FOR UPDATE`).WithArgs(int64(1), int64(7)).WillReturnRows(sqlmock.NewRows(strings.Split(deskPublicColumns+",identity_hash,ciphertext,revision", ",")).AddRow(7, "demo", status, receipt, checked, "", deskIdentity(deskTestGrant()), enc, rev))
}
func (f *deskFixture) update(status, code string, cipher, receipt any) {
	f.db.ExpectExec(`UPDATE account_desk_entries SET status`).WithArgs(1, 7, status, code, cipher, receipt, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
	f.db.ExpectCommit()
}
func TestAccountDeskConsentIsOwnerSessionBoundAndNeverPublishes(t *testing.T) {
	f := deskSetup(t)
	ctx := context.Background()
	r, e := f.s.Start(ctx, 1, "browser", "demo", 0, "")
	require.NoError(t, e)
	u, e := url.Parse(r.AuthURL)
	require.NoError(t, e)
	q := u.Query()
	state := q.Get("state")
	require.Equal(t, "auth.openai.com", u.Host)
	require.Equal(t, "S256", q.Get("code_challenge_method"))
	f.oauth.challenge = q.Get("code_challenge")
	require.NotEmpty(t, f.oauth.challenge)
	for _, bad := range []struct {
		owner      int64
		sid, state string
	}{{2, "browser", state}, {1, "other", state}, {1, "browser", "bad"}} {
		_, e = f.s.Finish(ctx, bad.owner, bad.sid, r.SessionID, "test-code", bad.state)
		require.ErrorIs(t, e, deskInvalid)
	}
	require.Zero(t, f.oauth.exchanges)
	_, e = f.s.oauth.ExchangeCode(ctx, &OpenAIExchangeCodeInput{SessionID: r.SessionID, Code: "test-code", State: state})
	require.Error(t, e) // isolated from generic endpoint
	f.db.ExpectQuery(`INSERT INTO account_desk_entries`).WithArgs(1, "demo", deskIdentity(deskTestGrant()), "sealed-A").WillReturnRows(sqlmock.NewRows(strings.Split(deskPublicColumns, ",")).AddRow(7, "demo", "staged", nil, nil, ""))
	row, e := f.s.Finish(ctx, 1, "browser", r.SessionID, "test-code", state)
	require.NoError(t, e)
	require.Equal(t, "staged", row.Status)
	require.Nil(t, row.PublishedAccountID)
	require.Zero(t, f.creator.count)
	b, _ := json.Marshal(row)
	require.NotContains(t, string(b), "private")
	require.NotContains(t, string(b), "token")
	_, e = f.s.Finish(ctx, 1, "browser", r.SessionID, "test-code", state)
	require.ErrorIs(t, e, deskInvalid)
	require.Equal(t, 1, f.oauth.exchanges)
}
func TestAccountDeskRosterChecksOfficialEmailBeforeStaging(t *testing.T) {
	for _, tc := range []struct {
		email           string
		verified, allow bool
	}{{"signed@example.test", true, true}, {"wrong@example.test", true, false}, {"signed@example.test", false, false}, {"", false, false}} {
		t.Run(tc.email, func(t *testing.T) {
			f := deskSetup(t)
			f.oauth.email, f.oauth.verified = tc.email, tc.verified
			ctx := context.Background()
			r, err := f.s.Start(ctx, 1, "browser", "display name", 0, "Signed@example.test")
			require.NoError(t, err)
			u, err := url.Parse(r.AuthURL)
			require.NoError(t, err)
			f.oauth.challenge = u.Query().Get("code_challenge")
			if tc.allow {
				f.db.ExpectQuery(`INSERT INTO account_desk_entries`).WillReturnRows(sqlmock.NewRows(strings.Split(deskPublicColumns, ",")).AddRow(7, "display name", "staged", nil, nil, ""))
			}
			row, err := f.s.Finish(ctx, 1, "browser", r.SessionID, "test-code", u.Query().Get("state"))
			if tc.allow {
				require.NoError(t, err)
				require.Nil(t, row.PublishedAccountID)
			} else {
				require.ErrorIs(t, err, deskGrantError)
				require.Nil(t, row)
			}
			require.Zero(t, f.creator.count)
		})
	}
}

func TestAccountDeskPublishTransaction(t *testing.T) {
	for _, mode := range []string{"success", "receipt_failure", "existing_account", "unchecked", "old_check"} {
		t.Run(mode, func(t *testing.T) {
			f := deskSetup(t)
			ctx := context.Background()
			ct, e := f.s.seal(1, deskTestGrant())
			require.NoError(t, e)
			status := "checked"
			when := time.Now()
			if mode == "unchecked" {
				status = "staged"
			}
			if mode == "old_check" {
				when = when.Add(-time.Hour)
			}
			_, e = f.s.Publish(ctx, 1, 7, false)
			require.ErrorIs(t, e, deskInvalid)
			f.lock(status, ct, nil, when, 1)
			if mode == "old_check" || mode == "unchecked" {
				f.db.ExpectRollback()
				_, e = f.s.Publish(ctx, 1, 7, true)
				require.ErrorIs(t, e, deskConflict)
				return
			}
			f.db.ExpectExec("LOCK TABLE accounts").WillReturnResult(sqlmock.NewResult(0, 0))
			f.db.ExpectQuery("SELECT EXISTS").WithArgs("acct", "user", "").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(mode == "existing_account"))
			if mode == "existing_account" {
				f.db.ExpectRollback()
				_, e = f.s.Publish(ctx, 1, 7, true)
				require.ErrorIs(t, e, deskConflict)
				require.Zero(t, f.creator.count)
				return
			}
			f.db.ExpectExec("INSERT INTO accounts").WillReturnResult(sqlmock.NewResult(99, 1))
			if mode == "receipt_failure" {
				f.db.ExpectExec("UPDATE account_desk_entries").WillReturnError(errors.New("provider raw secret"))
				f.db.ExpectRollback()
				_, e = f.s.Publish(ctx, 1, 7, true)
				require.ErrorIs(t, e, deskUnavailable)
				require.NotContains(t, e.Error(), "raw secret")
				return
			}
			f.update("published", "", "", 99)
			row, e := f.s.Publish(ctx, 1, 7, true)
			require.NoError(t, e)
			require.Equal(t, int64(99), *row.PublishedAccountID)
			f.lock("published", "", 99, when, 2)
			f.db.ExpectCommit()
			row, e = f.s.Publish(ctx, 1, 7, true)
			require.NoError(t, e)
			require.Equal(t, int64(99), *row.PublishedAccountID)
			require.Equal(t, 1, f.creator.count)
		})
	}
}
func TestAccountDeskCheckDistinguishes401(t *testing.T) {
	for _, c := range []struct {
		http         int
		status, code string
		clear        bool
	}{{200, "checked", "", false}, {401, "reauth_required", "provider_401", true}, {403, "error", "provider_403", true}, {429, "error", "provider_429", false}, {503, "error", "provider_unavailable", false}, {0, "error", "provider_unavailable", false}} {
		f := deskSetup(t)
		ct, e := f.s.seal(1, deskTestGrant())
		require.NoError(t, e)
		f.lock("staged", ct, nil, nil, 1)
		after := ct
		if c.clear {
			after = ""
		}
		f.update(c.status, c.code, after, nil)
		f.s.probe = func(context.Context, *OpenAITokenInfo) int { return c.http }
		r, e := f.s.Check(context.Background(), 1, 7)
		require.NoError(t, e)
		require.Equal(t, c.code, r.ErrorCode)
		require.Equal(t, c.status, r.Status)
		require.Zero(t, f.oauth.refreshes)
		require.Zero(t, f.creator.count)
	}
}
func TestAccountDeskRefreshConsumption(t *testing.T) {
	for _, fail := range []bool{true, false} {
		f := deskSetup(t)
		grant := deskTestGrant()
		grant.ExpiresAt = time.Now().Add(-time.Hour).Unix()
		ct, e := f.s.seal(1, grant)
		require.NoError(t, e)
		f.oauth.refreshFail = fail
		f.lock("reauth_required", "", nil, nil, 1)
		f.db.ExpectRollback()
		_, e = f.s.Refresh(context.Background(), 1, 7)
		require.ErrorIs(t, e, deskConflict)
		require.Zero(t, f.oauth.refreshes)
		f.lock("expired", ct, nil, nil, 1)
		f.update("error", "refresh_requires_consent", "", nil)
		if !fail {
			f.lock("error", "", nil, nil, 2)
			f.update("staged", "", "sealed-B", nil)
		}
		r, e := f.s.Refresh(context.Background(), 1, 7)
		require.NoError(t, e)
		require.Equal(t, 1, f.oauth.refreshes)
		if fail {
			require.Equal(t, "refresh_requires_consent", r.ErrorCode)
		} else {
			require.Equal(t, "staged", r.Status)
		}
		require.Zero(t, f.creator.count)
	}
}
