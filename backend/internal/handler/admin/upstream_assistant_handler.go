package admin

import (
	"context"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"net/http"
	"time"
)

func RegisterUpstreamAssistant(r *gin.RouterGroup, settings *service.SettingService) {
	s := service.NewUpstreamAssistant(settings)
	if s == nil {
		return
	}
	go s.Run(context.Background())
	g := r.Group("/upstream-assistant")
	g.POST("/discover", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32<<10)
		var in service.AssistantUpstream
		if c.ShouldBindJSON(&in) != nil {
			response.BadRequest(c, "查询参数不正确")
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
		defer cancel()
		result, e := s.Discover(ctx, in)
		if e != nil {
			response.BadRequest(c, e.Error())
			return
		}
		response.Success(c, result)
	})
	g.GET("", func(c *gin.Context) {
		rows, e := s.List(c.Request.Context())
		if e != nil {
			response.Error(c, 500, "读取上游助手失败")
			return
		}
		response.Success(c, rows)
	})
	g.PUT("", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 256<<10)
		var in service.AssistantUpstream
		if e := c.ShouldBindJSON(&in); e != nil {
			response.BadRequest(c, "上游配置格式不正确")
			return
		}
		rows, e := s.Put(c.Request.Context(), in)
		if e != nil {
			response.BadRequest(c, e.Error())
			return
		}
		response.Success(c, rows)
	})
	g.DELETE("/:id", func(c *gin.Context) {
		if e := s.Delete(c.Request.Context(), c.Param("id")); e != nil {
			response.BadRequest(c, e.Error())
			return
		}
		response.Success(c, gin.H{"deleted": true})
	})
	g.POST("/:id/keys/:key/check", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 100*time.Second)
		defer cancel()
		if e := s.Check(ctx, c.Param("id"), c.Param("key")); e != nil {
			response.BadRequest(c, e.Error())
			return
		}
		rows, e := s.List(c.Request.Context())
		if e != nil {
			response.Error(c, 500, "检测完成，读取结果失败")
			return
		}
		response.Success(c, rows)
	})
}
