package admin

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
)

// These diagnostics deliberately bypass the connectivity handler's automatic
// account recovery. The services still enforce account scope and admission.
func decodeAccountDiagnostic(c *gin.Context, body any) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid account ID")
		return 0, false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(body); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		response.BadRequest(c, "Invalid diagnostic request")
		return 0, false
	}
	return id, true
}

func (h *AccountHandler) RunNumericProbe(c *gin.Context) {
	var request struct {
		ModelID string `json:"model_id"`
		Count   int    `json:"numeric_probe_count"`
		Variant []int  `json:"numeric_probe_variant"`
	}
	id, ok := decodeAccountDiagnostic(c, &request)
	if !ok {
		return
	}
	_ = h.accountTestService.TestNumericProbe(c, id, request.ModelID, request.Count, request.Variant)
}

func (h *AccountHandler) RunStateProbe(c *gin.Context) {
	var request struct {
		ModelID string `json:"model_id"`
	}
	id, ok := decodeAccountDiagnostic(c, &request)
	if !ok {
		return
	}
	result, err := h.accountTestService.RunAccountStateProbe(c.Request.Context(), id, request.ModelID)
	if err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	response.Success(c, result)
}
