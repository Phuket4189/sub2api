package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// The Account Desk platform helpers talk to the official OpenAI administration
// API only. They never touch stored account passwords, second factors or
// mailboxes, and they never create, log in to or "claim" an account.
//
// Endpoints (all require an organization Admin API key, sk-admin-...):
//
//	GET  /v1/organization/projects                       list projects
//	POST /v1/organization/projects/{id}/api_keys         create a project key
//	GET  /v1/organization/admin_api_keys                 list admin keys
//	GET  /v1/organization/costs                          spend buckets
//
// The plaintext key value is returned exactly once by the create call. Nothing
// in this file persists it: the caller seals it before it leaves the process.
const (
	platformAPIBase      = "https://api.openai.com/v1"
	platformAPITimeout   = 20 * time.Second
	platformBodyLimit    = 256 << 10
	platformKeyListLimit = 100
)

var adminKeyPattern = regexp.MustCompile(`^sk-admin-[A-Za-z0-9_-]{16,}$`)

// PlatformError is intentionally value-free: upstream response bodies are never
// copied into an error string, because they can echo key material.
var (
	platformBadKey     = infraerrors.BadRequest("DESK_ADMIN_KEY_INVALID", "Admin Key was rejected by the provider or is malformed")
	platformUnavail    = infraerrors.ServiceUnavailable("DESK_PLATFORM_UNAVAILABLE", "The provider platform API is unavailable; nothing was stored")
	platformKeyMissing = infraerrors.BadRequest("DESK_PLATFORM_PROJECT_MISSING", "No eligible project exists in this organization")
	platformRateLimit  = infraerrors.New(http.StatusTooManyRequests, "DESK_PLATFORM_RATE_LIMITED", "The provider rate limited this request; retry later")
)

// ValidateAdminKeyShape rejects obviously wrong input before any network call.
func ValidateAdminKeyShape(key string) bool {
	// Standard-library whitespace trimming is not applied. A key with leading
	// or trailing whitespace is a paste error; trimming it would silently send
	// a different credential than the operator selected.
	return len(key) <= 512 && adminKeyPattern.MatchString(key)
}

// PlatformAdminKey is the redacted projection stored and returned to the UI.
// It deliberately has no field able to carry the plaintext secret.
type PlatformAdminKey struct {
	RedactedValue string `json:"redacted_value"`
	CreatedAt     int64  `json:"created_at"`
	LastUsedAt    *int64 `json:"last_used_at,omitempty"`
	Name          string `json:"name,omitempty"`
}

type platformClient struct {
	http *http.Client
	base string
}

func newPlatformClient() *platformClient {
	return &platformClient{
		http: &http.Client{
			Timeout: platformAPITimeout,
			Transport: &http.Transport{
				MaxConnsPerHost:        2,
				MaxIdleConns:           2,
				IdleConnTimeout:        30 * time.Second,
				ResponseHeaderTimeout:  10 * time.Second,
				TLSHandshakeTimeout:    8 * time.Second,
				MaxResponseHeaderBytes: 16 << 10,
				DisableCompression:     true,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		base: platformAPIBase,
	}
}

func (p *platformClient) do(ctx context.Context, adminKey, method, path string, body any, dest any) error {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return platformUnavail
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.base+path, reader)
	if err != nil {
		return platformUnavail
	}
	req.Header.Set("Authorization", "Bearer "+adminKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "sub2api-account-desk/1")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rsp, err := p.http.Do(req)
	if err != nil {
		return platformUnavail
	}
	defer rsp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(rsp.Body, platformBodyLimit+1))
	if err != nil || len(raw) > platformBodyLimit {
		return platformUnavail
	}
	switch rsp.StatusCode {
	case http.StatusOK, http.StatusCreated:
	case http.StatusUnauthorized, http.StatusForbidden:
		return platformBadKey
	case http.StatusTooManyRequests:
		return platformRateLimit
	default:
		return platformUnavail
	}
	if dest == nil {
		return nil
	}
	if json.Unmarshal(raw, dest) != nil {
		return platformUnavail
	}
	return nil
}

type platformAdminKeyEnvelope struct {
	Data []struct {
		ID            string `json:"id"`
		Name          string `json:"name"`
		RedactedValue string `json:"redacted_value"`
		CreatedAt     int64  `json:"created_at"`
		LastUsedAt    *int64 `json:"last_used_at"`
	} `json:"data"`
}

