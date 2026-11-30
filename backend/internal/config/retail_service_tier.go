package config

import (
	"fmt"
	"math"
	"strings"
)

type ModelRetailServiceTierPolicy struct {
	Model       string             `mapstructure:"model"`
	Multipliers map[string]float64 `mapstructure:"multipliers"`
}

// ValidateRetailServiceTierMultipliers validates opt-in operator prices, not upstream quota rates.
func (p PricingConfig) ValidateRetailServiceTierMultipliers() error {
	seen := make(map[string]bool)
	for _, policy := range p.ModelRetailServiceTierMultipliers {
		model, tiers := policy.Model, policy.Multipliers
		if seen[model] {
			return fmt.Errorf("pricing.model_retail_service_tier_multipliers: duplicate model %q", model)
		}
		seen[model] = true
		if model == "" || model != strings.ToLower(strings.TrimSpace(model)) || strings.ContainsAny(model, "*? ") {
			return fmt.Errorf("pricing.model_retail_service_tier_multipliers: model must be an exact lowercase ID: %q", model)
		}
		for tier, multiplier := range tiers {
			switch tier {
			case "priority", "ultrafast", "flex":
			default:
				return fmt.Errorf("pricing.model_retail_service_tier_multipliers[%s]: use canonical priority, ultrafast or flex, got %q", model, tier)
			}
			if math.IsNaN(multiplier) || math.IsInf(multiplier, 0) || multiplier <= 0 {
				return fmt.Errorf("pricing.model_retail_service_tier_multipliers[%s][%s] must be finite and positive", model, tier)
			}
		}
	}
	return nil
}
