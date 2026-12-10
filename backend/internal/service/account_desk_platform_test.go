package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The platform client must never copy an upstream body into an error, and must
// never retry a key-creation POST.

func platformServer(t *testing.T, handler http.HandlerFunc) *platformClient {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	p := newPlatformClient()
	p.base = srv.URL
	return p
}

func TestAdminKeyShapeRejectsNonAdminKeys(t *testing.T) {
	for _, key := range []string{"", "sk-proj-abc", "sk-admin-", "sk-admin-short", " sk-admin-" + strings.Repeat("a", 16) + " "} {
		if ValidateAdminKeyShape(key) {
			t.Fatalf("accepted malformed key %q", key)
		}
	}
	good := "sk-admin-" + strings.Repeat("A1b2", 8)
	if !ValidateAdminKeyShape(good) {
		t.Fatal("rejected a well-formed key")
	}
}

func TestCheckAdminKeyNeverLeaksUpstreamBody(t *testing.T) {
	p := platformServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-admin-"+strings.Repeat("x", 20) {
			w.WriteHeader(401)
			return
		}
		if r.URL.Path != "/organization/admin_api_keys" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"key_1","name":"main","redacted_value":"sk-admin-***abcd","created_at":1700000000}]}`))
	})
	keys, err := p.CheckAdminKey(t.Context(), "sk-admin-"+strings.Repeat("x", 20))
	if err != nil || len(keys) != 1 || keys[0].RedactedValue != "sk-admin-***abcd" {
		t.Fatalf("unexpected result %v %v", keys, err)
	}

	// A rejected key must map to a fixed, body-free error.
	_, err = p.CheckAdminKey(t.Context(), "sk-admin-"+strings.Repeat("y", 20))
	if err == nil || strings.Contains(err.Error(), "sk-admin-") {
		t.Fatalf("error leaked key material or was nil: %v", err)
	}
}

func TestCreateProjectKeyIsSingleShotAndValidatesProject(t *testing.T) {
	calls := 0
	p := platformServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/organization/projects/proj_AbC12345/api_keys" {
			t.Fatalf("unexpected call %s %s", r.Method, r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["name"] != "desk key" {
			t.Fatalf("unexpected body %v", body)
		}
		_, _ = w.Write([]byte(`{"id":"key_1","name":"desk key","object":"project.api_key","value":"sk-proj-one-time"}`))
	})
	key, err := p.CreateProjectKey(t.Context(), "sk-admin-"+strings.Repeat("z", 20), "proj_AbC12345", "desk key")
	if err != nil || key.Value != "sk-proj-one-time" || calls != 1 {
		t.Fatalf("unexpected create result %v %v calls=%d", key, err, calls)
	}
	// An injected project id must be rejected locally, without a request.
	if _, err := p.CreateProjectKey(t.Context(), "sk-admin-"+strings.Repeat("z", 20), "proj_AbC12345/../other", "x"); err == nil {
		t.Fatal("accepted an injected project id")
	}
	if calls != 1 {
		t.Fatalf("unexpected extra upstream call: %d", calls)
	}
}

func TestCreateProjectKeyWithoutReturnedValueFailsClosed(t *testing.T) {
	p := platformServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"key_1","name":"x","object":"project.api_key"}`))
	})
	if _, err := p.CreateProjectKey(t.Context(), "sk-admin-"+strings.Repeat("z", 20), "proj_AbC12345", "x"); err == nil {
		t.Fatal("accepted a create response without a key value")
	}
}

func TestGetCostsRejectsArbitraryGroupBy(t *testing.T) {
	p := platformServer(t, func(w http.ResponseWriter, r *http.Request) { t.Fatal("must not call upstream") })
	if _, err := p.GetCosts(t.Context(), "sk-admin-"+strings.Repeat("z", 20), time.Now(), time.Now(), "user_email; DROP"); err == nil {
		t.Fatal("accepted an arbitrary group_by")
	}
}

func TestPlatformProjectionHasNoSecretField(t *testing.T) {
	b, err := json.Marshal(DeskPlatformCredential{ID: 1, Label: "main", RedactedValue: "sk-admin-***abcd"})
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"sealed", "admin_key", "ciphertext", "plaintext"} {
		if strings.Contains(string(b), banned) {
			t.Fatalf("projection leaked %q: %s", banned, b)
		}
	}
}
