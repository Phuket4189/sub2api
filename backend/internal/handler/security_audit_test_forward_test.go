package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/securityaudit"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type auditForwardSettings struct {
	service.SettingRepository
	config string
}

func (r auditForwardSettings) GetValue(context.Context, string) (string, error) { return r.config, nil }

type auditForwardLegacy struct{ d *securityaudit.LegacyDecision }

func (l auditForwardLegacy) Check(context.Context, securityaudit.Request) (*securityaudit.LegacyDecision, error) {
	return l.d, nil
}

type auditForwardPrompt struct{ securityaudit.PromptEngine }

func (auditForwardPrompt) EffectiveMode() securityaudit.Mode { return securityaudit.ModeBlocking }
func (auditForwardPrompt) Evaluate(context.Context, securityaudit.Request) (*securityaudit.PromptDecision, error) {
	return &securityaudit.PromptDecision{Kind: securityaudit.DecisionBlock}, nil
}

type auditForwardKeywords struct {
	service.SecurityPolicyRepository
}

func (auditForwardKeywords) ListKeywords(context.Context, *int64, bool) ([]service.SecurityPolicyKeyword, error) {
	return []service.SecurityPolicyKeyword{{ID: 1, Keyword: "test-marker", Enabled: true}}, nil
}

func TestSecurityAuditTestForwardDecisions(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name                  string
		legacy                *securityaudit.LegacyDecision
		prompt                securityaudit.PromptEngine
		groupBlock, compliant bool
	}{
		{name: "legacy_block", legacy: &securityaudit.LegacyDecision{Blocked: true, Action: "reject", Message: "policy block", ErrorCode: "blocked", StatusCode: 403}},
		{name: "legacy_flag", legacy: &securityaudit.LegacyDecision{Allowed: true, Flagged: true, Action: "flag", Message: "flagged"}},
		{name: "prompt_block", prompt: auditForwardPrompt{}},
		{name: "group_policy_block", groupBlock: true},
		{name: "allow", compliant: true},
		{name: "no_coordinator_or_legacy", compliant: true},
		{name: "direct_legacy_fallback", compliant: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SUB2API_TEST_FORWARD_NORMAL_RETENTION_DAYS", "2")
			dir := t.TempDir()
			received := make(chan service.TestForwardRecord, 2)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var event service.TestForwardRecord
				_ = json.NewDecoder(r.Body).Decode(&event)
				received <- event
				w.WriteHeader(204)
			}))
			defer srv.Close()
			cfg, _ := json.Marshal(map[string]any{"local_storage_dir": dir, "forward_enabled": true, "target_url": srv.URL, "retention_enabled": true, "retain_normal_enabled": true})
			svc := service.NewUserRequestTestForwardService(auditForwardSettings{config: string(cfg)})
			defer svc.Stop()
			newContext := func() *gin.Context {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequestWithContext(context.WithValue(t.Context(), ctxkey.RequestID, "req-test"), "POST", "/v1/responses", nil)
				return c
			}
			var policy *service.SecurityPolicyService
			if tc.groupBlock {
				policy = service.NewSecurityPolicyService(nil, auditForwardKeywords{}, nil, nil, nil, nil, nil)
			}
			coord := securityaudit.NewCoordinator(auditForwardLegacy{tc.legacy}, tc.prompt)
			var direct *service.ContentModerationService
			if tc.name == "direct_legacy_fallback" {
				coord = nil
				direct = service.NewContentModerationService(nil, nil, nil, nil, nil, nil, nil, nil)
			} else if tc.name == "no_coordinator_or_legacy" {
				coord = nil
			}
			id := int64(9)
			key := &service.APIKey{ID: 5, Name: "key", User: &service.User{Username: "user", Email: "user@example.invalid"}, GroupID: &id, Group: &service.Group{ID: id, Name: "group", Platform: "openai", SecurityPolicyEnabled: tc.groupBlock}}
			body := []byte(`{"input":"hello test-marker"}`)
			subject := middleware.AuthSubject{UserID: 4}
			// Compare with an unobserved evaluation on an independent HTTP request.
			expected := runSecurityAudit(newContext(), nil, coord, direct, key, subject, service.ContentModerationProtocolOpenAIResponses, "model", body, "http", policy, nil)
			c := newContext()
			h := &OpenAIGatewayHandler{securityAuditCoordinator: coord, contentModerationService: direct, securityPolicyService: policy, userRequestTestForward: svc}
			got := h.checkSecurityAudit(c, nil, key, subject, service.ContentModerationProtocolOpenAIResponses, "model", body)
			require.Equal(t, expected, got)
			if tc.groupBlock {
				require.NotNil(t, got)
				require.Equal(t, service.SecurityPolicyErrorCodeViolation, got.ErrorCode)
			}
			if got != nil && got.AllowNextStage {
				require.Nil(t, h.checkSecurityAudit(c, nil, key, subject, service.ContentModerationProtocolOpenAIResponses, "model", body))
			}
			var event service.TestForwardRecord
			select {
			case event = <-received:
			case <-time.After(2 * time.Second):
				t.Fatal("missing async delivery")
			}
			require.Equal(t, tc.compliant, event.Compliance.Compliant)
			category := "non_compliant"
			if tc.compliant {
				category = "normal"
			}
			require.Equal(t, category, event.Category)
			require.Equal(t, "req-test", event.RequestID)
			require.NotEmpty(t, event.EnforcementID)
			require.Equal(t, "user", event.Username)
			require.Equal(t, "user@example.invalid", event.UserEmail)
			require.Equal(t, id, *event.GroupID)
			require.Equal(t, "key", event.APIKeyName)
			require.Equal(t, "group", event.GroupName)
			require.Equal(t, "openai", event.Provider)
			require.Equal(t, "http", event.Stage)
			require.Equal(t, string(body), event.RawBody)
			require.Eventually(t, func() bool { st, e := svc.Status(); return e == nil && st.NormalSaved+st.NonCompliantSaved == 1 }, 2*time.Second, time.Millisecond)
			svc.Stop()
			st, err := svc.Status()
			require.NoError(t, err)
			require.Equal(t, uint64(1), st.TotalObserved)
			require.Equal(t, uint64(1), st.ForwardSucceeded)
			path := filepath.Join(dir, category, event.RecordedAt.Local().Format(time.DateOnly)+".jsonl")
			require.FileExists(t, path)
			old := filepath.Join(dir, category, time.Now().AddDate(0, 0, -40).Format(time.DateOnly)+".jsonl")
			require.NoError(t, os.Rename(path, old))
			_, err = svc.Cleanup(t.Context())
			require.NoError(t, err)
			if tc.compliant {
				require.NoFileExists(t, old)
			} else {
				require.FileExists(t, old)
			}
		})
	}
}

