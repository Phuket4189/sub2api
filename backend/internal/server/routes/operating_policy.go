package routes

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func registerOperatingPolicyAdmin(admin *gin.RouterGroup, settings *service.SettingService) {
	admin.GET("/settings/operating-policy", func(c *gin.Context) {
		p, err := settings.GetOperatingPolicy(c.Request.Context())
		if err != nil {
			response.Error(c, 503, "运营策略读取失败")
			return
		}
		c.Header("Cache-Control", "no-store")
		response.Success(c, p)
	})
	admin.PUT("/settings/operating-policy", func(c *gin.Context) {
		var p service.OperatingPolicy
		if err := c.ShouldBindJSON(&p); err != nil {
			response.BadRequest(c, "运营策略格式无效")
			return
		}
		if err := settings.SaveOperatingPolicy(c.Request.Context(), p); err != nil {
			response.ErrorFrom(c, err)
			return
		}
		response.Success(c, p)
	})
}
func registerOperatingPolicyPublic(v1 *gin.RouterGroup, settings *service.SettingService) {
	v1.GET("/operating-policy/public", func(c *gin.Context) {
		p, err := settings.GetOperatingPolicy(c.Request.Context())
		if err != nil {
			response.Error(c, 503, "运营策略暂不可用")
			return
		}
		c.Header("Cache-Control", "no-store")
		response.Success(c, gin.H{"mode": p.Mode, "region_source": p.RegionSource, "fixed_region": p.FixedRegion, "message": p.Message, "temporary_locale_rule": p.RegionSource == "user_locale", "retry_after": 0})
	})
}
func registerOperatingPolicyUser(auth *gin.RouterGroup, keys *service.APIKeyService, settings *service.SettingService) {
	summary := func(c *gin.Context) {
		subject, ok := middleware.GetAuthSubjectFromContext(c)
		if !ok {
			response.Unauthorized(c, "User not authenticated")
			return
		}
		out, err := keys.OperatingSummary(c.Request.Context(), subject.UserID)
		if err != nil {
			response.Error(c, 503, "运营策略读取失败")
			return
		}
		c.Header("Cache-Control", "no-store")
		response.Success(c, out)
	}
	auth.GET("/operating-policy", summary)
	auth.PUT("/operating-policy/locale", func(c *gin.Context) {
		subject, ok := middleware.GetAuthSubjectFromContext(c)
		if !ok {
			response.Unauthorized(c, "User not authenticated")
			return
		}
		var req struct {
			Locale string `json:"locale"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.BadRequest(c, "locale must be zh or en")
			return
		}
		if err := settings.SaveOperatingLocale(c.Request.Context(), subject.UserID, req.Locale); err != nil {
			response.ErrorFrom(c, err)
			return
		}
		summary(c)
	})
}
