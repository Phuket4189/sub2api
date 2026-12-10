package service

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/mail"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
)

type AccountDeskRow struct {
	ID                 int64      `json:"id"`
	Name               string     `json:"name"`
	Status             string     `json:"status"`
	PublishedAccountID *int64     `json:"published_account_id"`
	CheckedAt          *time.Time `json:"checked_at"`
	ErrorCode          string     `json:"error_code,omitempty"`
}

type deskEntry struct {
	AccountDeskRow
	owner                int64
	identity, ciphertext string
	revision             int64
}

type AccountDeskStore interface {
	list(context.Context, int64) ([]AccountDeskRow, error)
	stage(context.Context, deskEntry) (*AccountDeskRow, error)
	mutate(context.Context, int64, int64, func(context.Context, *deskEntry) error) (*AccountDeskRow, error)
	guardCreation(context.Context, *OpenAITokenInfo) error
}

var (
	deskInvalid     = infraerrors.BadRequest("DESK_INVALID_INPUT", "Invalid desk input or expired authorization session")
	deskConflict    = infraerrors.Conflict("DESK_STATE_CONFLICT", "Account identity already exists or the entry is not eligible for this action")
	deskNotFound    = infraerrors.NotFound("DESK_NOT_FOUND", "Desk entry not found")
	deskUnavailable = infraerrors.ServiceUnavailable("DESK_UNAVAILABLE", "Account desk unavailable")
	deskGrantError  = infraerrors.BadRequest("DESK_GRANT_INVALID", "Authorization failed; start a new consent flow")
)

type deskAttempt struct {
	session, id, name string
	expectedEmail     string
	target            int64
	oauth             *OpenAIOAuthService
	expires           time.Time
	timer             *time.Timer
}

type AccountDeskService struct {
	store    AccountDeskStore
	oauth    *OpenAIOAuthService
	enc      SecretEncryptor
	accounts interface {
		CreateAccount(context.Context, *CreateAccountInput) (*Account, error)
	}
	probe    func(context.Context, *OpenAITokenInfo) int
	platform *platformClient
	quota    *deskQuotaClient
	mu       sync.Mutex
	pending  map[int64]deskAttempt
}

func NewAccountDeskService(store AccountDeskStore, oauth *OpenAIOAuthService, encryptor SecretEncryptor, accounts AdminService) *AccountDeskService {
	return &AccountDeskService{store: store, oauth: oauth, enc: encryptor, accounts: accounts, probe: deskProbe, platform: newPlatformClient(), quota: newDeskQuotaClient(), pending: make(map[int64]deskAttempt)}
}
func (s *AccountDeskService) ready(owner int64) bool {
	return s != nil && owner > 0 && s.store != nil && s.enc != nil && s.oauth != nil && s.oauth.oauthClient != nil && s.accounts != nil
}

func (s *AccountDeskService) List(ctx context.Context, owner int64) ([]AccountDeskRow, error) {
	if !s.ready(owner) {
		return nil, deskUnavailable
	}
	rows, err := s.store.list(ctx, owner)
	return rows, deskSafe(err)
}

func (s *AccountDeskService) Start(ctx context.Context, owner int64, session, name string, target int64, expectedEmail string) (*OpenAIAuthURLResult, error) {
	if !s.ready(owner) {
		return nil, deskUnavailable
	}
	name = strings.TrimSpace(name)
	expectedEmail = strings.TrimSpace(expectedEmail)
	if expectedEmail != "" {
		addr, err := mail.ParseAddress(expectedEmail)
		if target != 0 || len(expectedEmail) > 254 || err != nil || addr.Address != expectedEmail || strings.IndexFunc(expectedEmail, unicode.IsControl) >= 0 {
			return nil, deskInvalid
		}
	}
	if session == "" || target < 0 || name == "" || utf8.RuneCountInString(name) > 128 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return nil, deskInvalid
	}
	// Private namespace: legacy token-returning endpoints cannot consume a desk session.
	p := NewOpenAIOAuthService(nil, s.oauth.oauthClient)
	p.Stop() // the short-lived store is discarded with the attempt
	res, err := p.GenerateAuthURL(ctx, nil, openai.DefaultRedirectURI, PlatformOpenAI)
	if err != nil {
		return nil, deskUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if old, ok := s.pending[owner]; ok {
		old.timer.Stop()
	}
	id := res.SessionID
	timer := time.AfterFunc(10*time.Minute, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.pending[owner].id == id {
			delete(s.pending, owner)
		}
	})
	s.pending[owner] = deskAttempt{session: session, id: res.SessionID, name: name, target: target, expectedEmail: expectedEmail, oauth: p, timer: timer, expires: now.Add(10 * time.Minute)}
	return res, nil
}

