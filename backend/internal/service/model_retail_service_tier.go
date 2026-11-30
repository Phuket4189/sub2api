package service

import (
	"math"
	"strings"
)

func retailServiceTierMultiplier(pricing *ModelPricing, tier string) (float64, bool) {
	if pricing == nil {
		return 0, false
	}
	tier = normalizeBillingServiceTier(tier)
	if tier == "fast" {
		tier = "priority"
	}
	multiplier, ok := pricing.RetailServiceTierMultipliers[tier]
	return multiplier, ok && multiplier > 0 && !math.IsNaN(multiplier) && !math.IsInf(multiplier, 0)
}

// withModelRetailServiceTierPolicy adds an explicit site selling-price policy.
// The map is keyed by exact billing model IDs, never inferred from account plan.
// Clone both price card and policy to avoid mutating shared catalog/interval data.
func (s *BillingService) withModelRetailServiceTierPolicy(model string, pricing *ModelPricing) *ModelPricing {
	if pricing == nil || s == nil || s.cfg == nil {
		return pricing
	}
	var policy map[string]float64
	for _, entry := range s.cfg.Pricing.ModelRetailServiceTierMultipliers {
		if entry.Model == strings.ToLower(strings.TrimSpace(model)) {
			policy = entry.Multipliers
			break
		}
	}
	if len(policy) == 0 {
		return pricing
	}
	cloned := *pricing
	cloned.RetailServiceTierMultipliers = make(map[string]float64, len(policy))
	for tier, multiplier := range policy {
		cloned.RetailServiceTierMultipliers[tier] = multiplier
	}
	return &cloned
}
