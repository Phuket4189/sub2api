package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// The quota client sends the operator's own authorized grant and consumes at
// most one reset credit per explicit call.

func TestQuotaClientSendsGrantHeaders(t *testing.T) {
	var seen atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer grant-token" || r.Header.Get("Chatgpt-Account-Id") != "acct-1" {
			w.WriteHeader(401)
			return
		}
		seen.Store(true)
		_, _ = w.Write([]byte(`{"available_count":0}`))
	}))
	defer srv.Close()
	c := &deskQuotaClient{http: srv.Client()}
	grant := &OpenAITokenInfo{AccessToken: "grant-token", ChatGPTAccountID: "acct-1"}
	var credits struct {
		AvailableCount *int `json:"available_count"`
	}
	if err := c.call(t.Context(), http.MethodGet, srv.URL+"/wham/rate-limit-reset-credits", grant, nil, &credits); err != nil {
		t.Fatalf("call failed: %v", err)
	}
	if !seen.Load() || credits.AvailableCount == nil || *credits.AvailableCount != 0 {
		t.Fatalf("unexpected result seen=%v credits=%v", seen.Load(), credits)
	}
}

func TestQuotaDeniedMapsToFixedError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		_, _ = w.Write([]byte(`{"error":"token grant-token invalid"}`))
	}))
	defer srv.Close()
	c := &deskQuotaClient{http: srv.Client()}
	var dest map[string]any
	err := c.call(t.Context(), http.MethodGet, srv.URL+"/wham/usage", &OpenAITokenInfo{AccessToken: "grant-token"}, nil, &dest)
	if err == nil || strings.Contains(err.Error(), "grant-token") {
		t.Fatalf("expected a body-free denial, got %v", err)
	}
}

func TestClaimWithoutConfirmMakesNoRequest(t *testing.T) {
	svc := &AccountDeskService{}
	if _, err := svc.ClaimDeskQuota(t.Context(), 1, 1, false); err == nil {
		t.Fatal("accepted claim without confirm")
	}
}

func TestQueryProjectionCarriesNoToken(t *testing.T) {
	b, err := json.Marshal(DeskQuotaUsage{PlanType: "plus", PrimaryUsedPercent: 41.5, AvailableResetCount: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"token", "access", "refresh"} {
		if strings.Contains(string(b), banned) {
			t.Fatalf("projection leaked %q: %s", banned, b)
		}
	}
}
