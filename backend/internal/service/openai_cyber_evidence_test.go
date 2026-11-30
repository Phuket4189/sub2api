package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestCyberEvidenceRetainsContextAndRedacts(t *testing.T) {
	body := []byte(`{"instructions":"system context","input":[{"role":"user","content":[{"type":"input_text","text":"investigate token=sk-abcdefghijklmnopqrst https://example.com/secret"},{"type":"input_image","image_url":"data:image/png;base64,PRIVATEIMAGE"}]},{"role":"assistant","content":"prior answer"},{"type":"function_call_output","output":"tool context"}],"authorization":"Bearer SECRET_HEADER","metadata":{"private":"DO_NOT_KEEP"}}`)
	e := BuildCyberEvidence(body)
	if e == nil || len(e.Messages) != 4 {
		t.Fatalf("missing context: %+v", e)
	}
	raw, _ := json.Marshal(e)
	for _, secret := range []string{"sk-abcdefghijklmnopqrst", "https://example.com", "PRIVATEIMAGE", "SECRET_HEADER", "DO_NOT_KEEP"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("retained secret %s", secret)
		}
	}
	if !strings.Contains(string(raw), "tool context") || !strings.Contains(string(raw), "system context") {
		t.Fatal("lost continuation/instructions")
	}
	if e.OmittedItems != 1 {
		t.Fatalf("attachment omitted count %d", e.OmittedItems)
	}
}

func TestCyberEvidenceBudgetAndLatestTurn(t *testing.T) {
	input := make([]map[string]any, 0, 50)
	for i := 0; i < 49; i++ {
		input = append(input, map[string]any{"role": "user", "content": strings.Repeat("中<>& ", 3000)})
	}
	input = append(input, map[string]any{"role": "user", "content": "last triggering message"})
	body, _ := json.Marshal(map[string]any{"input": input})
	e := prepareCyberEvidence(BuildCyberEvidence(body), 7, time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC))
	raw, _ := json.Marshal(e)
	if len(raw) > maxCyberEvidenceBytes {
		t.Fatalf("evidence exceeds cap: %d", len(raw))
	}
	if !e.Truncated || e.OmittedItems == 0 {
		t.Fatal("missing truncation metadata")
	}
	if !strings.Contains(string(raw), "last triggering message") {
		t.Fatal("lost latest turn")
	}
	if e.ExpiresAt != "2026-11-27T00:00:00Z" {
		t.Fatal(e.ExpiresAt)
	}
}

func TestCyberEvidenceEmptyAndExactCyberDetection(t *testing.T) {
	for _, body := range []string{"", "invalid", `{"input":[{"type":"reasoning","encrypted_content":"secret"}]}`} {
		if BuildCyberEvidence([]byte(body)) != nil {
			t.Fatalf("unexpected evidence for %s", body)
		}
	}
	for _, test := range []struct {
		body string
		hit  bool
	}{
		{`{"error":{"code":"cyber_policy"}}`, true},
		{`{"response":{"error":{"code":" Cyber_Policy "}}}`, true},
		{`{"error":{"code":"server_error","message":"cyber_policy"}}`, false},
	} {
		hit, _, _ := detectOpenAICyberPolicy([]byte(test.body))
		if hit != test.hit {
			t.Fatal(test.body)
		}
	}
}

type cyberEvidenceRepo struct {
	ContentModerationRepository
	logs []*ContentModerationLog
}

func (r *cyberEvidenceRepo) CreateLog(_ context.Context, log *ContentModerationLog) error {
	r.logs = append(r.logs, log)
	return nil
}

type cyberEvidenceSettings struct{ SettingRepository }

