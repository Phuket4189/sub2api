package config

import (
	"github.com/spf13/viper"
	"math"
	"strings"
	"testing"
)

func TestRetailServiceTierConfigYAML(t *testing.T) {
	v := viper.New()
	v.SetConfigType("yaml")
	if err := v.ReadConfig(strings.NewReader("pricing:\n  model_retail_service_tier_multipliers:\n    - model: gpt-6.2-astra\n      multipliers:\n        priority: 2\n        ultrafast: 6\n")); err != nil {
		t.Fatal(err)
	}
	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		t.Fatal(err)
	}
	entries := cfg.Pricing.ModelRetailServiceTierMultipliers
	if len(entries) != 1 || entries[0].Model != "gpt-6.2-astra" || entries[0].Multipliers["ultrafast"] != 6 {
		t.Fatalf("model lost during Viper decoding: %#v", entries)
	}
}

func TestValidateRetailServiceTierMultipliers(t *testing.T) {
	if err := (PricingConfig{}).ValidateRetailServiceTierMultipliers(); err != nil {
		t.Fatal(err)
	}
	makeConfig := func(model, tier string, value float64) PricingConfig {
		return PricingConfig{ModelRetailServiceTierMultipliers: []ModelRetailServiceTierPolicy{{Model: model, Multipliers: map[string]float64{tier: value}}}}
	}
	if err := makeConfig("gpt-6.2-astra", "ultrafast", 6).ValidateRetailServiceTierMultipliers(); err != nil {
		t.Fatal(err)
	}
	for _, n := range []float64{0, -1, math.Inf(1), math.NaN()} {
		if err := makeConfig("gpt-6.2-astra", "priority", n).ValidateRetailServiceTierMultipliers(); err == nil {
			t.Fatalf("accepted %v", n)
		}
	}
	for _, tier := range []string{"fast", "turbo", "default"} {
		if err := makeConfig("gpt-6.2-astra", tier, 2).ValidateRetailServiceTierMultipliers(); err == nil {
			t.Fatalf("accepted config tier %s", tier)
		}
	}
	for _, model := range []string{"", "GPT-6.2-ASTRA", "gpt-*", " gpt-6.2-sol"} {
		if err := makeConfig(model, "priority", 2).ValidateRetailServiceTierMultipliers(); err == nil {
			t.Fatalf("accepted model %q", model)
		}
	}
	cfg := makeConfig("gpt-6.2-astra", "priority", 2)
	cfg.ModelRetailServiceTierMultipliers = append(cfg.ModelRetailServiceTierMultipliers, cfg.ModelRetailServiceTierMultipliers[0])
	if err := cfg.ValidateRetailServiceTierMultipliers(); err == nil {
		t.Fatal("accepted duplicate model")
	}
}
