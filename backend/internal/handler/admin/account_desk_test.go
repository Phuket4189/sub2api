package admin

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAccountDeskRejectsNonAdminSessions(t *testing.T) {
	for _, tc := range []struct {
		method, role, sid string
		scoped, observer  bool
	}{{"jwt", "observer", "sid", false, false}, {"admin_api_key", "admin", "sid", false, false}, {"jwt", "admin", "", false, false}, {"jwt", "super_admin", "sid", true, false}, {"jwt", "admin", "sid", false, true}} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "/admin/account-desk", nil)
		c.Set("auth_method", tc.method)
		c.Set(string(middleware.ContextKeyUserRole), tc.role)
		c.Set(middleware.ContextKeySessionID, tc.sid)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 42})
		if tc.scoped {
			c.Request = c.Request.WithContext(adminaccess.WithPrincipal(c.Request.Context(), &adminaccess.Principal{}))
		}
		if tc.observer {
			c.Request = c.Request.WithContext(service.WithObserverScope(c.Request.Context(), nil))
		}
		NewAccountDeskHandler(nil).List(c)
		require.Equal(t, 403, w.Code)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	}
}

func TestAccountDeskRejectsRawCredentialImport(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/admin/account-desk/oauth/finish", strings.NewReader(`{"session_id":"s","code":"test","state":"s","refresh_token":"never-reflect-me"}`))
	c.Set("auth_method", "jwt")
	c.Set(string(middleware.ContextKeyUserRole), "admin")
	c.Set(middleware.ContextKeySessionID, "sid")
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 42})
	NewAccountDeskHandler(nil).OAuthFinish(c)
	require.Equal(t, 400, w.Code)
	require.NotContains(t, w.Body.String(), "never-reflect-me")
}
