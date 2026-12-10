package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
)

// Fixed, read-only endpoint. No redirects, inference, recovery, logging or quota resets.
func deskProbe(ctx context.Context, t *OpenAITokenInfo) int {
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, chatGPTUsageURL, nil)
	if e != nil {
		return 0
	}
	req.Header.Set("Authorization", "Bearer "+t.AccessToken)
	req.Header.Set("ChatGPT-Account-Id", t.ChatGPTAccountID)
	client := http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		return 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return resp.StatusCode
	}
	var payload struct {
		AccountID string           `json:"account_id"`
		UserID    string           `json:"user_id"`
		PlanType  string           `json:"plan_type"`
		RateLimit *OpenAIRateLimit `json:"rate_limit"`
	}
	const max = 128 << 10
	b, e := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if e != nil || len(b) > max || json.Unmarshal(b, &payload) != nil || (payload.AccountID != "" && payload.AccountID != t.ChatGPTAccountID) || (payload.UserID != "" && payload.UserID != t.ChatGPTUserID) || payload.PlanType == "" || payload.RateLimit == nil {
		return 0
	}
	return 200
}

func (s *AccountDeskService) Check(ctx context.Context, owner, id int64) (*AccountDeskRow, error) {
	if !s.ready(owner) {
		return nil, deskUnavailable
	}
	r, e := s.store.mutate(ctx, owner, id, func(ctx context.Context, d *deskEntry) error {
		t, e := s.grant(d)
		if e != nil {
			return e
		}
		now := time.Now().UTC()
		d.CheckedAt = &now
		d.ErrorCode = ""
		if t.ExpiresAt <= now.Unix() {
			d.Status = "expired"
			return nil
		}
		switch s.probe(ctx, t) {
		case 200:
			d.Status = "checked"
		case 401:
			d.Status, d.ErrorCode, d.ciphertext = "reauth_required", "provider_401", ""
		case 403:
			d.Status, d.ErrorCode, d.ciphertext = "error", "provider_403", ""
		case 429:
			d.Status, d.ErrorCode = "error", "provider_429"
		default:
			d.Status, d.ErrorCode = "error", "provider_unavailable"
		}
		return nil
	})
	return r, deskSafe(e)
}

func (s *AccountDeskService) Refresh(ctx context.Context, owner, id int64) (*AccountDeskRow, error) {
	if !s.ready(owner) {
		return nil, deskUnavailable
	}
	var old *OpenAITokenInfo
	var version int64
	// Persist consumption before sending a rotating token, even if the process dies mid-request.
	claimed, e := s.store.mutate(ctx, owner, id, func(ctx context.Context, d *deskEntry) error {
		if d.Status != "expired" {
			return deskConflict
		}
		var e error
		old, e = s.grant(d)
		if e != nil {
			return e
		}
		if old.ExpiresAt > time.Now().Unix() {
			return deskConflict
		}
		version = d.revision + 1
		d.ciphertext = ""
		d.Status, d.ErrorCode = "error", "refresh_requires_consent"
		return nil
	})
	if e != nil {
		return nil, deskSafe(e)
	}
	if old.RefreshToken == "" {
		return claimed, nil
	}
	bounded, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	p := OpenAIOAuthService{oauthClient: s.oauth.oauthClient}
	t, e := p.RefreshTokenWithClientID(bounded, old.RefreshToken, "", openai.ClientID)
	if e != nil || t == nil || t.AccessToken == "" || t.ExpiresAt <= time.Now().Unix() {
		return claimed, nil
	}
	if t.ChatGPTUserID == "" && t.ChatGPTAccountID == "" && t.IDToken == "" {
		t.ChatGPTUserID, t.ChatGPTAccountID = old.ChatGPTUserID, old.ChatGPTAccountID
	}
	if deskIdentity(t) != deskIdentity(old) {
		return claimed, nil
	}
	if t.RefreshToken == "" {
		t.RefreshToken = old.RefreshToken
	}
	if t.Email == "" {
		t.Email = old.Email
	}
	cipher, e := s.seal(owner, t)
	if e != nil {
		return nil, e
	}
	r, e := s.store.mutate(ctx, owner, id, func(ctx context.Context, d *deskEntry) error {
		if d.revision != version {
			return deskConflict
		}
		d.ciphertext = cipher
		d.Status, d.ErrorCode, d.CheckedAt = "staged", "", nil
		return nil
	})
	return r, deskSafe(e)
}

func (s *AccountDeskService) Publish(ctx context.Context, owner, id int64, confirm bool) (*AccountDeskRow, error) {
	if !s.ready(owner) {
		return nil, deskUnavailable
	}
	if !confirm {
		return nil, deskInvalid
	}
	row, e := s.store.mutate(ctx, owner, id, func(ctx context.Context, d *deskEntry) error {
		if d.PublishedAccountID != nil {
			return nil
		}
		if d.Status != "checked" || d.CheckedAt == nil || time.Since(*d.CheckedAt) > 5*time.Minute {
			return deskConflict
		}
		t, e := s.grant(d)
		if e != nil {
			return e
		}
		if t.ExpiresAt <= time.Now().Unix() {
			return deskConflict
		}
		if e = s.store.guardCreation(ctx, t); e != nil {
			return e
		}
		a, e := s.accounts.CreateAccount(ctx, &CreateAccountInput{
			Name: d.Name, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
			Credentials:          s.oauth.BuildAccountCredentials(t),
			SkipDefaultGroupBind: true, Concurrency: 1, Priority: 50,
			// Presence of this explicit marker prevents the native create hook from
			// changing the owner's provider privacy settings. It does not assert that
			// training is disabled or that those settings were checked.
			Extra: map[string]any{"privacy_mode": "not_requested"},
		})
		if e != nil || a == nil || a.ID <= 0 {
			return deskUnavailable
		}
		d.Status, d.PublishedAccountID, d.ciphertext = "published", &a.ID, ""
		return nil
	})
	return row, deskSafe(e)
}
