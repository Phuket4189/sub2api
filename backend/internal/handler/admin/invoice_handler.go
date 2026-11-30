package admin

import (
	"io"
	"mime"
	"net/http"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// InvoiceHandler serves owner-scoped billing routes and separately protected
// super-administrator management routes. Manual registration records invoices
// already issued offline; no fiscal-provider issuance or callback is exposed.
type InvoiceHandler struct{ service *service.InvoiceService }

func NewInvoiceHandler(s *service.InvoiceService) *InvoiceHandler { return &InvoiceHandler{service: s} }

func invoiceActor(c *gin.Context, admin bool) (int64, bool) {
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "请先登录")
		return 0, false
	}
	if admin {
		role, ok := middleware.GetUserRoleFromContext(c)
		if !ok || role != "super_admin" {
			response.Forbidden(c, "开票管理仅对超级管理员开放")
			return 0, false
		}
	}
	return subject.UserID, true
}
func invoiceID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "记录编号无效")
		return 0, false
	}
	return id, true
}
func invoiceBind(c *gin.Context, v any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 128*1024)
	if err := c.ShouldBindJSON(v); err != nil {
		response.BadRequest(c, "请求格式无效，金额须为整数分")
		return false
	}
	return true
}
func invoiceRespond(c *gin.Context, out any, err error) {
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, out)
}
func invoicePagination(c *gin.Context) (int, int) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))
	return limit, offset
}

func (h *InvoiceHandler) Settings(c *gin.Context) {
	if _, ok := invoiceActor(c, false); !ok {
		return
	}
	out, err := h.service.Settings(c.Request.Context())
	invoiceRespond(c, out, err)
}

func (h *InvoiceHandler) AdminSettings(c *gin.Context) {
	actor, ok := invoiceActor(c, true)
	if !ok {
		return
	}
	out, err := h.service.AdminSettings(c.Request.Context(), actor)
	invoiceRespond(c, out, err)
}
func (h *InvoiceHandler) SaveSettings(c *gin.Context) {
	actor, ok := invoiceActor(c, true)
	if !ok {
		return
	}
	var in service.InvoiceSettings
	if !invoiceBind(c, &in) {
		return
	}
	out, err := h.service.SaveSettings(c.Request.Context(), actor, in)
	invoiceRespond(c, out, err)
}
func (h *InvoiceHandler) Titles(c *gin.Context) {
	actor, ok := invoiceActor(c, false)
	if !ok {
		return
	}
	out, err := h.service.Titles(c.Request.Context(), actor)
	invoiceRespond(c, out, err)
}
func (h *InvoiceHandler) SaveTitle(c *gin.Context) {
	actor, ok := invoiceActor(c, false)
	if !ok {
		return
	}
	var in service.InvoiceTitle
	if !invoiceBind(c, &in) {
		return
	}
	out, err := h.service.SaveTitle(c.Request.Context(), actor, in)
	invoiceRespond(c, out, err)
}
func (h *InvoiceHandler) ArchiveTitle(c *gin.Context) {
	actor, ok := invoiceActor(c, false)
	if !ok {
		return
	}
	id, ok := invoiceID(c)
	if !ok {
		return
	}
	err := h.service.ArchiveTitle(c.Request.Context(), actor, id)
	invoiceRespond(c, gin.H{"archived": err == nil}, err)
}
func (h *InvoiceHandler) Reconcile(c *gin.Context) {
	actor, ok := invoiceActor(c, false)
	if !ok {
		return
	}
	out, err := h.service.Reconcile(c.Request.Context(), actor)
	invoiceRespond(c, out, err)
}
func (h *InvoiceHandler) Sources(c *gin.Context) {
	actor, ok := invoiceActor(c, false)
	if !ok {
		return
	}
	limit, offset := invoicePagination(c)
	out, err := h.service.Sources(c.Request.Context(), actor, limit, offset)
	if err == nil {
		for i := range out.Items {
			out.Items[i].EvidenceRef = ""
		}
	}
	invoiceRespond(c, out, err)
}
func (h *InvoiceHandler) Requests(c *gin.Context) {
	actor, ok := invoiceActor(c, false)
	if !ok {
		return
	}
	limit, offset := invoicePagination(c)
	out, err := h.service.Requests(c.Request.Context(), actor, limit, offset)
	invoiceRespond(c, out, err)
}
func (h *InvoiceHandler) Apply(c *gin.Context) {
	actor, ok := invoiceActor(c, false)
	if !ok {
		return
	}
	var in service.InvoiceApplyInput
	if !invoiceBind(c, &in) {
		return
	}
	if len(in.OrderIDs) == 0 {
		response.BadRequest(c, "请选择充值订单后提交申请，请刷新页面")
		return
	}
	out, err := h.service.Apply(c.Request.Context(), actor, in)
	invoiceRespond(c, out, err)
}
func (h *InvoiceHandler) Cancel(c *gin.Context) {
	actor, ok := invoiceActor(c, false)
	if !ok {
		return
	}
	id, ok := invoiceID(c)
	if !ok {
		return
	}
	out, err := h.service.Cancel(c.Request.Context(), actor, id)
	invoiceRespond(c, out, err)
}
func (h *InvoiceHandler) AdminRequests(c *gin.Context) {
	actor, ok := invoiceActor(c, true)
	if !ok {
		return
	}
	owner, err := strconv.ParseInt(c.DefaultQuery("user_id", "0"), 10, 64)
	if err != nil || owner < 0 {
		response.BadRequest(c, "用户编号无效")
		return
	}
	limit, offset := invoicePagination(c)
	out, err := h.service.AdminRequests(c.Request.Context(), actor, owner, c.Query("status"), limit, offset)
	invoiceRespond(c, out, err)
}
func (h *InvoiceHandler) AdminSources(c *gin.Context) {
	actor, ok := invoiceActor(c, true)
	if !ok {
		return
	}
	owner, err := strconv.ParseInt(c.Query("user_id"), 10, 64)
	if err != nil || owner <= 0 {
		response.BadRequest(c, "请填写用户编号")
		return
	}
	limit, offset := invoicePagination(c)
	out, err := h.service.AdminSources(c.Request.Context(), actor, owner, limit, offset)
	invoiceRespond(c, out, err)
}

