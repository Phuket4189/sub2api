package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// Subscription usage and reset-credit actions for a staged desk entry.
//
// These calls use the entry's own ChatGPT OAuth grant (the same credential the
// desk already holds after a successful consent). They never read a stored
// account password, second factor or mailbox, and they never log in on the
// operator's behalf: the provider session is the one the operator authorized.
//
// The claim is the provider's documented rate-limit reset credit consumption.
// It is not an unbounded "grant me quota" call: at most one credit is consumed
// per explicit administrator request, and the provider may refuse.
const (
	deskUsageURL        = "https://chatgpt.com/backend-api/wham/usage"
	deskResetListURL    = "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits"
	deskResetConsumeURL = "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits/consume"
	deskQuotaTimeout    = 20 * time.Second
	deskQuotaBodyLimit  = 512 << 10
)

var (
	deskQuotaUnavailable = infraerrors.ServiceUnavailable("DESK_QUOTA_UNAVAILABLE", "The provider usage endpoint is unavailable")
	deskQuotaDenied      = infraerrors.Forbidden("DESK_QUOTA_DENIED", "The provider refused this usage request; reauthorize the account")
	deskQuotaNoCredit    = infraerrors.Conflict("DESK_QUOTA_NO_CREDIT", "No reset credit is available for this account")
	deskQuotaNotReady    = infraerrors.BadRequest("DESK_QUOTA_NOT_READY", "This desk entry has no usable provider grant")
)

// DeskQuotaUsage is the safe projection returned to the UI.
type DeskQuotaUsage struct {
	PlanType            string  `json:"plan_type,omitempty"`
	PrimaryUsedPercent  float64 `json:"primary_used_percent"`
	PrimaryResetSeconds int64   `json:"primary_reset_seconds"`
	WeeklyUsedPercent   float64 `json:"weekly_used_percent"`
	WeeklyResetSeconds  int64   `json:"weekly_reset_seconds"`
	AvailableResetCount int     `json:"available_reset_count"`
	FetchedAt           string  `json:"fetched_at"`
}

type deskQuotaClient struct{ http *http.Client }

