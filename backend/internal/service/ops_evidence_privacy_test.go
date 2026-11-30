package service

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOpsDiagnosticsNeverRetainConversationOrEcho(t *testing.T) {
	raw := `{"error":{"code":"cyber_policy","type":"invalid_request_error","message":"PRIVATE_ECHO","detail":"PRIVATE_DETAIL"},"request_id":"req_123","status":400,"messages":[{"role":"user","content":"PRIVATE_PROMPT"}],"input":"PRIVATE_INPUT","instructions":"PRIVATE_SYSTEM","tool_calls":[{"arguments":"PRIVATE_ARGS"}]}`
	body, _ := sanitizeErrorBodyForStorage(raw, 8192)
	if strings.Contains(body, "PRIVATE_") {
		t.Fatal(body)
	}
	for _, expected := range []string{"cyber_policy", "invalid_request_error", "req_123", "400"} {
		if !strings.Contains(body, expected) {
			t.Fatalf("diagnostic lost: %s", body)
		}
	}
	var decoded any
	if err := json.Unmarshal([]byte(body), &decoded); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"PRIVATE_NON_JSON", "{\"message\":\"PRIVATE_BROKEN", "[\"PRIVATE_ARRAY\"]"} {
		out, _ := sanitizeErrorBodyForStorage(raw, 8192)
		if strings.Contains(out, "PRIVATE_") {
			t.Fatal(out)
		}
	}
}

func TestOpsQueueAndAttemptTextHaveSingleEvidenceOwner(t *testing.T) {
	message := "upstream echoed PRIVATE_PROMPT"
	detail := `{"message":"PRIVATE_DETAIL","code":"invalid_request_error"}`
	entry := &OpsInsertErrorLogInput{ErrorMessage: message, ErrorBody: detail, UpstreamErrorMessage: &message, UpstreamErrorDetail: &detail, UpstreamErrors: []*OpsUpstreamErrorEvent{{Message: message, Detail: detail, UpstreamResponseBody: detail, UpstreamURL: "https://user:pass@example.com/PRIVATE_PATH?prompt=PRIVATE_QUERY", UpstreamStatusCode: 400}}}
	if err := SanitizeOpsUpstreamErrorsForQueue(entry); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(entry)
	if strings.Contains(string(raw), "PRIVATE_") || strings.Contains(string(raw), "user:pass") {
		t.Fatal(string(raw))
	}
	var events []OpsUpstreamErrorEvent
	if entry.UpstreamErrorsJSON == nil {
		t.Fatal("missing upstream errors JSON")
	}
	if err := json.Unmarshal([]byte(*entry.UpstreamErrorsJSON), &events); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].UpstreamURL != "https://example.com" {
		t.Fatal(events)
	}
	if strings.Contains(*entry.UpstreamErrorsJSON, "PRIVATE_") {
		t.Fatal(*entry.UpstreamErrorsJSON)
	}
}

func TestOpsPrivacyPreservesClientRejectionClassification(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		status, upstream      int
		message, detail, want string
	}{
		{"model", 400, 400, "model not found PRIVATE_PROMPT", "", "model_not_found"},
		{"context", 400, 400, "prompt is too long PRIVATE_PROMPT", "", "context_length_exceeded"},
		{"relay context", 502, 502, "upstream failed", `{"error":{"code":"context_length_exceeded","message":"PRIVATE_PROMPT"}}`, "context_length_exceeded"},
		{"provider capacity", 503, 503, "PRIVATE_PROMPT overload", "", ""},
		{"auth", 401, 401, "PRIVATE_PROMPT invalid credential", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := &OpsInsertErrorLogInput{StatusCode: tc.status, UpstreamStatusCode: &tc.upstream, ErrorOwner: "provider", ErrorSource: "upstream_http", ErrorPhase: "upstream", ErrorType: "api_error", ErrorMessage: tc.message, UpstreamErrorDetail: &tc.detail}
			if err := SanitizeOpsUpstreamErrorsForQueue(e); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(e.ErrorMessage, "PRIVATE_") {
				t.Fatal(e.ErrorMessage)
			}
			if tc.want == "" {
				if e.IsBusinessLimited {
					t.Fatal("provider failure changed to client rejection")
				}
				return
			}
			if e.ErrorMessage != tc.want || !e.IsBusinessLimited || e.ErrorOwner != "client" || e.ErrorPhase != "request" {
				t.Fatalf("classification lost: %+v", e)
			}
			if tc.want == "model_not_found" && !IsOpsModelCapabilityRejection(tc.status, tc.upstream, e.ErrorMessage) {
				t.Fatal("SQL vocabulary incompatible")
			}
			if tc.want == "context_length_exceeded" && !IsOpsContextLimitRejection(tc.status, tc.upstream, e.ErrorMessage) {
				t.Fatal("SQL vocabulary incompatible")
			}
			// Queue -> persistence sanitation is idempotent.
			sanitizeOpsEntryText(e)
			if e.ErrorMessage != tc.want {
				t.Fatal("second sanitation lost canonical marker")
			}
		})
	}
}
