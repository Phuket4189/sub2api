package routes

import (
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type deskOperations interface {
	List(*gin.Context)
	OAuthStart(*gin.Context)
	OAuthFinish(*gin.Context)
	Check(*gin.Context)
	Refresh(*gin.Context)
	Publish(*gin.Context)
	PlatformCredentials(*gin.Context)
	SavePlatformCredential(*gin.Context)
	DeletePlatformCredential(*gin.Context)
	SyncPlatformProjects(*gin.Context)
	CreateProjectKey(*gin.Context)
	DeskQuota(*gin.Context)
	ClaimDeskQuota(*gin.Context)
	UpdateIntakeLedger(*gin.Context)
	RefreshIntakeQuota(*gin.Context)
}

// Staging credentials is an interactive administrator operation, even on sites
// that allow machine keys for other admin APIs or have disabled step-up.
func registerAccountDeskRoutes(admin *gin.RouterGroup, h deskOperations, stepUp gin.HandlerFunc) {
	desk := admin.Group("/account-desk", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		c.Header("Referrer-Policy", "no-referrer")
		actor, ok := middleware.GetAuthSubjectFromContext(c)
		role, _ := middleware.GetUserRoleFromContext(c)
		if !ok || actor.UserID <= 0 || !service.IsAdminRole(role) || c.GetString("auth_method") != service.AuditAuthMethodJWT || adminaccess.RestrictedFromContext(c.Request.Context()) != nil {
			response.Forbidden(c, "Interactive administrator session required")
			c.Abort()
			return
		}
		// The shared web client appends a single timezone query parameter to
		// every GET. Reads ignore it; mutations must carry no query at all.
		if c.Request.URL.RawQuery != "" && c.Request.Method != http.MethodGet {
			response.BadRequest(c, "Send action parameters in the JSON body")
			c.Abort()
		}
	})
	desk.GET("", h.List)
	if stepUp == nil {
		stepUp = func(c *gin.Context) {
			response.Forbidden(c, "Sensitive session verification unavailable")
			c.Abort()
		}
	}
	desk.POST("/oauth/start", stepUp, h.OAuthStart)
	desk.POST("/oauth/finish", stepUp, h.OAuthFinish)
	desk.POST("/:id/check", stepUp, h.Check)
	desk.POST("/:id/refresh", stepUp, h.Refresh)
	desk.POST("/:id/publish", stepUp, h.Publish)

	// Platform administration. Reading the ledger needs only the desk gate;
	// every change additionally needs the shared step-up.
	desk.GET("/platform", h.PlatformCredentials)
	desk.PUT("/platform/credentials", stepUp, h.SavePlatformCredential)
	desk.DELETE("/platform/credentials/:id", stepUp, h.DeletePlatformCredential)
	desk.POST("/platform/credentials/:id/projects/sync", stepUp, h.SyncPlatformProjects)
	desk.POST("/platform/keys", stepUp, h.CreateProjectKey)

	// Subscription usage and reset-credit consumption for one staged entry.
	desk.GET("/:id/quota", h.DeskQuota)
	desk.POST("/:id/quota/claim", stepUp, h.ClaimDeskQuota)

	// Ledger columns and per-record usage refresh.
	desk.PATCH("/intake/ledger", stepUp, h.UpdateIntakeLedger)
	desk.POST("/intake/:id/quota", stepUp, h.RefreshIntakeQuota)
}
