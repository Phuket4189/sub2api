package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

const (
	deskPath      = "/api/v1/admin/account-desk"
	intakePath    = deskPath + "/intake"
	stepPath      = deskPath + "/step-up"
	mePath        = "/api/v1/auth/me"
	coreBodyLimit = 512 << 10
)

type coreClient struct {
	origin  string
	http    *http.Client
	trusted netip.Prefix
}

func newCore(origin string, trusted netip.Prefix) (*coreClient, error) {
	origin, err := coreOrigin(origin)
	if err != nil {
		return nil, err
	}
	tr := &http.Transport{DialContext: privateDialer{}.DialContext, MaxConnsPerHost: 4, MaxIdleConns: 2, MaxIdleConnsPerHost: 2, IdleConnTimeout: 30 * time.Second, ResponseHeaderTimeout: 2 * time.Second, TLSHandshakeTimeout: 2 * time.Second, MaxResponseHeaderBytes: 16 << 10, DisableCompression: true}
	return &coreClient{origin, &http.Client{Timeout: 3 * time.Second, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, trusted}, nil
}

type credentials struct{ bearer, ip, agent string }

func (u *coreClient) credentials(r *http.Request) (credentials, bool) {
	var out credentials
	h := r.Header.Values("Authorization")
	if len(h) != 1 || len(r.Header.Values("X-Api-Key")) != 0 {
		return out, false
	}
	scheme, t, ok := strings.Cut(h[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || len(t) == 0 || len(t) > 8192 {
		return out, false
	}
	for _, r := range t {
		if r <= 32 || r >= 127 || r == ',' {
			return out, false
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return out, false
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return out, false
	}
	addr = addr.Unmap()
	if u.trusted.Contains(addr) {
		v := r.Header.Values("X-Accountdesk-Client-IP")
		if len(v) != 1 {
			return out, false
		}
		addr, err = netip.ParseAddr(v[0])
		if err != nil || addr.Zone() != "" {
			return out, false
		}
	}
	return credentials{t, addr.String(), r.UserAgent()}, true
}

type envelope struct {
	Code json.RawMessage `json:"code"`
	Data json.RawMessage `json:"data"`
}
type denial struct {
	status int
	code   string
}

var unavailable = denial{503, "CORE_UNAVAILABLE"}
var forbidden = denial{403, "FORBIDDEN"}
var unauthorized = denial{401, "UNAUTHORIZED"}

// Only authenticate supplies paths. No incoming URL or body is proxied.
func (u *coreClient) get(ctx context.Context, a credentials, path string, dest any) denial {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.origin+path, nil)
	if err != nil {
		return unavailable
	}
	req.Header.Set("Authorization", "Bearer "+a.bearer)
	req.Header.Set("User-Agent", a.agent)
	req.Header.Set("X-Real-IP", a.ip)
	req.Header.Set("X-Forwarded-For", a.ip)
	req.Header.Set("Accept", "application/json")
	rsp, err := u.http.Do(req)
	if err != nil {
		return unavailable
	}
	defer rsp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(rsp.Body, coreBodyLimit+1))
	if err != nil || len(raw) > coreBodyLimit {
		return unavailable
	}
	var env envelope
	parsed := json.Unmarshal(raw, &env) == nil
	switch rsp.StatusCode {
	case 401:
		return unauthorized
	case 429:
		return denial{429, "RATE_LIMITED"}
	case 400, 403:
		return forbidden
	case 200:
	default:
		return unavailable
	}
	if !parsed || string(env.Code) != "0" || len(env.Data) == 0 || string(env.Data) == "null" || json.Unmarshal(env.Data, dest) != nil {
		return unavailable
	}
	return denial{}
}

type identity struct {
	ID       int64  `json:"id"`
	Role     string `json:"role"`
	Status   string `json:"status"`
	receipts map[int64]bool
}

func (u *coreClient) authenticate(ctx context.Context, a credentials) (identity, denial) {
	var id identity
	if d := u.get(ctx, a, mePath, &id); d.status != 0 {
		return identity{}, d
	}
	if id.ID <= 0 || (id.Role != "admin" && id.Role != "super_admin") || id.Status != "active" {
		return identity{}, forbidden
	}
	// This route enforces the interactive session, compliance and desk access in core.
	var desk struct {
		Items []struct {
			ID     int64  `json:"id"`
			Status string `json:"status"`
		} `json:"items"`
	}
	if d := u.get(ctx, a, deskPath, &desk); d.status != 0 {
		return identity{}, d
	}
	if desk.Items == nil {
		return identity{}, unavailable
	}
	id.receipts = make(map[int64]bool, len(desk.Items))
	for _, row := range desk.Items {
		switch row.Status {
		case "staged", "checked", "published":
			if row.ID > 0 {
				id.receipts[row.ID] = true
			}
		}
	}
	return id, denial{}
}
