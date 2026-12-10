package routes

import (
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type deskSpy struct{ calls int }

func (s *deskSpy) List(c *gin.Context)                     { s.calls++; c.Status(204) }
func (s *deskSpy) OAuthStart(c *gin.Context)               { s.List(c) }
func (s *deskSpy) OAuthFinish(c *gin.Context)              { s.List(c) }
func (s *deskSpy) Check(c *gin.Context)                    { s.List(c) }
func (s *deskSpy) Refresh(c *gin.Context)                  { s.List(c) }
func (s *deskSpy) Publish(c *gin.Context)                  { s.List(c) }
func (s *deskSpy) PlatformCredentials(c *gin.Context)      { s.List(c) }
func (s *deskSpy) SavePlatformCredential(c *gin.Context)   { s.List(c) }
func (s *deskSpy) DeletePlatformCredential(c *gin.Context) { s.List(c) }
func (s *deskSpy) SyncPlatformProjects(c *gin.Context)     { s.List(c) }
func (s *deskSpy) CreateProjectKey(c *gin.Context)         { s.List(c) }
func (s *deskSpy) DeskQuota(c *gin.Context)                { s.List(c) }
func (s *deskSpy) ClaimDeskQuota(c *gin.Context)           { s.List(c) }
func (s *deskSpy) UpdateIntakeLedger(c *gin.Context)       { s.List(c) }
func (s *deskSpy) RefreshIntakeQuota(c *gin.Context)       { s.List(c) }

func TestDeskRoutesEnforceInteractiveAdminAndStepUp(t *testing.T) {
	for _, tt := range []struct {
		role, method string
		actor        int64
		allowed      bool
	}{
		{"admin", "jwt", 9, true}, {"super_admin", "jwt", 9, true}, {"user", "jwt", 9, false},
		{"observer", "jwt", 9, false}, {"admin", "admin_api_key", 9, false}, {"super_admin", "", 9, false}, {"admin", "jwt", 0, false},
	} {
		t.Run(tt.role+tt.method, func(t *testing.T) {
			r := gin.New()
			g := r.Group("/admin", func(c *gin.Context) {
				c.Set(string(middleware.ContextKeyUserRole), tt.role)
				c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: tt.actor})
				c.Set("auth_method", tt.method)
			})
			spy := new(deskSpy)
			granted := false
			registerAccountDeskRoutes(g, spy, func(c *gin.Context) {
				if !granted {
					c.AbortWithStatus(403)
				}
			})
			request := func(method, path string) int {
				w := httptest.NewRecorder()
				r.ServeHTTP(w, httptest.NewRequest(method, "/admin/account-desk"+path, nil))
				require.Contains(t, w.Header().Get("Cache-Control"), "no-store")
				return w.Code
			}
			want := 403
			if tt.allowed {
				want = 204
			}
			require.Equal(t, want, request("GET", ""))
			for _, mutation := range []struct{ method, path string }{
				{"POST", "/oauth/start"}, {"POST", "/oauth/finish"}, {"POST", "/1/check"},
				{"POST", "/1/refresh"}, {"POST", "/1/publish"},
				{"PATCH", "/intake/ledger"}, {"POST", "/intake/1/quota"},
			} {
				before := spy.calls
				granted = false
				require.Equal(t, 403, request(mutation.method, mutation.path))
				require.Equal(t, before, spy.calls)
				granted = true
				require.Equal(t, want, request(mutation.method, mutation.path))
				if tt.allowed {
					require.Equal(t, 400, request(mutation.method, mutation.path+"?code=fixture"))
				} else {
					require.Equal(t, before, spy.calls)
				}
			}
		})
	}
}
