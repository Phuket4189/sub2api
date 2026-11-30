package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"sort"
	"strconv"
	"strings"
	"time"
)

const SettingKeyOperatingPolicy = "operating_policy_v1"

type OperatingClass string
type OperatingModelRule struct {
	Model           string         `json:"model"`
	Classification  OperatingClass `json:"classification"`
	DisabledRegions []string       `json:"disabled_regions"`
}
type OperatingGroupRule struct {
	GroupID         int64                `json:"group_id"`
	Classification  OperatingClass       `json:"classification"`
	DisabledRegions []string             `json:"disabled_regions"`
	Models          []OperatingModelRule `json:"models"`
}
type OperatingPolicy struct {
	Mode                 string                      `json:"mode"`
	RegionSource         string                      `json:"region_source"`
	FixedRegion          string                      `json:"fixed_region"`
	Message              string                      `json:"message"`
	Groups               []OperatingGroupRule        `json:"groups"`
	CustomAllowedClasses map[string][]OperatingClass `json:"custom_allowed_classes"`
}
type OperatingAccess struct {
	Allowed           bool     `json:"allowed"`
	Reason            string   `json:"reason"`
	ModelRestrictions bool     `json:"model_restrictions"`
	AllowedModels     []string `json:"allowed_models"`
	DeniedModels      []string `json:"denied_models"`
}
type OperatingGroupAccess struct {
	GroupID int64 `json:"group_id"`
	OperatingAccess
}
type OperatingSummary struct {
	Mode                string                 `json:"mode"`
	Region              string                 `json:"region"`
	RegionSource        string                 `json:"region_source"`
	Message             string                 `json:"message"`
	TemporaryLocaleRule bool                   `json:"temporary_locale_rule"`
	Groups              []OperatingGroupAccess `json:"groups"`
}
type cachedOperatingPolicy struct {
	policy  *OperatingPolicy
	expires time.Time
}

