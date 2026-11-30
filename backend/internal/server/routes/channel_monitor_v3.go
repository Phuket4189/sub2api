package routes

import (
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// registerChannelMonitorV3Routes keeps editing and previewing available in any
// mode so a site can be prepared before switching. The preview has data
// whenever the passive aggregation runs (v2 or v3).
func registerChannelMonitorV3Routes(admin *gin.RouterGroup, h *handler.Handlers, settingService *service.SettingService) {
	admin.PUT("/channel-monitor-mode", h.ChannelMonitorV3.SetMode)
	monitor := admin.Group("/channel-monitor-v3")
	monitor.Use(channelMonitorAdminFeatureGuard(settingService))
	{
		monitor.GET("/settings", h.ChannelMonitorV3.GetSettings)
		monitor.PUT("/config", h.ChannelMonitorV3.UpdateConfig)
		monitor.PUT("/idle-probe", h.ChannelMonitorV3.UpdateIdleProbe)
		monitor.POST("/categories", h.ChannelMonitorV3.CreateCategory)
		monitor.PUT("/categories/:id", h.ChannelMonitorV3.UpdateCategory)
		monitor.DELETE("/categories/:id", h.ChannelMonitorV3.DeleteCategory)
		monitor.POST("/components", h.ChannelMonitorV3.CreateComponent)
		monitor.PUT("/components/:id", h.ChannelMonitorV3.UpdateComponent)
		monitor.DELETE("/components/:id", h.ChannelMonitorV3.DeleteComponent)
		monitor.POST("/reorder", h.ChannelMonitorV3.Reorder)
		monitor.GET("/status", h.ChannelMonitorV3.Status)
		monitor.GET("/incidents", h.ChannelMonitorV3.Incidents)
	}
}
func channelMonitorModeV3Guard(settingService *service.SettingService) gin.HandlerFunc {
	return channelMonitorModeGuard(settingService, service.ChannelMonitorRuntime.V3Active)
}
func channelMonitorModeGuard(settingService *service.SettingService, allowed func(service.ChannelMonitorRuntime) bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if settingService == nil {
			response.ErrorFrom(c, service.ErrChannelMonitorDisabled)
			c.Abort()
			return
		}
		rt := settingService.GetChannelMonitorRuntime(c.Request.Context())
		if !rt.Enabled {
			response.ErrorFrom(c, service.ErrChannelMonitorDisabled)
			c.Abort()
			return
		}
		if !allowed(rt) {
			response.ErrorFrom(c, service.ErrChannelMonitorModeMismatch)
			c.Abort()
			return
		}
		c.Next()
	}
}
