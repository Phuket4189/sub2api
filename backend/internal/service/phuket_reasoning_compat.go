package service

// Preserve the deployed Fable max-price default during the transition from a
// single max multiplier to a configurable map. An explicit map always wins;
// administrators can set max=1 to disable the legacy premium.
func phuketReasoningMultipliers(model string, configured map[string]float64) map[string]float64 {
	if len(configured) == 0 && isClaudeFable51Model(model) {
		return map[string]float64{"max": 3}
	}
	return configured
}

func phuketDisplayReasoningPricing(model string, pricing *ChannelModelPricing) *ChannelModelPricing {
	if !isClaudeFable51Model(model) || (pricing != nil && len(pricing.ReasoningEffortMultipliers) > 0) {
		return pricing
	}
	out := ChannelModelPricing{}
	if pricing != nil {
		out = *pricing
	}
	out.ReasoningEffortMultipliers = phuketReasoningMultipliers(model, nil)
	return &out
}
