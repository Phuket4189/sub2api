package service

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// Keep this exact catalogue aligned with the sidecar's EXCEL_MODEL_UPSTREAMS.
// Never strip an arbitrary suffix or use the generic GPT family fallback here.
func nativeExcelBillingBaseModel(model string) (string, bool) {
	switch model {
	case "gpt-5.6-luna-excel", "gpt-5.6-luna-1m-excel":
		return "gpt-5.6-luna", true
	case "gpt-5.6-terra-excel", "gpt-5.6-terra-1m-excel":
		return "gpt-5.6-terra", true
	case "gpt-5.6-sol-excel", "gpt-5.6-sol-1m-excel":
		return "gpt-5.6-sol", true
	case "gpt-6-sol-excel", "gpt-6-sol-1m-excel":
		return "gpt-6-sol", true
	case "gpt-6-luna-excel", "gpt-6-luna-1m-excel":
		return "gpt-6-luna", true
	case "gpt-6-astra-excel", "gpt-6-astra-1m-excel":
		return "gpt-6-astra", true
	default:
		return "", false
	}
}

func isNativeExcelManagedBillingAccount(account *Account) bool {
	if account == nil || account.Platform != PlatformOpenAI || account.Type != AccountTypeAPIKey || account.IsShadow() {
		return false
	}
	managed, _ := account.Extra["native_excel_managed"].(bool)
	return managed
}

// The resolved price card travels with the successful forward result so an
// asynchronous billing job cannot lose pricing after an administrator update.
type nativeExcelBillingPricing struct {
	accountID int64
	model     string
	baseModel string
	resolver  *ModelPricingResolver
	resolved  *ResolvedPricing
}

func (s *OpenAIGatewayService) resolveNativeExcelBillingPricing(ctx context.Context, account *Account, apiKey *APIKey, model string) (*nativeExcelBillingPricing, error) {
	if !isNativeExcelManagedBillingAccount(account) {
		return nil, nil
	}
	baseModel, known := nativeExcelBillingBaseModel(model)
	if !known {
		return nil, fmt.Errorf("%w: unsupported managed Excel model %q", ErrModelPricingUnavailable, model)
	}
	if s.billingService == nil {
		return nil, fmt.Errorf("%w: managed Excel base model %q", ErrModelPricingUnavailable, baseModel)
	}
	resolver := s.resolver
	if resolver == nil {
		resolver = NewModelPricingResolver(s.channelService, s.billingService)
	}
	input := PricingInput{Model: model, BaseModel: baseModel}
	if apiKey != nil {
		input.GroupID, input.Group = apiKey.GroupID, apiKey.Group
		if input.GroupID == nil && input.Group != nil {
			gid := input.Group.ID
			input.GroupID = &gid
		}
	}
	resolved := resolver.Resolve(ctx, input)
	if !nativeExcelPricingComplete(resolved, s.billingService.HasIdentifiedTokenPricing(baseModel)) {
		return nil, fmt.Errorf("%w: managed Excel model %q has no price card", ErrModelPricingUnavailable, model)
	}
	return &nativeExcelBillingPricing{accountID: account.ID, model: model, baseModel: baseModel, resolver: resolver, resolved: resolved}, nil
}

func nativeExcelExplicitPrice(price *float64) bool {
	return price != nil && *price >= 0 && !math.IsNaN(*price) && !math.IsInf(*price, 0)
}

// A missing catalogue card is safe only when the selected override determines
// every possible charge. Zero is valid when explicitly configured. For token
// tiers, check each boundary so a gap cannot turn later consumption into free use.
func nativeExcelPricingComplete(resolved *ResolvedPricing, identifiedBase bool) bool {
	if resolved == nil {
		return false
	}
	card := resolved.channelPricing
	switch resolved.Mode {
	case BillingModePerRequest, BillingModeImage, BillingModeVideo:
		// Zero-context requests still count as one request, so tiers alone do
		// not supply a complete price when the default per-request rate is absent.
		return card != nil && nativeExcelExplicitPrice(card.PerRequestPrice)
	}
	if identifiedBase && resolved.BasePricing != nil {
		return true
	}
	if card == nil || resolved.BasePricing == nil {
		return false
	}
	contexts := []int{0, 1}
	for _, interval := range resolved.Intervals {
		for _, boundary := range []*int{&interval.MinTokens, interval.MaxTokens} {
			if boundary != nil && *boundary >= 0 {
				contexts = append(contexts, *boundary)
				if *boundary < int(^uint(0)>>1) {
					contexts = append(contexts, *boundary+1)
				}
			}
		}
	}
	for _, contextTokens := range contexts {
		input, output, write, read := card.InputPrice, card.OutputPrice, card.CacheWritePrice, card.CacheReadPrice
		if interval := FindMatchingInterval(resolved.Intervals, contextTokens); interval != nil {
			if interval.InputPrice != nil {
				input = interval.InputPrice
			}
			if interval.OutputPrice != nil {
				output = interval.OutputPrice
			}
			if interval.CacheWritePrice != nil {
				write = interval.CacheWritePrice
			}
			if interval.CacheReadPrice != nil {
				read = interval.CacheReadPrice
			}
		}
		if !nativeExcelExplicitPrice(output) || (contextTokens > 0 && (!nativeExcelExplicitPrice(input) || !nativeExcelExplicitPrice(write) || !nativeExcelExplicitPrice(read))) {
			return false
		}
	}
	return true
}

// Called before any request-body conversion or upstream network request.
func (s *OpenAIGatewayService) prepareNativeExcelBilling(ctx context.Context, c *gin.Context, account *Account, body []byte) (*nativeExcelBillingPricing, error) {
	if !isNativeExcelManagedBillingAccount(account) {
		return nil, nil
	}
	var apiKey *APIKey
	if c != nil {
		apiKey = getAPIKeyFromContext(c)
	}
	pricing, err := s.resolveNativeExcelBillingPricing(ctx, account, apiKey, gjson.GetBytes(body, "model").String())
	if err != nil {
		terminal := nativeExcelError(http.StatusServiceUnavailable, "Excel model pricing is unavailable; no upstream request was sent")
		return nil, s.handleOpenAIUpstreamTransportError(ctx, c, account, terminal, true)
	}
	return pricing, nil
}

func (s *OpenAIGatewayService) calculateNativeExcelUsageCost(ctx context.Context, result *OpenAIForwardResult, apiKey *APIKey, multiplier, searchMultiplier float64, tokens UsageTokens, serviceTier string, longContextBillingGate *bool, pricingAt time.Time) (*CostBreakdown, error) {
	pricing := result.nativeExcelPricing
	cost, err := s.billingService.CalculateCostUnified(CostInput{
		Ctx: ctx, Model: pricing.baseModel, Tokens: tokens, RequestCount: 1,
		RateMultiplier: multiplier, PricingAt: pricingAt, ServiceTier: serviceTier,
		ReasoningEffort: optionalStringValue(result.ReasoningEffort),
		Resolver:        pricing.resolver, Resolved: pricing.resolved,
		LongContextBillingEnabled: longContextBillingGate,
	})
	if err != nil {
		return nil, err
	}
	if result.SearchCount > 0 {
		searchCost := s.billingService.CalculateSearchCost(result.SearchCount, groupSearchPricePer1kFromAPIKey(apiKey), searchMultiplier)
		cost.TotalCost += searchCost.TotalCost
		cost.ActualCost += searchCost.ActualCost
	}
	return cost, nil
}