func (h *InvoiceHandler) OrderMarks(c *gin.Context) {
	actor, ok := invoiceActor(c, false)
	if !ok {
		return
	}
	limit, offset := invoicePagination(c)
	out, err := h.service.OrderMarks(c.Request.Context(), actor, limit, offset)
	invoiceRespond(c, out, err)
}

func (h *InvoiceHandler) BulkMarkOrders(c *gin.Context) {
	actor, ok := invoiceActor(c, true)
	if !ok {
		return
	}
	var in service.InvoiceOrderMarkInput
	if !invoiceBind(c, &in) {
		return
	}
	out, err := h.service.BulkMarkOrders(c.Request.Context(), actor, in)
	invoiceRespond(c, out, err)
}

func (h *InvoiceHandler) Manual(c *gin.Context) {
	actor, ok := invoiceActor(c, true)
	if !ok {
		return
	}
	id, ok := invoiceID(c)
	if !ok {
		return
	}
	var in service.InvoiceManualInput
	if !invoiceBind(c, &in) {
		return
	}
	out, err := h.service.Manual(c.Request.Context(), actor, id, in)
	invoiceRespond(c, out, err)
}

func (h *InvoiceHandler) RegisterHistorical(c *gin.Context) {
	actor, ok := invoiceActor(c, true)
	if !ok {
		return
	}
	var in service.InvoiceHistoricalInput
	if !invoiceBind(c, &in) {
		return
	}
	out, err := h.service.RegisterHistorical(c.Request.Context(), actor, in)
	invoiceRespond(c, out, err)
}

func (h *InvoiceHandler) AdminOrders(c *gin.Context) {
	actor, ok := invoiceActor(c, true)
	if !ok {
		return
	}
	owner, err := strconv.ParseInt(c.Query("user_id"), 10, 64)
	if err != nil || owner <= 0 {
		response.BadRequest(c, "请填写用户编号")
		return
	}
	limit, offset := invoicePagination(c)
	out, err := h.service.Orders(c.Request.Context(), owner, limit, offset)
	if err == nil {
		if _, err = h.service.AdminSources(c.Request.Context(), actor, owner, 1, 0); err != nil {
			invoiceRespond(c, nil, err)
			return
		}
	}
	invoiceRespond(c, out, err)
}

