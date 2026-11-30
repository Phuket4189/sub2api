package middleware

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/inframetrics"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requestmodel"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"strings"
)

// Counts authenticated inference request lifetimes including streaming/queue
// time. It does not read ahead, change the body, or retain prompt content.
func InfrastructureMetrics() gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.FullPath()
		if c.Request == nil || c.Request.Method == "OPTIONS" {
			c.Next()
			return
		}
		if c.IsWebsocket() && strings.Contains(path, "responses") {
			c.Next()
			return
		}
		// The asynchronous image execution has its own task-lifetime permit;
		// exclude the short task-submission HTTP request to avoid double counting.
		if c.Request.Method == "POST" && strings.Contains(path, "/contents/generations/tasks") {
			c.Next()
			return
		}
		kind := "text"
		scope := "request"
		if c.IsWebsocket() {
			scope = "session"
		}
		switch {
		case strings.Contains(path, "/images/"):
			kind = "image"
		case strings.Contains(path, "/videos"):
			kind = "video"
		case strings.Contains(path, "/audio/") || strings.Contains(path, "/tts") || strings.Contains(path, "/stt") || strings.Contains(path, "/custom-voices"):
			kind = "audio"
		case strings.Contains(path, "/embeddings"):
			kind = "embedding"
		case strings.Contains(path, "/live") || strings.Contains(path, "/realtime"):
			kind = "realtime"
		}
		// Directories, billing, task polling and token counting are not inference.
		if (c.Request.Method != "POST" && !c.IsWebsocket()) || strings.Contains(path, "count_tokens") || strings.Contains(path, "input_tokens") || strings.Contains(path, "/cancel") {
			c.Next()
			return
		}
		model := strings.Trim(strings.Split(c.Param("modelAction"), ":")[0], "/")
		if model == "" {
			model = c.Param("model")
		}
		if model == "" {
			model = c.Query("model")
		}
		kind = inframetrics.KindForModel(model, kind)
		p := inframetrics.Default.Begin(model, kind, scope, requestPlatform(c))
		defer func() { p.Finish(c.Writer.Status()) }()
		contentType := c.GetHeader("Content-Type")
		ctx := inframetrics.WithBodyObserver(c.Request.Context(), func(body []byte) {
			if name := requestmodel.FromBodyForRoute(path, contentType, body); name != "" {
				p.SetModel(name)
			}
		})
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

func requestPlatform(c *gin.Context) string {
	if c.Request != nil {
		if forced, _ := c.Request.Context().Value(ctxkey.ForcePlatform).(string); forced != "" {
			return forced
		}
		if resolved, ok := service.ResolvedTargetPlatformFromContext(c.Request.Context()); ok {
			return resolved
		}
	}
	if key, ok := GetAPIKeyFromContext(c); ok && key != nil && key.Group != nil {
		return key.Group.Platform
	}
	return "other"
}
