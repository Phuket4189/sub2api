package admin

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type UserRequestTestForwardHandler struct {
	svc *service.UserRequestTestForwardService
}

func NewUserRequestTestForwardHandler(s *service.UserRequestTestForwardService) *UserRequestTestForwardHandler {
	return &UserRequestTestForwardHandler{s}
}

func testForwardResponse(c *gin.Context, data any, err error) {
	switch {
	case err == nil:
		response.Success(c, data)
	case errors.Is(err, service.ErrTestForwardInput):
		response.BadRequest(c, err.Error())
	case errors.Is(err, fs.ErrNotExist):
		response.NotFound(c, "Archive record or file not found on this instance")
	default:
		response.Error(c, http.StatusServiceUnavailable, "Test-forward settings or local storage unavailable")
	}
}

func testForwardJSON(c *gin.Context, limit int64, dst any, optional bool) bool {
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	dec.DisallowUnknownFields()
	err := dec.Decode(dst)
	if optional && err == io.EOF {
		return true
	}
	if err != nil || dec.Decode(new(any)) != io.EOF {
		response.BadRequest(c, "Invalid or oversized JSON body")
		return false
	}
	return true
}

func (h *UserRequestTestForwardHandler) Config(c *gin.Context) {
	v, err := h.svc.Config()
	testForwardResponse(c, v, err)
}
func (h *UserRequestTestForwardHandler) UpdateConfig(c *gin.Context) {
	var raw json.RawMessage
	if !testForwardJSON(c, 64<<10, &raw, false) {
		return
	}
	v, err := h.svc.UpdateConfig(c.Request.Context(), raw)
	testForwardResponse(c, v, err)
}
func (h *UserRequestTestForwardHandler) Status(c *gin.Context) {
	v, err := h.svc.Status()
	testForwardResponse(c, v, err)
}
func (h *UserRequestTestForwardHandler) Send(c *gin.Context) {
	var in service.TestForwardSendInput
	if !testForwardJSON(c, 4<<20, &in, false) {
		return
	}
	v, err := h.svc.Send(c.Request.Context(), in)
	testForwardResponse(c, v, err)
}
func (h *UserRequestTestForwardHandler) ProbeGuardrail(c *gin.Context) {
	var in service.TestForwardProbeInput
	if c.Request.Body != nil && !testForwardJSON(c, 64<<10, &in, true) {
		return
	}
	v, err := h.svc.ProbeGuardrail(c.Request.Context(), in)
	testForwardResponse(c, v, err)
}
func (h *UserRequestTestForwardHandler) Records(c *gin.Context) {
	q := service.TestForwardQuery{Category: c.DefaultQuery("category", "all"), Date: c.Query("date"), Protocol: c.Query("protocol"), Model: c.Query("model"), Keyword: c.Query("keyword")}
	if value, ok := c.GetQuery("user_id"); ok {
		id, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			response.BadRequest(c, "Invalid user_id")
			return
		}
		q.UserID = &id
	}
	var err error
	q.Limit, err = strconv.Atoi(c.DefaultQuery("limit", "50"))
	if err != nil {
		response.BadRequest(c, "Invalid limit")
		return
	}
	q.Offset, err = strconv.Atoi(c.DefaultQuery("offset", "0"))
	if err != nil {
		response.BadRequest(c, "Invalid offset")
		return
	}
	v, err := h.svc.Records(c.Request.Context(), q)
	testForwardResponse(c, v, err)
}
func (h *UserRequestTestForwardHandler) Export(c *gin.Context) {
	cat, date := c.Query("category"), c.Query("date")
	f, n, err := h.svc.Export(cat, date)
	if err != nil {
		testForwardResponse(c, nil, err)
		return
	}
	defer f.Close()
	c.DataFromReader(http.StatusOK, n, "application/x-ndjson", io.LimitReader(f, n), map[string]string{
		"Content-Disposition": `attachment; filename="` + cat + "-" + date + `.jsonl"`, "Cache-Control": "private, no-store",
	})
}
func (h *UserRequestTestForwardHandler) Cleanup(c *gin.Context) {
	v, err := h.svc.Cleanup(c.Request.Context())
	testForwardResponse(c, v, err)
}