func (h *InvoiceHandler) AdminOrderMarks(c *gin.Context) {
	actor, ok := invoiceActor(c, true)
	if !ok {
		return
	}
	owner, err := strconv.ParseInt(c.Query("user_id"), 10, 64)
	if err != nil || owner <= 0 {
		response.BadRequest(c, "请填写用户编号")
		return
	}
	limit, offset := invoicePagination(c)
	if _, err := h.service.AdminSources(c.Request.Context(), actor, owner, 1, 0); err != nil {
		invoiceRespond(c, nil, err)
		return
	}
	out, err := h.service.OrderMarks(c.Request.Context(), owner, limit, offset)
	invoiceRespond(c, out, err)
}

func (h *InvoiceHandler) Orders(c *gin.Context) {
	actor, ok := invoiceActor(c, false)
	if !ok {
		return
	}
	limit, offset := invoicePagination(c)
	out, err := h.service.Orders(c.Request.Context(), actor, limit, offset)
	invoiceRespond(c, out, err)
}

func (h *InvoiceHandler) Unread(c *gin.Context) {
	actor, ok := invoiceActor(c, true)
	if !ok {
		return
	}
	out, err := h.service.Unread(c.Request.Context(), actor)
	invoiceRespond(c, out, err)
}
func (h *InvoiceHandler) MarkRead(c *gin.Context) {
	actor, ok := invoiceActor(c, true)
	if !ok {
		return
	}
	id, ok := invoiceID(c)
	if !ok {
		return
	}
	err := h.service.MarkRead(c.Request.Context(), actor, id)
	invoiceRespond(c, gin.H{"read": err == nil}, err)
}

// Deliver receives the fiscal PDF and registers issuance in one transaction.
func (h *InvoiceHandler) Deliver(c *gin.Context) {
	actor, ok := invoiceActor(c, true)
	if !ok {
		return
	}
	id, ok := invoiceID(c)
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.InvoicePDFMaxBytes+128*1024)
	if err := c.Request.ParseMultipartForm(1024 * 1024); err != nil {
		response.BadRequest(c, "请上传不超过10MB的PDF发票")
		return
	}
	if c.Request.MultipartForm != nil {
		defer c.Request.MultipartForm.RemoveAll()
	}
	file, _, err := c.Request.FormFile("file")
	if err != nil {
		response.BadRequest(c, "请选择PDF发票文件")
		return
	}
	defer file.Close()
	pdf, err := io.ReadAll(io.LimitReader(file, service.InvoicePDFMaxBytes+1))
	if err != nil {
		response.BadRequest(c, "读取PDF失败")
		return
	}
	amount, err := strconv.ParseInt(c.PostForm("amount_fen"), 10, 64)
	if err != nil {
		response.BadRequest(c, "金额须为整数分")
		return
	}
	in := service.InvoiceManualInput{Decision: "issued", Note: c.PostForm("note"), InvoiceNumber: c.PostForm("invoice_number"), InvoiceDate: c.PostForm("invoice_date"), AmountFen: amount, PDF: pdf}
	out, err := h.service.Manual(c.Request.Context(), actor, id, in)
	invoiceRespond(c, out, err)
}
func (h *InvoiceHandler) downloadPDF(c *gin.Context, admin bool) {
	actor, ok := invoiceActor(c, admin)
	if !ok {
		return
	}
	id, ok := invoiceID(c)
	if !ok {
		return
	}
	data, name, err := h.service.PDF(c.Request.Context(), actor, id, admin)
	if err != nil {
		invoiceRespond(c, nil, err)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	c.Data(http.StatusOK, "application/pdf", data)
}
func (h *InvoiceHandler) PDF(c *gin.Context)      { h.downloadPDF(c, false) }
func (h *InvoiceHandler) AdminPDF(c *gin.Context) { h.downloadPDF(c, true) }
