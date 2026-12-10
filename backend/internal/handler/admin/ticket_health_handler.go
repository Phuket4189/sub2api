package admin

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// Keep the rest of the list usable if health storage is unavailable. Missing
// summaries must never be synthesized into successful zero-sample reads.
func (h *AccountHandler) attachTicketHealth(ctx context.Context, accounts []service.Account, items []AccountWithConcurrency) {
	var ids []int64
	for i := range accounts {
		if service.SupportsPassiveTicketHealth(&accounts[i]) {
			ids = append(ids, accounts[i].ID)
			items[i].TicketHealthUnavailable = true
		}
	}
	reader, ok := h.adminService.(service.TicketHealthSummaryReader)
	if !ok || len(ids) == 0 {
		return
	}
	summaries, err := reader.TicketHealthSummaries(ctx, ids, time.Now())
	if err != nil {
		return
	}
	for i := range items {
		if items[i].TicketHealthUnavailable {
			if health, ok := summaries[accounts[i].ID]; ok {
				items[i].TicketHealth, items[i].TicketHealthUnavailable = &health, false
			}
		}
	}
}

func (h *SettingHandler) GetTicketHealthSettings(c *gin.Context) {
	threshold, err := h.settingService.GetTicketHealthThreshold(c.Request.Context())
	if response.ErrorFrom(c, err) {
		return
	}
	response.Success(c, gin.H{"threshold": threshold})
}

func (h *SettingHandler) UpdateTicketHealthSettings(c *gin.Context) {
	var body struct {
		Threshold *int `json:"threshold"`
	}
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || body.Threshold == nil {
		response.BadRequest(c, "expected a JSON object with an integer threshold")
		return
	}
	if _, err := dec.Token(); err != io.EOF {
		response.BadRequest(c, "expected exactly one JSON object")
		return
	}
	if err := h.settingService.SetTicketHealthThreshold(c.Request.Context(), *body.Threshold); response.ErrorFrom(c, err) {
		return
	}
	response.Success(c, gin.H{"threshold": *body.Threshold})
}
