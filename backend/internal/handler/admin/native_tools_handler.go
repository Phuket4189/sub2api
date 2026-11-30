package admin

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type NativeToolsHandler struct {
	trace *service.NativeModelTraceService
	excel *service.NativeExcelService
}

func NewNativeToolsHandler(trace *service.NativeModelTraceService, excel *service.NativeExcelService) *NativeToolsHandler {
	return &NativeToolsHandler{trace, excel}
}
func nativeToolAdmin(c *gin.Context) bool {
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	role, roleOK := middleware.GetUserRoleFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "authentication required")
		return false
	}
	if !roleOK || role != "super_admin" {
		response.Forbidden(c, "super administrator access required")
		return false
	}
	return true
}

// Register under /api/v1/admin. Pass the existing sensitive admin step-up middleware.
func (h *NativeToolsHandler) Register(admin *gin.RouterGroup, sensitive gin.HandlerFunc) {
	trace := admin.Group("/modeltrace")
	trace.GET("/config", h.TraceConfig)
	trace.GET("/status", h.TraceStatus)
	trace.GET("/accounts", h.TraceAccounts)
	if sensitive == nil {
		sensitive = func(c *gin.Context) {
			response.Forbidden(c, "sensitive administrator authentication is unavailable")
			c.Abort()
		}
	}
	trace.PUT("/config", sensitive, h.TraceSave)
	// This endpoint only validates local config/scorer resources; it never probes a model.
	trace.POST("/test", h.TraceCheck)
}

func nativeToolBody(c *gin.Context) ([]byte, bool) {
	raw, e := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 128<<10))
	if e != nil {
		response.BadRequest(c, "configuration is too large")
		return nil, false
	}
	return raw, true
}
func (h *NativeToolsHandler) TraceConfig(c *gin.Context) {
	if !nativeToolAdmin(c) {
		return
	}
	out, e := h.trace.Config(c.Request.Context())
	if !response.ErrorFrom(c, e) {
		response.Success(c, out)
	}
}
func (h *NativeToolsHandler) TraceStatus(c *gin.Context) {
	if !nativeToolAdmin(c) {
		return
	}
	out, e := h.trace.Status(c.Request.Context())
	if !response.ErrorFrom(c, e) {
		response.Success(c, out)
	}
}
func (h *NativeToolsHandler) TraceAccounts(c *gin.Context) {
	if !nativeToolAdmin(c) {
		return
	}
	out, e := h.trace.Accounts(c.Request.Context())
	if !response.ErrorFrom(c, e) {
		response.Success(c, gin.H{"items": out})
	}
}
func (h *NativeToolsHandler) TraceSave(c *gin.Context) {
	if !nativeToolAdmin(c) {
		return
	}
	raw, ok := nativeToolBody(c)
	if !ok {
		return
	}
	out, e := h.trace.Save(c.Request.Context(), raw)
	if e != nil {
		response.BadRequest(c, e.Error())
		return
	}
	response.Success(c, out)
}
func (h *NativeToolsHandler) TraceCheck(c *gin.Context) {
	if !nativeToolAdmin(c) {
		return
	}
	out, e := h.trace.Check(c.Request.Context())
	if !response.ErrorFrom(c, e) {
		response.Success(c, out)
	}
}
func (h *NativeToolsHandler) ExcelConfig(c *gin.Context) {
	if !nativeToolAdmin(c) {
		return
	}
	out, e := h.excel.Config(c.Request.Context())
	if !response.ErrorFrom(c, e) {
		response.Success(c, out)
	}
}
func (h *NativeToolsHandler) ExcelStatus(c *gin.Context) {
	if !nativeToolAdmin(c) {
		return
	}
	out, e := h.excel.Status(c.Request.Context())
	if e != nil {
		response.ErrorFrom(c, e)
		return
	}
	raw, _ := json.Marshal(out)
	response.Success(c, gin.H{"status_json": string(raw), "status": out})
}
func (h *NativeToolsHandler) ExcelAccounts(c *gin.Context) {
	if !nativeToolAdmin(c) {
		return
	}
	out, e := h.excel.Accounts(c.Request.Context())
	if !response.ErrorFrom(c, e) {
		response.Success(c, gin.H{"items": out})
	}
}
func (h *NativeToolsHandler) ExcelSave(c *gin.Context) {
	if !nativeToolAdmin(c) {
		return
	}
	raw, ok := nativeToolBody(c)
	if !ok {
		return
	}
	out, e := h.excel.Save(c.Request.Context(), raw)
	if e != nil {
		response.BadRequest(c, e.Error())
		return
	}
	response.Success(c, out)
}
func (h *NativeToolsHandler) ExcelCheck(c *gin.Context) {
	if !nativeToolAdmin(c) {
		return
	}
	e := h.excel.Check(c.Request.Context())
	if e != nil {
		response.Success(c, gin.H{"success": false, "message": e.Error()})
		return
	}
	response.Success(c, gin.H{"success": true, "message": "本地配置与会话就绪；未调用模型，未验证上游权限。"})
}

func (h *NativeToolsHandler) ExcelSources(c *gin.Context) {
	if !nativeToolAdmin(c) {
		return
	}
	items, e := h.excel.Sources(c.Request.Context())
	if !response.ErrorFrom(c, e) {
		response.Success(c, gin.H{"items": items})
	}
}
func (h *NativeToolsHandler) ExcelModels(c *gin.Context) {
	if !nativeToolAdmin(c) {
		return
	}
	response.Success(c, h.excel.Models(c.Request.Context()))
}
func (h *NativeToolsHandler) ExcelConnect(c *gin.Context) {
	if !nativeToolAdmin(c) {
		return
	}
	raw, ok := nativeToolBody(c)
	if !ok {
		return
	}
	var in service.NativeExcelConnectInput
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF {
		response.BadRequest(c, "连接参数无效")
		return
	}
	out, e := h.excel.Connect(c.Request.Context(), in)
	if e != nil {
		response.BadRequest(c, e.Error())
		return
	}
	response.Success(c, out)
}
func (h *NativeToolsHandler) ExcelDisconnect(c *gin.Context) {
	if !nativeToolAdmin(c) {
		return
	}
	out, e := h.excel.Disconnect(c.Request.Context())
	if e != nil {
		response.BadRequest(c, e.Error())
		return
	}
	response.Success(c, out)
}
func (h *NativeToolsHandler) ExcelSync(c *gin.Context) {
	if !nativeToolAdmin(c) {
		return
	}
	out, e := h.excel.Sync(c.Request.Context())
	if e != nil {
		response.BadRequest(c, e.Error())
		return
	}
	response.Success(c, out)
}
func (h *NativeToolsHandler) ExcelProbe(c *gin.Context) {
	if !nativeToolAdmin(c) {
		return
	}
	out, e := h.excel.Probe(c.Request.Context())
	if e != nil {
		response.BadRequest(c, e.Error())
		return
	}
	response.Success(c, out)
}