func TestSecurityAuditTestForwardWebSocketTurns(t *testing.T) {
	cfg, _ := json.Marshal(map[string]any{"local_storage_dir": t.TempDir(), "retention_enabled": true, "retain_normal_enabled": true})
	s := service.NewUserRequestTestForwardService(auditForwardSettings{config: string(cfg)})
	defer s.Stop()
	h := &OpenAIGatewayHandler{securityAuditCoordinator: securityaudit.NewCoordinator(nil, nil), userRequestTestForward: s}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/v1/responses", nil)
	body := []byte(`{"input":"turn"}`)
	for i, stage := range []string{"first_turn", "subsequent_turn"} {
		c.Set(securityAuditWSTurnContextKey, i+1)
		one := h.checkSecurityAuditStage(c, nil, nil, middleware.AuthSubject{}, service.ContentModerationProtocolOpenAIResponses, "m", body, stage)
		two := h.checkSecurityAuditStage(c, nil, nil, middleware.AuthSubject{}, service.ContentModerationProtocolOpenAIResponses, "m", body, stage)
		require.Equal(t, one, two)
		require.True(t, one.AllowNextStage)
	}
	s.Stop()
	p, err := s.Records(t.Context(), service.TestForwardQuery{Limit: 10})
	require.NoError(t, err)
	require.Len(t, p.Items, 2)
	require.NotEqual(t, p.Items[0].EnforcementID, p.Items[1].EnforcementID)
	require.NotEqual(t, p.Items[0].Stage, p.Items[1].Stage)
}

func TestSecurityAuditTestForwardClassification(t *testing.T) {
	for _, d := range []securityaudit.Decision{{Kind: securityaudit.DecisionAllow, AllowNextStage: false}, {Kind: securityaudit.DecisionAllow, AllowNextStage: true, Prompt: &securityaudit.PromptDecision{Kind: securityaudit.DecisionFlag}}, {Kind: securityaudit.DecisionUnavailable}, {Kind: securityaudit.DecisionInvalid}} {
		require.False(t, testForwardAuditRecord(securityaudit.Request{}, &d).Compliance.Compliant)
	}
}