func (s *AccountDeskService) take(owner int64, session, id, state string) (deskAttempt, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.pending[owner]
	if !ok || !a.expires.After(time.Now()) || a.id != id || session == "" || a.session != session {
		return deskAttempt{}, false
	}
	p, ok := a.oauth.sessionStore.Get(id)
	if !ok || subtle.ConstantTimeCompare([]byte(p.State), []byte(state)) != 1 {
		return deskAttempt{}, false
	}
	a.timer.Stop()
	delete(s.pending, owner)
	return a, true
}
func deskIdentity(t *OpenAITokenInfo) string {
	if t == nil || t.ChatGPTAccountID == "" || t.ChatGPTUserID == "" {
		return ""
	}
	h := sha256.Sum256([]byte(t.ChatGPTAccountID + "\x00" + t.ChatGPTUserID))
	return hex.EncodeToString(h[:])
}

type deskSecret struct {
	Owner int64
	Grant *OpenAITokenInfo
}

func (s *AccountDeskService) seal(owner int64, t *OpenAITokenInfo) (string, error) {
	b, e := json.Marshal(deskSecret{owner, t})
	if e != nil {
		return "", deskUnavailable
	}
	v, e := s.enc.Encrypt(string(b))
	if e != nil || v == "" || v == string(b) {
		return "", deskUnavailable
	}
	return v, nil
}
func (s *AccountDeskService) grant(d *deskEntry) (*OpenAITokenInfo, error) {
	if d.ciphertext == "" {
		return nil, deskConflict
	}
	b, e := s.enc.Decrypt(d.ciphertext)
	var v deskSecret
	if e != nil || json.Unmarshal([]byte(b), &v) != nil || v.Owner != d.owner || v.Grant == nil || deskIdentity(v.Grant) != d.identity || v.Grant.AccessToken == "" || v.Grant.ClientID != openai.ClientID {
		return nil, deskUnavailable
	}
	return v.Grant, nil
}

func (s *AccountDeskService) Finish(ctx context.Context, owner int64, session, id, code, state string) (*AccountDeskRow, error) {
	if !s.ready(owner) {
		return nil, deskUnavailable
	}
	if strings.TrimSpace(code) == "" || len(code) > 8192 {
		return nil, deskInvalid
	}
	a, ok := s.take(owner, session, id, state)
	if !ok {
		return nil, deskInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	t, e := a.oauth.ExchangeCode(ctx, &OpenAIExchangeCodeInput{SessionID: id, Code: code, State: state})
	if e != nil || deskIdentity(t) == "" || t.AccessToken == "" || t.ExpiresAt <= time.Now().Unix() {
		return nil, deskGrantError
	}
	if a.expectedEmail != "" {
		// The roster is only a hint. The identity must come from the official
		// code exchange, not the display name or a client-supplied token.
		claims, parseErr := openai.ParseIDToken(t.IDToken)
		if parseErr != nil || !claims.EmailVerified || !strings.EqualFold(claims.Email, a.expectedEmail) {
			return nil, deskGrantError
		}
	}
	ct, e := s.seal(owner, t)
	if e != nil {
		return nil, e
	}
	row, e := s.store.stage(ctx, deskEntry{AccountDeskRow: AccountDeskRow{ID: a.target, Name: a.name, Status: "staged"}, owner: owner, identity: deskIdentity(t), ciphertext: ct})
	return row, deskSafe(e)
}

func deskSafe(e error) error {
	for _, known := range []error{deskInvalid, deskConflict, deskNotFound, deskUnavailable, deskGrantError} {
		if errors.Is(e, known) {
			return known
		}
	}
	if e != nil {
		return deskUnavailable
	}
	return nil
}