func newDeskQuotaClient() *deskQuotaClient {
	return &deskQuotaClient{http: &http.Client{
		Timeout: deskQuotaTimeout,
		Transport: &http.Transport{
			MaxConnsPerHost:        2,
			IdleConnTimeout:        30 * time.Second,
			ResponseHeaderTimeout:  12 * time.Second,
			TLSHandshakeTimeout:    8 * time.Second,
			MaxResponseHeaderBytes: 16 << 10,
			DisableCompression:     true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (c *deskQuotaClient) call(ctx context.Context, method, url string, grant *OpenAITokenInfo, body any, dest any) error {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return deskQuotaUnavailable
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return deskQuotaUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+grant.AccessToken)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "codex_cli_rs/0.76.0 (Debian 13.0.0; x86_64) WindowsTerminal")
	req.Header.Set("originator", "Codex Desktop")
	req.Header.Set("OAI-Language", "zh-CN")
	if grant.ChatGPTAccountID != "" {
		req.Header.Set("Chatgpt-Account-Id", grant.ChatGPTAccountID)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rsp, err := c.http.Do(req)
	if err != nil {
		return deskQuotaUnavailable
	}
	defer rsp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(rsp.Body, deskQuotaBodyLimit+1))
	if err != nil || len(raw) > deskQuotaBodyLimit {
		return deskQuotaUnavailable
	}
	switch rsp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return deskQuotaDenied
	case http.StatusTooManyRequests:
		return platformRateLimit
	default:
		return deskQuotaUnavailable
	}
	if dest == nil {
		return nil
	}
	if json.Unmarshal(raw, dest) != nil {
		return deskQuotaUnavailable
	}
	return nil
}

func windowValues(w *struct {
	UsedPercent       float64 `json:"used_percent"`
	ResetAfterSeconds int64   `json:"reset_after_seconds"`
}) (float64, int64) {
	if w == nil {
		return 0, 0
	}
	return w.UsedPercent, w.ResetAfterSeconds
}

// QueryDeskQuota reads usage for one staged entry, owner-scoped.
func (s *AccountDeskService) QueryDeskQuota(ctx context.Context, owner, id int64) (*DeskQuotaUsage, error) {
	grant, err := s.deskGrant(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if s.quota == nil {
		return nil, deskQuotaUnavailable
	}
	var usage struct {
		PlanType  string `json:"plan_type"`
		RateLimit *struct {
			PrimaryWindow *struct {
				UsedPercent       float64 `json:"used_percent"`
				ResetAfterSeconds int64   `json:"reset_after_seconds"`
			} `json:"primary_window"`
			SecondaryWindow *struct {
				UsedPercent       float64 `json:"used_percent"`
				ResetAfterSeconds int64   `json:"reset_after_seconds"`
			} `json:"secondary_window"`
		} `json:"rate_limit"`
	}
	if err := s.quota.call(ctx, http.MethodGet, deskUsageURL, grant, nil, &usage); err != nil {
		return nil, err
	}
	var credits struct {
		AvailableCount *int `json:"available_count"`
	}
	// A missing reset-credit view must not fail the usage read.
	_ = s.quota.call(ctx, http.MethodGet, deskResetListURL, grant, nil, &credits)
	out := &DeskQuotaUsage{PlanType: usage.PlanType, FetchedAt: time.Now().UTC().Format(time.RFC3339)}
	if usage.RateLimit != nil {
		out.PrimaryUsedPercent, out.PrimaryResetSeconds = windowValues(usage.RateLimit.PrimaryWindow)
		out.WeeklyUsedPercent, out.WeeklyResetSeconds = windowValues(usage.RateLimit.SecondaryWindow)
	}
	if credits.AvailableCount != nil {
		out.AvailableResetCount = *credits.AvailableCount
	}
	return out, nil
}

// ClaimDeskQuota consumes exactly one provider rate-limit reset credit.
// confirm must be true; anything else is rejected before any upstream call.
func (s *AccountDeskService) ClaimDeskQuota(ctx context.Context, owner, id int64, confirm bool) (*DeskQuotaUsage, error) {
	if !confirm {
		return nil, infraerrors.BadRequest("DESK_QUOTA_CONFIRM", "Sending confirm=true is required to consume a reset credit")
	}
	grant, err := s.deskGrant(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if s.quota == nil {
		return nil, deskQuotaUnavailable
	}
	var credits struct {
		AvailableCount *int `json:"available_count"`
	}
	if err := s.quota.call(ctx, http.MethodGet, deskResetListURL, grant, nil, &credits); err != nil {
		return nil, err
	}
	if credits.AvailableCount != nil && *credits.AvailableCount < 1 {
		return nil, deskQuotaNoCredit
	}
	// No retry: a consumed credit is one-shot, so an ambiguous failure must
	// surface instead of silently issuing a second consume.
	if err := s.quota.call(ctx, http.MethodPost, deskResetConsumeURL, grant, map[string]any{}, nil); err != nil {
		return nil, err
	}
	return s.QueryDeskQuota(ctx, owner, id)
}

// deskGrant performs a strictly read-only load. The store's mutate path writes
// state, so it must not be used for a usage probe.
func (s *AccountDeskService) deskGrant(ctx context.Context, owner, id int64) (*OpenAITokenInfo, error) {
	if s == nil || owner <= 0 || id <= 0 || s.store == nil || s.enc == nil {
		return nil, deskQuotaNotReady
	}
	reader, ok := s.store.(deskReadStore)
	if !ok {
		return nil, deskQuotaNotReady
	}
	d, err := reader.readEntry(ctx, owner, id)
	if err != nil || d == nil {
		return nil, deskQuotaNotReady
	}
	if d.PublishedAccountID != nil || d.Status == "published" || d.Status == "reauth_required" || d.ciphertext == "" {
		return nil, deskQuotaNotReady
	}
	grant, err := s.grant(d)
	if err != nil || grant == nil || grant.AccessToken == "" {
		return nil, deskQuotaNotReady
	}
	return grant, nil
}

type deskReadStore interface {
	readEntry(context.Context, int64, int64) (*deskEntry, error)
}
