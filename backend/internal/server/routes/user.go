package routes

import (
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// NativeRouteDependencies keeps the private platform gateways and hierarchy
// services available when official routes are mounted in an internal MCP router.
// Tests/limited routers may omit them; the production router always supplies all.
type NativeRouteDependencies struct {
	Engine            *gin.Engine
	APIKeyService     *service.APIKeyService
	CompositeResolver *service.CompositeRouteResolver
	UserService       *service.UserService
}

// RegisterUserRoutes 注册用户相关路由（需要认证）
func RegisterUserRoutes(
	v1 *gin.RouterGroup,
	h *handler.Handlers,
	jwtAuth middleware.JWTAuthMiddleware,
	auditLog middleware.AuditLogMiddleware,
	settingService *service.SettingService,
	panelRateLimiter *middleware.PanelRateLimiter,
	native ...NativeRouteDependencies,
) {
	var dependencies NativeRouteDependencies
	if len(native) > 0 {
		dependencies = native[0]
	}
	engine, apiKeyService, compositeResolver := dependencies.Engine, dependencies.APIKeyService, dependencies.CompositeResolver
	if apiKeyService != nil {
		apiKeyService.ConfigureOperatingPolicy(settingService)
	}
	registerOperatingPolicyPublic(v1, settingService)
	authenticated := v1.Group("")
	authenticated.Use(gin.HandlerFunc(jwtAuth))
	authenticated.Use(middleware.BackendModeUserGuard(settingService))
	// 面板全局按用户限流：防止单个账号高频刷接口打爆数据库
	authenticated.Use(panelRateLimiter.Global())
	// 用户管理面变更类操作入审计（含 TOTP 启用/禁用、step-up 验证、密码修改等安全事件）
	authenticated.Use(gin.HandlerFunc(auditLog))
	authenticated.Use(middleware.UserAgreementGuard(settingService))
	registerUserAgreementRoutes(authenticated, settingService)
	registerAccountCapabilityRoutes(authenticated, h)
	handler.RegisterVideoStudioRoutes(authenticated, h, engine)
	registerOperatingPolicyUser(authenticated, apiKeyService, settingService)
	if h.Gacha != nil {
		g := authenticated.Group("/gacha")
		g.GET("", h.Gacha.State)
		g.GET("/history", h.Gacha.History)
		g.POST("/draw", h.Gacha.Draw)
		g.GET("/inventory", h.Gacha.Inventory)
		g.POST("/inventory/merge", h.Gacha.MergeInventory)
		g.POST("/inventory/:id/activate", h.Gacha.ActivateInventory)
		g.POST("/inventory/:id/extend", h.Gacha.ExtendInventory)
	}
	{
		// 用户接口
		user := authenticated.Group("/user")
		{
			user.GET("/profile", h.User.GetProfile)
			if h.MCPOAuth != nil {
				user.GET("/mcp/config", h.MCPOAuth.ConnectionConfig)
				user.GET("/mcp/grants", h.MCPOAuth.ListGrants)
				user.DELETE("/mcp/grants/:id", h.MCPOAuth.RevokeGrant)
				user.GET("/mcp/authorize", h.MCPOAuth.Preview)
				user.POST("/mcp/authorize", h.MCPOAuth.Decide)
			}
			user.PUT("/password", h.User.ChangePassword)
			user.PUT("", h.User.UpdateProfile)
			user.GET("/aff", h.User.GetAffiliate)
			user.POST("/aff/transfer", h.User.TransferAffiliateQuota)
			user.POST("/account-bindings/email/send-code", h.User.SendEmailBindingCode)
			user.POST("/account-bindings/email", h.User.BindEmailIdentity)
			user.DELETE("/account-bindings/:provider", h.User.UnbindIdentity)
			user.POST("/auth-identities/bind/start", h.User.StartIdentityBinding)
			user.GET("/api-keys/:id/usage/daily", panelRateLimiter.Heavy(), h.Usage.GetMyAPIKeyDailyUsage)
			user.GET("/platform-quotas", h.User.GetMyPlatformQuotas)

			// 通知邮箱管理
			notifyEmail := user.Group("/notify-email")
			{
				notifyEmail.POST("/send-code", h.User.SendNotifyEmailCode)
				notifyEmail.POST("/verify", h.User.VerifyNotifyEmail)
				notifyEmail.PUT("/toggle", h.User.ToggleNotifyEmail)
				notifyEmail.DELETE("", h.User.RemoveNotifyEmail)
			}

			// TOTP 双因素认证
			totp := user.Group("/totp")
			{
				totp.GET("/status", h.Totp.GetStatus)
				totp.GET("/verification-method", h.Totp.GetVerificationMethod)
				totp.POST("/send-code", h.Totp.SendVerifyCode)
				totp.POST("/setup", h.Totp.InitiateSetup)
				totp.POST("/enable", h.Totp.Enable)
				totp.POST("/disable", h.Totp.Disable)
				// 敏感操作二次验证：授予当前会话一段时间的 step-up 权限
				totp.POST("/step-up", h.Totp.StepUp)
			}

			passkeys := user.Group("/passkeys")
			{
				passkeys.GET("", h.Passkey.List)
				passkeys.POST("/register/begin", h.Passkey.BeginRegistration)
				passkeys.POST("/register/finish", h.Passkey.FinishRegistration)
				passkeys.PATCH("/:id", h.Passkey.Rename)
				passkeys.DELETE("/:id", h.Passkey.Delete)
			}
		}

		// API Key管理
		keys := authenticated.Group("/keys")
		{
			keys.GET("", h.APIKey.List)
			keys.GET("/:id", h.APIKey.GetByID)
			keys.POST("", h.APIKey.Create)
			keys.PUT("/:id", h.APIKey.Update)
			keys.DELETE("/:id", h.APIKey.Delete)
		}

		// Native workbench uses owned keys server-side, then dispatches through
		// the same API-key gateway as external clients (including billing).
		workbenchHandler := handler.NewImageWorkbenchHandler(apiKeyService, engine, compositeResolver)
		workbench := authenticated.Group("/image-workbench")
		{
			workbench.GET("/models", workbenchHandler.Models)
			workbench.POST("/generations", workbenchHandler.Generations)
			workbench.POST("/edits", workbenchHandler.Edits)
		}
		mediaHandler := handler.NewWorkbenchMediaHandler(apiKeyService, engine, compositeResolver, h.Gateway)
		media := authenticated.Group("/workbench")
		{
			media.GET("/models", mediaHandler.Models)
			media.POST("/videos", mediaHandler.CreateVideo)
			media.GET("/videos/:task_id", mediaHandler.VideoStatus)
			media.GET("/videos/:task_id/content", mediaHandler.VideoContent)
			media.POST("/chat/completions", mediaHandler.ChatCompletions)
		}

		// 用户可用分组（非管理员接口）
		groups := authenticated.Group("/groups")
		{
			groups.GET("/available", h.APIKey.GetAvailableGroups)
			groups.GET("/rates", h.APIKey.GetUserGroupRates)
		}

		// 用户可用渠道（非管理员接口）
		channels := authenticated.Group("/channels")
		{
			channels.GET("/available", h.AvailableChannel.List)
		}

		// 使用记录（聚合统计属重查询，叠加更严格的按用户限流）
		usage := authenticated.Group("/usage")
		usage.Use(panelRateLimiter.Heavy())
		{
			usage.GET("", h.Usage.List)
			usage.GET("/errors", h.Usage.ListErrors)
			usage.GET("/errors/:id", h.Usage.GetErrorDetail)
			usage.GET("/:id", h.Usage.GetByID)
			usage.GET("/:id/timing", h.Usage.ObserverTiming)
			usage.GET("/filter-options", h.Usage.ObserverFilterOptions)
			usage.GET("/stats", h.Usage.Stats)
			// User dashboard endpoints
			usage.GET("/dashboard/stats", h.Usage.DashboardStats)
			usage.GET("/dashboard/trend", h.Usage.DashboardTrend)
			usage.GET("/dashboard/models", h.Usage.DashboardModels)
			usage.GET("/dashboard/snapshot-v2", h.Usage.DashboardSnapshotV2)
			usage.POST("/dashboard/api-keys-usage", h.Usage.DashboardAPIKeysUsage)
		}

		// 公告（用户可见）
		announcements := authenticated.Group("/announcements")
		{
			announcements.GET("", h.Announcement.List)
			announcements.POST("/:id/read", h.Announcement.MarkRead)
		}

		// 工单
		tickets := authenticated.Group("/tickets")
		{
			tickets.GET("", h.Admin.Ticket.ListMine)
			tickets.POST("", h.Admin.Ticket.Create)
			tickets.GET("/:id", h.Admin.Ticket.GetMine)
			tickets.POST("/:id/replies", h.Admin.Ticket.ReplyMine)
			tickets.POST("/:id/close", h.Admin.Ticket.CloseMine)
		}

		// 账单：月账单与用量导出
		billing := authenticated.Group("/billing")
		{
			billing.GET("/statement", h.Admin.BillingExport.Statement)
			billing.GET("/export", h.Admin.BillingExport.Export)
			if h.Admin.Invoice != nil {
				invoice := billing.Group("/invoices")
				invoice.GET("/orders", h.Admin.Invoice.Orders)
				invoice.GET("/settings", h.Admin.Invoice.Settings)
				invoice.GET("/titles", h.Admin.Invoice.Titles)
				invoice.POST("/titles", h.Admin.Invoice.SaveTitle)
				invoice.DELETE("/titles/:id", h.Admin.Invoice.ArchiveTitle)
				invoice.POST("/reconcile", h.Admin.Invoice.Reconcile)
				invoice.GET("/sources", h.Admin.Invoice.Sources)
				invoice.GET("/order-marks", h.Admin.Invoice.OrderMarks)
				invoice.GET("/requests", h.Admin.Invoice.Requests)
				invoice.POST("/requests", h.Admin.Invoice.Apply)
				invoice.GET("/requests/:id/pdf", h.Admin.Invoice.PDF)
				invoice.POST("/requests/:id/cancel", h.Admin.Invoice.Cancel)
			}
		}

		// 卡密兑换
		redeem := authenticated.Group("/redeem")
		{
			redeem.POST("", h.Redeem.Redeem)
			redeem.GET("/history", h.Redeem.GetHistory)
		}

		// 用户订阅
		subscriptions := authenticated.Group("/subscriptions")
		{
			subscriptions.GET("", h.Subscription.List)
			subscriptions.GET("/active", h.Subscription.GetActive)
			subscriptions.GET("/progress", h.Subscription.GetProgress)
			subscriptions.GET("/summary", h.Subscription.GetSummary)
		}

		// 渠道监控（用户只读）
		monitors := authenticated.Group("/channel-monitors")
		{
			monitors.GET("", h.ChannelMonitor.List)
			monitors.GET("/:id/status", h.ChannelMonitor.GetStatus)
		}

		// 鹈鹕测智展示（用户只读；功能关闭时返回空画廊）
		showcase := authenticated.Group("/pelican-showcase")
		{
			showcase.GET("", h.PelicanShowcase.List)
			showcase.GET("/items/:id", h.PelicanShowcase.GetItem)
		}

		// 排行榜与赛季等级（用户只读；功能关闭时返回 enabled=false）
		leaderboard := authenticated.Group("/leaderboard")
		leaderboard.Use(panelRateLimiter.Heavy())
		{
			leaderboard.GET("", h.Leaderboard.Board)
			leaderboard.GET("/season", h.Leaderboard.Season)
		}

		// V2 passive views require feature on + mode=v2.
		monitorV2 := authenticated.Group("/channel-monitor-v2")
		monitorV2.Use(panelRateLimiter.Heavy())
		monitorV2.Use(channelMonitorModeV2Guard(settingService))
		{
			monitorV2.GET("/dimensions", h.ChannelMonitorV2.Dimensions)
			monitorV2.GET("/snapshot", h.ChannelMonitorV2.Snapshot)
			monitorV2.GET("/models", h.ChannelMonitorV2.Models)
			monitorV2.GET("/matrix", h.ChannelMonitorV2.Matrix)
			monitorV2.GET("/errors", h.ChannelMonitorV2.Errors)
			monitorV2.GET("/users", h.ChannelMonitorV2.Users)
		}
		if h.ChannelMonitorV3 != nil {
			monitorV3 := authenticated.Group("/channel-monitor-v3")
			monitorV3.Use(panelRateLimiter.Heavy())
			monitorV3.Use(channelMonitorModeV3Guard(settingService))
			monitorV3.GET("/status", h.ChannelMonitorV3.Status)
			monitorV3.GET("/incidents", h.ChannelMonitorV3.Incidents)
		}
	}
}
