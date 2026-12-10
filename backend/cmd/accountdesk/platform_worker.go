package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// The operator-configured origin is fixed; request input never selects a network destination.
type platformWorker struct {
	origin, token string
	http          *http.Client
}

var workerErr = errors.New("platform worker unavailable")
var safeOpaque = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func configuredPlatformWorker() (*platformWorker, error) {
	raw := os.Getenv("ACCOUNTDESK_PLATFORM_WORKER_URL")
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Hostname() == "" || u.Port() != "8092" || u.User != nil || u.Path != "" || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(raw, "?#") {
		return nil, errConfig
	}
	token, err := secret("ACCOUNTDESK_PLATFORM_WORKER_TOKEN")
	if err != nil || len(token) < 32 || len(token) > 512 || strings.ContainsAny(token, " \t\r\n") {
		return nil, errConfig
	}
	transport := &http.Transport{DialContext: privateDialer{}.DialContext, MaxConnsPerHost: 2, MaxIdleConns: 2, IdleConnTimeout: 20 * time.Second, ResponseHeaderTimeout: 95 * time.Second, MaxResponseHeaderBytes: 8192, DisableCompression: true}
	return &platformWorker{origin: raw, token: token, http: &http.Client{Transport: transport, Timeout: 100 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

type workerResult struct {
	Status           string `json:"status"`
	Code             string `json:"code"`
	Email            string `json:"email"`
	OrganizationID   string `json:"organization_id"`
	OrganizationRole string `json:"organization_role"`
	VerificationKind string `json:"verification_kind"`
	KeyID            string `json:"key_id"`
	AdminKey         string `json:"admin_key"`
}

func (w *platformWorker) call(ctx context.Context, path string, payload any) (workerResult, error) {
	var out workerResult
	switch path {
	case "/login", "/verify", "/create-key", "/cancel", "/receipt", "/ack":
	default:
		return out, workerErr
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return out, workerErr
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.origin+path, bytes.NewReader(data))
	if err != nil {
		return out, workerErr
	}
	req.Header.Set("Authorization", "Bearer "+w.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	rsp, err := w.http.Do(req)
	if err != nil {
		return out, deskTransportError(err)
	}
	defer rsp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(rsp.Body, 32769))
	if err != nil {
		return out, deskTransportError(err)
	}
	if len(raw) > 32768 {
		return out, workerErr
	}
	if rsp.StatusCode != 200 && rsp.StatusCode != 400 && rsp.StatusCode != 409 && rsp.StatusCode != 503 && !(path == "/cancel" && rsp.StatusCode == 202) {
		return out, workerErr
	}
	if json.Unmarshal(raw, &out) != nil {
		return workerResult{}, workerErr
	}
	switch out.Status {
	case "authenticated", "verification_required", "challenge_required", "owner_required", "identity_mismatch", "layout_changed", "failed", "created", "outcome_unknown", "cancelled":
	default:
		return workerResult{}, workerErr
	}
	if out.OrganizationID != "" && !safeOpaque.MatchString(out.OrganizationID) {
		return workerResult{}, workerErr
	}
	if out.KeyID != "" && !safeOpaque.MatchString(out.KeyID) {
		return workerResult{}, workerErr
	}
	if out.OrganizationRole != "owner" {
		out.OrganizationRole = ""
	}
	if out.VerificationKind != "email" && out.VerificationKind != "totp" && out.VerificationKind != "one_time_code" {
		out.VerificationKind = ""
	}
	// Unknown status/message text is never forwarded to the browser.
	return out, nil
}