func TestCyberRecordDisabledModerationStillStoresEvidenceWithoutEmail(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Enabled = false
	cfg.AllGroups = true
	cfg.EmailOnHit = false
	cfg.HitRetentionDays = 7
	cfg.CyberPolicyExcludeFromBanCount = true
	repo := &cyberEvidenceRepo{}
	svc := &ContentModerationService{repo: repo, settingRepo: &cyberEvidenceSettings{}, emailService: &EmailService{}}
	svc.runtimeSnapshot.Store(&contentModerationRuntimeSnapshot{riskControlEnabled: true, config: cfg, loadedAt: time.Now()})
	svc.RecordCyberPolicyEvent(context.Background(), CyberPolicyRecordInput{RequestID: "test", UserID: 1, UserEmail: "test@example.com", Model: "gpt-6.2-astra", UpstreamStatus: 400, UpstreamMessage: `echo {"password":"abc"}`, UpstreamBody: `{"error":{"code":"cyber_policy","message":"secret echo"},"password":"abc","id_token":"xyz"}`, Evidence: BuildCyberEvidence([]byte(`{"input":"triggering prompt"}`))})
	if len(repo.logs) != 1 {
		t.Fatalf("logs=%d", len(repo.logs))
	}
	log := repo.logs[0]
	if log.Error != "code=cyber_policy; upstream_status=400" {
		t.Fatalf("free-form upstream content retained: %q", log.Error)
	}
	if !log.Flagged || log.Action != ContentModerationActionCyberPolicy || log.EmailSent || log.AutoBanned {
		t.Fatalf("unexpected effects: %+v", log)
	}
	if log.InputExcerpt != "triggering prompt" || log.EngineMeta.CyberEvidence == nil {
		t.Fatal("missing evidence")
	}
	expires, err := time.Parse(time.RFC3339Nano, log.EngineMeta.CyberEvidence.ExpiresAt)
	if err != nil || time.Until(expires) < 167*time.Hour || time.Until(expires) > 169*time.Hour {
		t.Fatal("invalid expiry")
	}
	// An empty EmailService would fail if the disabled-email gate were bypassed.
	svc.runtimeSnapshot.Store(&contentModerationRuntimeSnapshot{riskControlEnabled: false, config: cfg, loadedAt: time.Now()})
	svc.RecordCyberPolicyEvent(context.Background(), CyberPolicyRecordInput{UserID: 1})
	if len(repo.logs) != 1 {
		t.Fatal("risk-disabled event retained")
	}
}

func TestCyberEvidenceSingleObjectAndRedactionBeforeTruncation(t *testing.T) {
	secret := "PRIVATE_PASSWORD_" + strings.Repeat("x", 300)
	text := strings.Repeat("public text ", 2970) + `{"password":"` + secret + `"}` + strings.Repeat(" tail", 400)
	body, _ := json.Marshal(map[string]any{"input": map[string]any{"role": "user", "content": text}})
	evidence := BuildCyberEvidence(body)
	if evidence == nil || len(evidence.Messages) != 1 {
		t.Fatal("single object input lost")
	}
	raw, _ := json.Marshal(evidence)
	if strings.Contains(string(raw), "PRIVATE_PASSWORD") {
		t.Fatal("secret split across boundary")
	}
	if !evidence.Truncated || len(raw) > maxCyberEvidenceBytes {
		t.Fatal("budget not applied")
	}
	e := BuildCyberEvidence([]byte(`{"input":{"role":"user","content":"{\"password\":\"abc\"}"}}`))
	if e == nil || strings.Contains(e.Messages[0].Text, "abc") {
		t.Fatal("quoted short secret retained")
	}
}

func TestCyberEvidenceExplicitShortCredentialValues(t *testing.T) {
	for _, key := range []string{"password", "token", "id_token", "session_token", "access_token", "refresh_token", "set-cookie", "authorization", "client_secret"} {
		for _, value := range []string{"abc", "1234", "7"} {
			for _, text := range []string{key + "=" + value, key + ": " + value, "{\"" + key + "\":" + value + "}", "prefix " + key + "='" + value + "' suffix", key + "=\"" + value + "\""} {
				out := redactCyberEvidenceText(text)
				if strings.Contains(out, value) {
					t.Fatalf("explicit credential retained: %q -> %q", text, out)
				}
				if !strings.Contains(out, "[redacted]") && !strings.Contains(out, "[已脱敏]") {
					t.Fatalf("missing replacement: %q", out)
				}
			}
		}
	}
	text := `{"password":1234,"token":"abc","messages":"context retained"}`
	out := redactCyberEvidenceText(text)
	if strings.Contains(out, "1234") || strings.Contains(out, "abc") || !strings.Contains(out, "context retained") {
		t.Fatal(out)
	}
	if got := redactCyberEvidenceText(out); got != out {
		t.Fatalf("redaction not idempotent: %q -> %q", out, got)
	}
	// Explicit keys only: counters and ordinary words are not credentials.
	for _, text := range []string{"token_count=1234", "password_hint=abc", "mytoken=abc"} {
		if got := redactCyberEvidenceText(text); got != text {
			t.Fatalf("noncredential key changed: %q -> %q", text, got)
		}
	}
}

func TestCyberEvidenceQuotedCredentialVariants(t *testing.T) {
	for _, key := range []string{"password", "id_token", "id-token", "session_token", "session-token", "session", "set-cookie", "set_cookie", "cookie", "access_token", "refresh_token", "authorization", "bearer", "client_secret", "private_key"} {
		for _, quote := range []string{"\"", "'"} {
			text := quote + key + quote + ": " + quote + "abc" + quote
			out := redactCyberEvidenceText(text)
			if strings.Contains(out, "abc") {
				t.Fatalf("credential retained for %q: %q", key, out)
			}
			// Truncated/malformed quoted values fail closed, rather than leaking the tail.
			out = redactCyberEvidenceText(quote + key + quote + ": " + quote + "abc")
			if strings.Contains(out, "abc") {
				t.Fatalf("unterminated credential retained for %q: %q", key, out)
			}
		}
	}
}
