package handler

import (
	"net/http"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type GachaHandler struct{ service *service.GachaService }

func NewGachaHandler(s *service.GachaService) *GachaHandler { return &GachaHandler{service: s} }
func gachaActor(c *gin.Context, admin bool) (int64, bool) {
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "请先登录")
		return 0, false
	}
	role, _ := middleware.GetUserRoleFromContext(c)
	if role == "observer" || (admin && role != "super_admin") {
		response.Forbidden(c, "没有此操作的权限")
		return 0, false
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusGone, gin.H{"code": "GACHA_RETIRED", "message": "扭蛋机和奖励仓库已下架，界面配色现已免费开放"})
	c.Abort()
	return 0, false
}
func gachaBind(c *gin.Context, v any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 128<<10)
	if c.ShouldBindJSON(v) != nil {
		response.BadRequest(c, "请求格式不正确")
		return false
	}
	return true
}
func gachaRespond(c *gin.Context, out any, e error) {
	c.Header("Cache-Control", "no-store")
	if e != nil {
		response.ErrorFrom(c, e)
		return
	}
	response.Success(c, out)
}
func gachaID(c *gin.Context) (int64, bool) {
	id, e := strconv.ParseInt(c.Param("id"), 10, 64)
	if e != nil || id < 1 {
		response.BadRequest(c, "记录编号无效")
		return 0, false
	}
	return id, true
}
func (h *GachaHandler) State(c *gin.Context) {
	id, ok := gachaActor(c, false)
	if !ok {
		return
	}
	out, e := h.service.State(c.Request.Context(), id)
	gachaRespond(c, out, e)
}
func (h *GachaHandler) Draw(c *gin.Context) {
	id, ok := gachaActor(c, false)
	if !ok {
		return
	}
	var in struct {
		RequestKey string `json:"request_key"`
	}
	if !gachaBind(c, &in) {
		return
	}
	out, e := h.service.Draw(c.Request.Context(), id, in.RequestKey)
	gachaRespond(c, out, e)
}
func (h *GachaHandler) History(c *gin.Context) {
	id, ok := gachaActor(c, false)
	if !ok {
		return
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "30"))
	offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))
	out, e := h.service.History(c.Request.Context(), id, false, limit, offset)
	gachaRespond(c, out, e)
}
func (h *GachaHandler) Inventory(c *gin.Context) {
	user, ok := gachaActor(c, false)
	if !ok {
		return
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "100"))
	offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))
	out, e := h.service.InventoryPage(c.Request.Context(), user, limit, offset)
	gachaRespond(c, out, e)
}
func (h *GachaHandler) ActivateInventory(c *gin.Context) {
	user, ok := gachaActor(c, false)
	if !ok {
		return
	}
	id, ok := gachaID(c)
	if !ok {
		return
	}
	out, e := h.service.ActivateInventory(c.Request.Context(), user, id)
	gachaRespond(c, out, e)
}
func (h *GachaHandler) MergeInventory(c *gin.Context) {
	user, ok := gachaActor(c, false)
	if !ok {
		return
	}
	var in struct {
		IDs []int64 `json:"ids"`
	}
	if !gachaBind(c, &in) {
		return
	}
	out, e := h.service.MergeInventory(c.Request.Context(), user, in.IDs)
	gachaRespond(c, out, e)
}
func (h *GachaHandler) ExtendInventory(c *gin.Context) {
	user, ok := gachaActor(c, false)
	if !ok {
		return
	}
	id, ok := gachaID(c)
	if !ok {
		return
	}
	var in struct {
		SourceIDs []int64 `json:"source_ids"`
	}
	if !gachaBind(c, &in) {
		return
	}
	out, e := h.service.ExtendInventory(c.Request.Context(), user, id, in.SourceIDs)
	gachaRespond(c, out, e)
}
func (h *GachaHandler) AdminState(c *gin.Context) {
	if _, ok := gachaActor(c, true); !ok {
		return
	}
	out, e := h.service.AdminState(c.Request.Context())
	gachaRespond(c, out, e)
}
func (h *GachaHandler) SaveConfig(c *gin.Context) {
	if _, ok := gachaActor(c, true); !ok {
		return
	}
	var in service.GachaConfig
	if !gachaBind(c, &in) {
		return
	}
	out, e := h.service.SaveConfig(c.Request.Context(), in)
	gachaRespond(c, out, e)
}
func (h *GachaHandler) SavePrize(c *gin.Context) {
	if _, ok := gachaActor(c, true); !ok {
		return
	}
	var in service.GachaPrize
	if !gachaBind(c, &in) {
		return
	}
	out, e := h.service.SavePrize(c.Request.Context(), in)
	gachaRespond(c, out, e)
}
func (h *GachaHandler) ImportCodes(c *gin.Context) {
	if _, ok := gachaActor(c, true); !ok {
		return
	}
	id, ok := gachaID(c)
	if !ok {
		return
	}
	var in struct {
		Codes []string `json:"codes"`
	}
	if !gachaBind(c, &in) {
		return
	}
	n, e := h.service.ImportCodes(c.Request.Context(), id, in.Codes)
	gachaRespond(c, gin.H{"added": n}, e)
}
func (h *GachaHandler) AdminHistory(c *gin.Context) {
	if _, ok := gachaActor(c, true); !ok {
		return
	}
	id, e := strconv.ParseInt(c.DefaultQuery("user_id", "0"), 10, 64)
	if e != nil || id < 0 {
		response.BadRequest(c, "用户编号无效")
		return
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "30"))
	offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))
	out, e := h.service.History(c.Request.Context(), id, true, limit, offset)
	gachaRespond(c, out, e)
}
func (h *GachaHandler) Fulfill(c *gin.Context) {
	actor, ok := gachaActor(c, true)
	if !ok {
		return
	}
	id, ok := gachaID(c)
	if !ok {
		return
	}
	var in struct {
		Note string `json:"note"`
	}
	if !gachaBind(c, &in) {
		return
	}
	e := h.service.Fulfill(c.Request.Context(), actor, id, in.Note)
	gachaRespond(c, gin.H{"delivered": e == nil}, e)
}
