package dto

import "github.com/Wei-Shaw/sub2api/internal/service"

// GroupFallbackAdminFields is deliberately admin-only: fallback account IDs
// must not be exposed through public group listings.
type GroupFallbackAdminFields struct {
	Fallback service.GroupFallbackConfig `json:"fallback"`
}
