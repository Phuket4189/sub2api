package handler

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type videoStudioKeys interface {
	GetByID(context.Context, int64) (*service.APIKey, error)
}
type videoStudioHandler struct {
	keys    videoStudioKeys
	gateway http.Handler
}

var videoStudioTaskPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)

func RegisterVideoStudioRoutes(r *gin.RouterGroup, h *Handlers, gateway http.Handler) {
	if h.APIKey == nil || gateway == nil {
		return
	}
	studio := &videoStudioHandler{keys: h.APIKey.apiKeyService, gateway: gateway}
	r.POST("/video-studio/videos", studio.forward)
	r.GET("/video-studio/videos/:task_id", studio.forward)
	r.GET("/video-studio/videos/:task_id/content", studio.forward)
}

// Resolve a selected key only on the server, and then traverse the ordinary
// gateway. User ownership, task ownership, IP ACLs and billing remain enforced.
func (h *videoStudioHandler) forward(c *gin.Context) {
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "请先登录")
		return
	}
	id, err := strconv.ParseInt(c.GetHeader("X-Video-Key-ID"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "请选择视频分组的令牌")
		return
	}
	key, err := h.keys.GetByID(c.Request.Context(), id)
	if err != nil || key == nil || key.UserID != subject.UserID {
		response.NotFound(c, "令牌不存在")
		return
	}
	if !key.IsActive() || key.IsExpired() || key.IsQuotaExhausted() {
		response.Forbidden(c, "令牌已停用、过期或额度不足")
		return
	}
	if key.Group == nil || !key.Group.IsActive() || key.Group.Platform != service.PlatformGrok || !key.Group.AllowImageGeneration || len(key.Group.VideoModelPrices) == 0 {
		response.Forbidden(c, "请使用已配置视频价格的分组令牌")
		return
	}
	if strings.TrimSpace(key.Key) == "" {
		response.BadRequest(c, "此历史令牌暂不支持站内生成，请在同一分组创建新令牌")
		return
	}
	target := "/v1/videos"
	if c.Request.Method == http.MethodGet {
		task := c.Param("task_id")
		if !videoStudioTaskPattern.MatchString(task) {
			response.BadRequest(c, "无效的视频任务编号")
			return
		}
		target += "/" + url.PathEscape(task)
		if strings.HasSuffix(c.Request.URL.Path, "/content") {
			target += "/content"
		}
	}
	req := c.Request.Clone(service.WithPlatformOperatingRequest(c.Request.Context()))
	req.URL = &url.URL{Path: target}
	req.RequestURI = target
	req.Header = make(http.Header)
	for _, name := range []string{"Content-Type", "Accept", "Accept-Language", "Range"} {
		if v := c.GetHeader(name); v != "" {
			req.Header.Set(name, v)
		}
	}
	req.Header.Set("Authorization", "Bearer "+key.Key)
	req.Header.Set("X-Forwarded-For", c.ClientIP())
	c.Header("Cache-Control", "no-store")
	h.gateway.ServeHTTP(c.Writer, req)
}
