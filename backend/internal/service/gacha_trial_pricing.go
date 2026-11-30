package service

import "math"

// Trial wallets reserve an upper bound, including cache-write, long-context and
// reasoning price variants, rather than ordinary best-effort truncated estimates.
func trialConservativeTokenCost(pricing *ModelPricing, input, output int) float64 {
	if pricing == nil {
		return 0
	}
	inputPrice := math.Max(pricing.InputPricePerToken, pricing.InputPricePerTokenPriority)
	for _, price := range []float64{pricing.CacheCreationPricePerToken, pricing.CacheCreationPricePerTokenPriority, pricing.CacheReadPricePerToken, pricing.CacheReadPricePerTokenPriority, pricing.CacheCreation5mPrice, pricing.CacheCreation1hPrice} {
		inputPrice = math.Max(inputPrice, price)
	}
	outputPrice := math.Max(pricing.OutputPricePerToken, pricing.OutputPricePerTokenPriority)
	if pricing.LongContextInputThreshold > 0 && input >= pricing.LongContextInputThreshold {
		inputPrice *= math.Max(1, pricing.LongContextInputMultiplier)
		outputPrice *= math.Max(1, pricing.LongContextOutputMultiplier)
	}
	effort := 1.0
	for _, multiple := range pricing.ReasoningEffortMultipliers {
		effort = math.Max(effort, multiple)
	}
	speed := math.Max(1, pricing.UltrafastMultiplier)
	if pricing.FastMultiplier != nil {
		speed = math.Max(speed, *pricing.FastMultiplier)
	}
	if pricing.FlexMultiplier != nil {
		speed = math.Max(speed, *pricing.FlexMultiplier)
	}
	return (float64(input)*inputPrice + float64(output)*outputPrice) * effort * speed
}
