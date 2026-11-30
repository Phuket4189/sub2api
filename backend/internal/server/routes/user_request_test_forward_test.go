package routes

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type forwardRouteSettings struct{ service.SettingRepository }

func (forwardRouteSettings) GetValue(_ context.Context, key string) (string, error) {
	switch key {
	case service.SettingKeyAdminAPIKey:
		return "instance-test-key", nil
	case service.SettingKeyUserRequestTestForward:
		return "{}", nil
	default:
		return "", service.ErrSettingNotFound
	}
}

type forwardRouteUsers struct {
	service.UserRepository
	admin service.User
}

func (r forwardRouteUsers) GetByID(context.Context, int64) (*service.User, error) {
	return &r.admin, nil
}
func (r forwardRouteUsers) GetUserAvatar(context.Context, int64) (*service.UserAvatar, error) {
	return nil, nil
}
func (r forwardRouteUsers) GetFirstAdmin(context.Context) (*service.User, error) {
	return &r.admin, nil
}

type forwardScopedKeys struct {
	service.ScopedAdminKeyRepository
	keys map[string]*service.ScopedAdminKey
}

func (r forwardScopedKeys) InsertScopedAdminKey(_ context.Context, key *service.ScopedAdminKey) error {
	r.keys[key.ID] = key
	return nil
}
func (r forwardScopedKeys) GetScopedAdminKey(_ context.Context, id string) (*service.ScopedAdminKey, error) {
	return r.keys[id], nil
}
func (r forwardScopedKeys) TouchScopedAdminKey(context.Context, string, string, time.Time, string, time.Time) error {
	return nil
}

func TestUserRequestTestForwardAdminAccess(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("SUB2API_TEST_FORWARD_STORAGE_DIR", t.TempDir())
	repo := forwardRouteSettings{}
	s := service.NewUserRequestTestForwardService(repo)
	defer s.Stop()
	cfg := &config.Config{}
	cfg.JWT.Secret = "test-only-jwt-signing-key"
	cfg.JWT.ExpireHour = 1
	settings := service.NewSettingService(repo, cfg)
	settings.SetScopedAdminKeyRepository(forwardScopedKeys{keys: map[string]*service.ScopedAdminKey{}})
	u := forwardRouteUsers{admin: service.User{ID: 1, Role: service.RoleAdmin, Status: service.StatusActive}}
	users := service.NewUserService(u, repo, nil, nil)
	auth := service.NewAuthService(nil, u, nil, nil, cfg, settings, nil, nil, nil, nil, nil, nil, nil)
	jwt, err := auth.GenerateToken(t.Context(), &u.admin)
	require.NoError(t, err)
	createKey := func(full bool) string {
		t.Helper()
		key, _, err := settings.CreateScopedAdminKey(t.Context(), service.ScopedAdminKeyInput{Name: "test", Enabled: true, ConfirmFullAccess: full, Policy: adminaccess.Policy{FullAccess: full, GlobalPermissions: []string{"system.read"}}}, 1)
		require.NoError(t, err)
		return key
	}
	restricted, full := createKey(false), createKey(true)
	r := gin.New()
	g := r.Group("/api/v1/admin", gin.HandlerFunc(middleware.NewAdminAuthMiddleware(auth, users, settings, nil)))
	registerTestForwardRoutes(g, admin.NewUserRequestTestForwardHandler(s))
	request := func(method, path, header, credential string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		if header != "" {
			req.Header.Set(header, credential)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	require.Len(t, r.Routes(), 8)
	for _, route := range r.Routes() {
		require.Equal(t, 401, request(route.Method, route.Path, "", "").Code, route.Path)
		require.Equal(t, 403, request(route.Method, route.Path, "x-api-key", restricted).Code, route.Path)
	}
	for _, cred := range [][2]string{{"Authorization", "Bearer " + jwt}, {"x-api-key", "instance-test-key"}, {"x-api-key", full}} {
		w := request("GET", "/api/v1/admin/test-forward/config", cred[0], cred[1])
		require.Equal(t, 200, w.Code, w.Body.String())
		require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
	}
}
