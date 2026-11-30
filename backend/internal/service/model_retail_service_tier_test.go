package service

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/tidwall/gjson"
)

func TestModelRetailServiceTierMultipliers(t *testing.T) {
	cfg := &config.Config{}
	cfg.Pricing.ModelRetailServiceTierMultipliers = []config.ModelRetailServiceTierPolicy{
		{Model: "gpt-6.2-astra", Multipliers: map[string]float64{"priority": 2, "ultrafast": 6}},
		{Model: "gpt-6.2-sol", Multipliers: map[string]float64{"priority": 2, "ultrafast": 6}},
		{Model: "gpt-6-astra", Multipliers: map[string]float64{"priority": 2.5, "ultrafast": 8}},
		{Model: "gpt-6.1-sol", Multipliers: map[string]float64{"priority": 2.5, "ultrafast": 8}},
	}
	svc := NewBillingService(cfg, nil)
	longWrite := 5e-6
	base := &ModelPricing{InputPricePerToken: 2e-6, OutputPricePerToken: 10e-6,
		CacheReadPricePerToken: .2e-6, CacheCreationPricePerToken: 2.5e-6,
		CacheCreationPriceExplicit: true, CacheCreation12hPricePerToken: &longWrite,
		InputPricePerTokenPriority: 4e-6, OutputPricePerTokenPriority: 20e-6,
		CacheReadPricePerTokenPriority: .4e-6, CacheCreationPricePerTokenPriority: 5e-6}
	tokens := UsageTokens{InputTokens: 1000, OutputTokens: 1000, CacheReadTokens: 1000,
		CacheCreationTokens: 1000, CacheCreation30mTokens: 400, CacheCreation12hTokens: 600}
	for _, entry := range cfg.Pricing.ModelRetailServiceTierMultipliers {
		model, policy := entry.Model, entry.Multipliers
		pricing := svc.applyModelSpecificPricingPolicyEx(model, base, false, time.Time{})
		standard := svc.computeTokenBreakdown(pricing, tokens, .1, "default", false)
		for _, tier := range []string{"fast", "priority", "ultrafast"} {
			key := tier
			if key == "fast" {
				key = "priority"
			}
			for repeat := 0; repeat < 2; repeat++ {
				got := svc.computeTokenBreakdown(pricing, tokens, .1, tier, false)
				if math.Abs(got.TotalCost-standard.TotalCost*policy[key]) > 1e-12 || math.Abs(got.ActualCost-standard.ActualCost*policy[key]) > 1e-12 {
					t.Fatalf("%s/%s got %#v standard %#v factor %v", model, tier, got, standard, policy[key])
				}
			}
		}
	}
	if base.RetailServiceTierMultipliers != nil || base.InputPricePerTokenPriority != 4e-6 || *base.CacheCreation12hPricePerToken != longWrite {
		t.Fatal("shared price card mutated")
	}
}

func TestRetailServiceTierOptInAndPriorityExclusion(t *testing.T) {
	svc := NewBillingService(&config.Config{}, nil)
	base := &ModelPricing{InputPricePerToken: 1, OutputPricePerToken: 1, InputPricePerTokenPriority: 3, OutputPricePerTokenPriority: 3}
	tokens := UsageTokens{InputTokens: 1, OutputTokens: 1}
	if got := svc.computeTokenBreakdown(base, tokens, 1, "priority", false).TotalCost; got != 6 {
		t.Fatalf("catalog priority changed: %v", got)
	}
	svc.cfg.Pricing.ModelRetailServiceTierMultipliers = []config.ModelRetailServiceTierPolicy{{Model: "gpt-6.2-astra", Multipliers: map[string]float64{"priority": 2, "ultrafast": 6}}}
	p := svc.withModelRetailServiceTierPolicy("gpt-6.2-astra", base)
	if got := svc.computeTokenBreakdown(p, tokens, 1, "priority", false).TotalCost; got != 4 {
		t.Fatalf("double multiplied priority: %v", got)
	}
	if got := svc.computeTokenBreakdown(p, tokens, 1, "ultrafast", false).TotalCost; got != 12 {
		t.Fatalf("double multiplied ultrafast: %v", got)
	}
	if svc.withModelRetailServiceTierPolicy("other-model", base) != base {
		t.Fatal("policy leaked to other model")
	}
}

func TestGPT62UltrafastPricingNoEarlyReturn(t *testing.T) {
	svc := NewBillingService(&config.Config{}, nil)
	for _, model := range []string{"gpt-6.2-astra", "gpt-6.2-sol"} {
		if !openAIModelSupportsUltrafast(model) {
			t.Fatalf("tier gate missing %s", model)
		}
		p := svc.applyModelSpecificPricingPolicyEx(model, &ModelPricing{InputPricePerToken: 1, CacheCreationPriceExplicit: true}, false, time.Time{})
		if p.UltrafastMultiplier != 6 {
			t.Fatalf("%s multiplier=%v", model, p.UltrafastMultiplier)
		}
		if got := svc.computeTokenBreakdown(p, UsageTokens{InputTokens: 1}, 1, "ultrafast", false).TotalCost; got != 6 {
			t.Fatalf("%s cost=%v", model, got)
		}
	}
}

func TestRetailTierOAuthResponseBilling(t *testing.T) {
	for _, tc := range []struct{ kind, requested, observed, want string }{
		{AccountTypeOAuth, "ultrafast", "default", "ultrafast"},
		{AccountTypeAPIKey, "ultrafast", "default", "default"},
		{AccountTypeAPIKey, "ultrafast", "priority", "priority"},
		{AccountTypeAPIKey, "priority", "ultrafast", "priority"},
		{AccountTypeAPIKey, "ultrafast", "", "ultrafast"},
	} {
		a := &Account{Platform: PlatformOpenAI, Type: tc.kind}
		if got := ResolveOpenAIServiceTierBilling(a, tc.requested, tc.observed); got.Billing != tc.want {
			t.Fatalf("%+v got %+v", tc, got)
		}
	}
}

func TestRetailTierFieldAndWSValidation(t *testing.T) {
	svc := &OpenAIGatewayService{}
	account := &Account{Platform: PlatformOpenAI}
	for _, raw := range []string{"fast", "priority", "ultrafast", "default", "auto", "flex", "scale"} {
		body := []byte(`{"type":"response.create","service_tier":"` + raw + `"}`)
		want := raw
		if raw == "fast" {
			want = "priority"
		}
		tier, err := ValidateOpenAIServiceTierField(body)
		if err != nil || tier != want {
			t.Fatalf("%s tier=%s err=%v", raw, tier, err)
		}
		out, blocked, err := svc.applyOpenAIFastPolicyToWSResponseCreate(context.Background(), account, "gpt-6.2-astra", body)
		if err != nil || blocked != nil || gjson.GetBytes(out, "service_tier").String() != want {
			t.Fatalf("WS %s out=%s err=%v blocked=%v", raw, out, err, blocked)
		}
	}
	for _, raw := range []string{`"turbo"`, `""`, `3`, `true`, `{}`} {
		body := []byte(`{"type":"response.create","service_tier":` + raw + `}`)
		if _, err := ValidateOpenAIServiceTierField(body); err == nil {
			t.Fatalf("accepted %s", raw)
		}
		if _, _, err := svc.applyOpenAIFastPolicyToWSResponseCreate(context.Background(), account, "gpt-6.2-astra", body); err == nil {
			t.Fatalf("WS accepted %s", raw)
		}
	}
}
