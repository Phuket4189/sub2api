package middleware

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type testForwardAuditRepo struct {
	service.AuditLogRepository
	entries []*service.AuditLog
}

func (r *testForwardAuditRepo) BatchInsert(_ context.Context, entries []*service.AuditLog) (int64, error) {
	r.entries = append(r.entries, entries...)
	return int64(len(entries)), nil
}

func TestUserRequestTestForwardAuditOmission(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &testForwardAuditRepo{}
	audit := service.NewAuditLogService(repo, nil)
	audit.Start()
	defer audit.Stop()
	r := gin.New()
	r.Use(gin.HandlerFunc(NewAuditLogMiddleware(audit)))
	for _, tc := range []struct{ method, path, body string }{{"PUT", "config", `{"auth_token":"private-token","guardrail_api_key":"private-key"}`}, {"POST", "send", `{"prompt":"private-prompt"}`}, {"POST", "guardrail/probe", `{"guardrail_api_key":"private-probe-key"}`}} {
		path := "/api/v1/admin/test-forward/" + tc.path
		r.Handle(tc.method, path, func(c *gin.Context) {
			b, err := io.ReadAll(c.Request.Body)
			require.NoError(t, err)
			require.Equal(t, tc.body, string(b))
			c.Status(204)
		})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, path, strings.NewReader(tc.body)))
		require.Equal(t, 204, w.Code)
	}
	audit.Stop()
	require.Len(t, repo.entries, 3)
	for _, entry := range repo.entries {
		require.Equal(t, "<credential-bearing body omitted>", entry.RequestBody)
		require.NotEmpty(t, entry.Action)
		require.Empty(t, entry.Extra)
	}
}