func DefaultOperatingPolicy() OperatingPolicy {
	return OperatingPolicy{Mode: "all_models", RegionSource: "user_locale", FixedRegion: "mainland", Groups: []OperatingGroupRule{}, CustomAllowedClasses: map[string][]OperatingClass{"mainland": {}, "overseas": {}}}
}
func operatingValidClass(c OperatingClass) bool {
	return c == "domestic" || c == "open_source" || c == "overseas" || c == "unclassified"
}
func operatingValidRegion(r string) bool { return r == "mainland" || r == "overseas" }
func ValidateOperatingPolicy(p *OperatingPolicy) error {
	switch p.Mode {
	case "all_models", "regional", "domestic_only", "open_source_only", "custom", "maintenance", "closed":
	default:
		return fmt.Errorf("invalid operating mode")
	}
	if p.RegionSource != "user_locale" && p.RegionSource != "fixed" {
		return fmt.Errorf("invalid region source")
	}
	if !operatingValidRegion(p.FixedRegion) {
		return fmt.Errorf("invalid fixed region")
	}
	if len(p.Message) > 2000 || len(p.Groups) > 1000 {
		return fmt.Errorf("operating policy is too large")
	}
	checkRegions := func(rs []string) error {
		for _, r := range rs {
			if !operatingValidRegion(r) {
				return fmt.Errorf("invalid disabled region")
			}
		}
		return nil
	}
	seen := map[int64]bool{}
	count := 0
	for _, g := range p.Groups {
		if g.GroupID <= 0 || seen[g.GroupID] || !operatingValidClass(g.Classification) {
			return fmt.Errorf("invalid or duplicate operating group")
		}
		seen[g.GroupID] = true
		if err := checkRegions(g.DisabledRegions); err != nil {
			return err
		}
		models := map[string]bool{}
		for _, m := range g.Models {
			count++
			if strings.TrimSpace(m.Model) != m.Model || m.Model == "" || len(m.Model) > 256 || strings.ContainsAny(m.Model, "*?\r\n") || models[m.Model] || !operatingValidClass(m.Classification) {
				return fmt.Errorf("invalid or duplicate model classification")
			}
			models[m.Model] = true
			if err := checkRegions(m.DisabledRegions); err != nil {
				return err
			}
		}
	}
	if count > 10000 {
		return fmt.Errorf("too many model classifications")
	}
	for r, classes := range p.CustomAllowedClasses {
		if !operatingValidRegion(r) {
			return fmt.Errorf("invalid custom region")
		}
		for _, c := range classes {
			if !operatingValidClass(c) || c == "unclassified" {
				return fmt.Errorf("unclassified models cannot be enabled in restricted mode")
			}
		}
	}
	return nil
}
func (s *SettingService) GetOperatingPolicy(ctx context.Context) (*OperatingPolicy, error) {
	if s == nil || s.settingRepo == nil {
		p := DefaultOperatingPolicy()
		return &p, nil
	}
	s.operatingPolicyMu.Lock()
	defer s.operatingPolicyMu.Unlock()
	if cached := s.operatingPolicyCache; cached != nil && time.Now().Before(cached.expires) {
		return cached.policy, nil
	}
	raw, err := s.settingRepo.GetValue(ctx, SettingKeyOperatingPolicy)
	if err != nil && !errors.Is(err, ErrSettingNotFound) {
		return nil, err
	}
	p := DefaultOperatingPolicy()
	if err == nil && strings.TrimSpace(raw) == "" {
		return nil, fmt.Errorf("empty saved operating policy")
	}
	if raw != "" {
		p = OperatingPolicy{}
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			return nil, fmt.Errorf("invalid saved operating policy: %w", err)
		}
	}
	if err := ValidateOperatingPolicy(&p); err != nil {
		return nil, err
	}
	s.operatingPolicyCache = &cachedOperatingPolicy{&p, time.Now().Add(time.Second)}
	return &p, nil
}
func (s *SettingService) SaveOperatingPolicy(ctx context.Context, p OperatingPolicy) error {
	if err := ValidateOperatingPolicy(&p); err != nil {
		return infraerrors.BadRequest("INVALID_OPERATING_POLICY", err.Error())
	}
	if p.Groups == nil {
		p.Groups = []OperatingGroupRule{}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	s.operatingPolicyMu.Lock()
	err = s.settingRepo.Set(ctx, SettingKeyOperatingPolicy, string(raw))
	if err == nil {
		s.operatingPolicyCache = nil
	}
	s.operatingPolicyMu.Unlock()
	if err != nil {
		return err
	}
	if s.onUpdate != nil {
		s.onUpdate()
	}
	return nil
}
func (s *SettingService) SaveOperatingLocale(ctx context.Context, user int64, locale string) error {
	if user <= 0 || (locale != "zh" && locale != "en") {
		return infraerrors.BadRequest("INVALID_OPERATING_LOCALE", "locale must be zh or en")
	}
	return s.settingRepo.Set(ctx, "operating_user_locale:"+strconv.FormatInt(user, 10), locale)
}
func (s *SettingService) OperatingRegion(ctx context.Context, p *OperatingPolicy, user int64) (string, error) {
	if p.RegionSource == "fixed" {
		return p.FixedRegion, nil
	}
	if s == nil || s.settingRepo == nil || user <= 0 {
		return "mainland", nil
	}
	locale, err := s.settingRepo.GetValue(ctx, "operating_user_locale:"+strconv.FormatInt(user, 10))
	if err != nil && !errors.Is(err, ErrSettingNotFound) {
		return "", err
	}
	if locale == "en" {
		return "overseas", nil
	}
	return "mainland", nil
}
func (p *OperatingPolicy) group(id int64) *OperatingGroupRule {
	for i := range p.Groups {
		if p.Groups[i].GroupID == id {
			return &p.Groups[i]
		}
	}
	return nil
}
func operatingContains(list []string, value string) bool {
	for _, v := range list {
		if v == value {
			return true
		}
	}
	return false
}
func (p *OperatingPolicy) classAllowed(region string, class OperatingClass) bool {
	switch p.Mode {
	case "all_models":
		return true
	case "regional":
		return region == "overseas" || (class == "domestic" || class == "open_source")
	case "domestic_only":
		return class == "domestic"
	case "open_source_only":
		return class == "open_source"
	case "custom":
		for _, c := range p.CustomAllowedClasses[region] {
			if c == class && class != "unclassified" {
				return true
			}
		}
	}
	return false
}
func (p *OperatingPolicy) Stopped() bool { return p.Mode == "maintenance" || p.Mode == "closed" }
func (p *OperatingPolicy) GroupAccess(region string, id int64) OperatingAccess {
	a := OperatingAccess{Allowed: true, DeniedModels: []string{}}
	if p.Stopped() {
		a.Allowed = false
		a.Reason = p.Message
		if a.Reason == "" {
			a.Reason = "平台操作暂时暂停"
		}
		return a
	}
	g := p.group(id)
	if g != nil && operatingContains(g.DisabledRegions, region) {
		a.Allowed = false
		a.Reason = "该分组在当前运营区域暂不可用"
		return a
	}
	restrictClass := p.Mode != "all_models" && !(p.Mode == "regional" && region == "overseas")
	if g != nil {
		for _, m := range g.Models {
			if operatingContains(m.DisabledRegions, region) {
				a.DeniedModels = append(a.DeniedModels, m.Model)
			}
		}
		sort.Strings(a.DeniedModels)
	}
	if !restrictClass {
		a.ModelRestrictions = len(a.DeniedModels) > 0
		return a
	}
	class := OperatingClass("unclassified")
	if g != nil {
		class = g.Classification
	}
	if g != nil && len(g.Models) > 0 {
		a.ModelRestrictions = true
		a.AllowedModels = []string{}
		for _, m := range g.Models {
			if !operatingContains(m.DisabledRegions, region) && p.classAllowed(region, m.Classification) {
				a.AllowedModels = append(a.AllowedModels, m.Model)
			}
		}
		sort.Strings(a.AllowedModels)
		a.Allowed = len(a.AllowedModels) > 0
	} else if !p.classAllowed(region, class) {
		a.Allowed = false
	}
	if !a.Allowed {
		a.Reason = "该分组不符合当前区域的模型供应范围，或尚未完成模型分类"
	}
	return a
}
func (p *OperatingPolicy) ModelAccess(region string, id int64, model string) OperatingAccess {
	a := p.GroupAccess(region, id)
	if !a.Allowed {
		return a
	}
	model = strings.TrimPrefix(model, "models/")
	if operatingContains(a.DeniedModels, model) || (a.AllowedModels != nil && !operatingContains(a.AllowedModels, model)) {
		a.Allowed = false
		a.Reason = "该模型不符合当前区域的模型供应范围，或尚未完成分类"
	}
	return a
}
func OperatingPolicyError(p *OperatingPolicy, a OperatingAccess) error {
	if a.Allowed {
		return nil
	}
	if p.Mode == "maintenance" {
		return infraerrors.ServiceUnavailable("OPERATING_MAINTENANCE", a.Reason)
	}
	if p.Mode == "closed" {
		return infraerrors.ServiceUnavailable("OPERATING_CLOSED", a.Reason)
	}
	return infraerrors.Forbidden("OPERATING_POLICY_RESTRICTED", a.Reason)
}
func (s *APIKeyService) ConfigureOperatingPolicy(settings *SettingService) {
	s.operatingSettings = settings
	if s.gacha != nil {
		s.gacha.operatingSettings = settings
	}
}
func (s *APIKeyService) OperatingSettings() *SettingService { return s.operatingSettings }
func (s *APIKeyService) CheckOperatingGroup(ctx context.Context, user int64, group *int64) error {
	return s.operatingSettings.CheckOperatingGroup(ctx, user, group)
}
func (s *SettingService) CheckOperatingGroup(ctx context.Context, user int64, group *int64) error {
	p, err := s.GetOperatingPolicy(ctx)
	if err != nil {
		return infraerrors.ServiceUnavailable("OPERATING_POLICY_UNAVAILABLE", "运营策略暂不可用")
	}
	region, err := s.OperatingRegion(ctx, p, user)
	if err != nil {
		return infraerrors.ServiceUnavailable("OPERATING_POLICY_UNAVAILABLE", "区域设置暂不可用")
	}
	id := int64(0)
	if group != nil {
		id = *group
	}
	return OperatingPolicyError(p, p.GroupAccess(region, id))
}
func (s *APIKeyService) OperatingSummary(ctx context.Context, user int64) (*OperatingSummary, error) {
	p, err := s.operatingSettings.GetOperatingPolicy(ctx)
	if err != nil {
		return nil, err
	}
	region, err := s.operatingSettings.OperatingRegion(ctx, p, user)
	if err != nil {
		return nil, err
	}
	groups, err := s.GetAvailableGroups(ctx, user)
	if err != nil {
		return nil, err
	}
	out := &OperatingSummary{Mode: p.Mode, Region: region, RegionSource: p.RegionSource, Message: p.Message, TemporaryLocaleRule: p.RegionSource == "user_locale", Groups: []OperatingGroupAccess{}}
	for _, g := range groups {
		out.Groups = append(out.Groups, OperatingGroupAccess{g.ID, p.GroupAccess(region, g.ID)})
	}
	return out, nil
}

func (s *APIKeyService) fillOperatingAccess(ctx context.Context, user int64, keys []APIKey) error {
	p, err := s.operatingSettings.GetOperatingPolicy(ctx)
	if err != nil {
		return err
	}
	region, err := s.operatingSettings.OperatingRegion(ctx, p, user)
	if err != nil {
		return err
	}
	for i := range keys {
		id := int64(0)
		if keys[i].GroupID != nil {
			id = *keys[i].GroupID
		}
		a := p.GroupAccess(region, id)
		keys[i].OperatingAccess = &a
	}
	return nil
}

func (p *OperatingPolicy) RestrictsOperatingClasses(region string) bool {
	return p.Mode != "all_models" && !(p.Mode == "regional" && region == "overseas")
}