// CheckAdminKey verifies the key against a read-only endpoint and returns its
// redacted metadata. It stores nothing; ok=false means the key was rejected.
func (p *platformClient) CheckAdminKey(ctx context.Context, adminKey string) ([]PlatformAdminKey, error) {
	var env platformAdminKeyEnvelope
	if err := p.do(ctx, adminKey, http.MethodGet, "/organization/admin_api_keys?limit=20", nil, &env); err != nil {
		return nil, err
	}
	out := make([]PlatformAdminKey, 0, len(env.Data))
	for _, k := range env.Data {
		out = append(out, PlatformAdminKey{
			RedactedValue: k.RedactedValue,
			CreatedAt:     k.CreatedAt,
			LastUsedAt:    k.LastUsedAt,
			Name:          k.Name,
		})
	}
	return out, nil
}

type platformProject struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

func (p *platformClient) ListProjects(ctx context.Context, adminKey string) ([]platformProject, error) {
	var env struct {
		Data []platformProject `json:"data"`
	}
	if err := p.do(ctx, adminKey, http.MethodGet, "/organization/projects?limit="+strconv.Itoa(platformKeyListLimit), nil, &env); err != nil {
		return nil, err
	}
	out := make([]platformProject, 0, len(env.Data))
	for _, pr := range env.Data {
		if pr.ID != "" {
			out = append(out, pr)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// CreatedProjectKey carries the one-time plaintext. Callers must seal it
// immediately and must never return it in a list-style response.
type CreatedProjectKey struct {
	ProjectID string
	Name      string
	Value     string
	Redacted  string
}

// CreateProjectKey creates exactly one key in the chosen project. It never
// retries: a timeout may still have created a key, so the caller must report
// the uncertainty instead of issuing a second POST.
func (p *platformClient) CreateProjectKey(ctx context.Context, adminKey, projectID, keyName string) (*CreatedProjectKey, error) {
	if !platformProjectIDPattern.MatchString(projectID) {
		return nil, platformKeyMissing
	}
	var resp struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Value  string `json:"value"`
		Object string `json:"object"`
	}
	if err := p.do(ctx, adminKey, http.MethodPost, "/organization/projects/"+projectID+"/api_keys", map[string]any{
		"name": keyName,
	}, &resp); err != nil {
		return nil, err
	}
	if resp.Value == "" || len(resp.Value) > 512 {
		return nil, platformUnavail
	}
	return &CreatedProjectKey{ProjectID: projectID, Name: resp.Name, Value: resp.Value}, nil
}

var platformProjectIDPattern = regexp.MustCompile(`^proj_[A-Za-z0-9]{4,}$`)

type PlatformCostBucket struct {
	StartTime int64   `json:"start_time"`
	EndTime   int64   `json:"end_time"`
	Amount    float64 `json:"amount"`
	Currency  string  `json:"currency"`
}

// GetCosts returns daily organization spend. group_by is restricted to the
// documented values so this cannot be used as a generic query tunnel.
func (p *platformClient) GetCosts(ctx context.Context, adminKey string, start, end time.Time, groupBy string) ([]PlatformCostBucket, error) {
	switch groupBy {
	case "", "project_id", "line_item", "api_key_id":
	default:
		return nil, platformUnavail
	}
	path := "/organization/costs?start_time=" + strconv.Itoa(int(start.Unix())) + "&end_time=" + strconv.Itoa(int(end.Unix())) + "&bucket_width=1d&limit=180"
	if groupBy != "" {
		path += "&group_by=" + groupBy
	}
	var env struct {
		Data []struct {
			StartTime int64 `json:"start_time"`
			EndTime   int64 `json:"end_time"`
			Results   []struct {
				Amount struct {
					Value    float64 `json:"value"`
					Currency string  `json:"currency"`
				} `json:"amount"`
			} `json:"results"`
		} `json:"data"`
	}
	if err := p.do(ctx, adminKey, http.MethodGet, path, nil, &env); err != nil {
		return nil, err
	}
	out := make([]PlatformCostBucket, 0, len(env.Data))
	for _, b := range env.Data {
		total, currency := 0.0, "usd"
		for _, r := range b.Results {
			total += r.Amount.Value
			if r.Amount.Currency != "" {
				currency = r.Amount.Currency
			}
		}
		out = append(out, PlatformCostBucket{StartTime: b.StartTime, EndTime: b.EndTime, Amount: total, Currency: currency})
	}
	return out, nil
}
