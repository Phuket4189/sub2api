package service

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/geminicli"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"sort"
	"strings"
)

func directPlazaModels(g *Group, discovered []string, catalog *PricingService, defaults bool) []PlazaModel {
	if g == nil {
		return nil
	}
	names := append([]string(nil), discovered...)
	for _, p := range g.ModelPricing {
		if p.Platform != "" && p.Platform != g.Platform {
			continue
		}
		for _, n := range p.Models {
			if !strings.ContainsAny(n, "*?") {
				names = append(names, n)
			}
		}
	}
	if g.ModelAllowlist.Enabled {
		for _, n := range g.ModelAllowlist.Models {
			if !strings.ContainsAny(n, "*?") {
				names = append(names, n)
			}
		}
	}
	if len(names) == 0 && defaults {
		switch g.Platform {
		case PlatformOpenAI:
			names = openai.DefaultModelIDs()
		case PlatformAnthropic:
			names = claude.DefaultModelIDs()
		case PlatformGrok:
			names = xai.DefaultModelIDs()
		case PlatformGemini:
			for _, m := range geminicli.DefaultModels {
				names = append(names, m.ID)
			}
		}
	}
	seen := map[string]bool{}
	supported := []SupportedModel{}
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" || strings.ContainsAny(n, "*?") || seen[n] || !g.ModelAllowlist.Allows(n) {
			continue
		}
		seen[n] = true
		var price *ChannelModelPricing
		if p := matchGroupModelPricing(g, n); p != nil {
			cloned := p.Clone()
			price = &cloned
		}
		supported = append(supported, SupportedModel{Name: n, Platform: g.Platform, Pricing: price})
	}
	fillGlobalPricingFallback(catalog, supported)
	out := make([]PlazaModel, 0, len(supported))
	for _, m := range supported {
		out = append(out, PlazaModel{Name: m.Name, Platform: m.Platform, Pricing: m.Pricing})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
