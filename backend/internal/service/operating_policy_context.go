package service

import (
	"context"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

type operatingRequestContextKey struct{}
type platformOperatingRequestContextKey struct{}

// WithPlatformOperatingRequest marks a server-side platform operation that is
// dispatched through the API-key gateway. It is never derived from HTTP headers.
func WithPlatformOperatingRequest(ctx context.Context) context.Context {
	return context.WithValue(ctx, platformOperatingRequestContextKey{}, true)
}

func IsPlatformOperatingRequest(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	marked, _ := ctx.Value(platformOperatingRequestContextKey{}).(bool)
	return marked
}

func operatingRequestFromContext(ctx context.Context) (operatingRequestContext, bool) {
	if !IsPlatformOperatingRequest(ctx) {
		return operatingRequestContext{}, false
	}
	r, ok := ctx.Value(operatingRequestContextKey{}).(operatingRequestContext)
	return r, ok
}

type operatingRequestContext struct {
	settings    *SettingService
	user, group int64
	region      string
	policy      *OperatingPolicy
}

func WithOperatingRequest(ctx context.Context, s *SettingService, user, group int64) context.Context {
	return context.WithValue(WithPlatformOperatingRequest(ctx), operatingRequestContextKey{}, operatingRequestContext{settings: s, user: user, group: group})
}
func WithOperatingRequestResolved(ctx context.Context, s *SettingService, user, group int64, p *OperatingPolicy, region string) context.Context {
	return context.WithValue(WithPlatformOperatingRequest(ctx), operatingRequestContextKey{}, operatingRequestContext{settings: s, user: user, group: group, region: region, policy: p})
}
func operatingContextRegion(ctx context.Context, r operatingRequestContext, p *OperatingPolicy) (string, error) {
	if p.RegionSource == "fixed" {
		return p.FixedRegion, nil
	}
	if r.region != "" {
		return r.region, nil
	}
	return r.settings.OperatingRegion(ctx, p, r.user)
}
func CheckOperatingRequest(ctx context.Context, model string) error {
	r, ok := operatingRequestFromContext(ctx)
	if !ok {
		return nil
	}
	p, err := r.settings.GetOperatingPolicy(ctx)
	if err != nil {
		return err
	}
	region, err := operatingContextRegion(ctx, r, p)
	if err != nil {
		return err
	}
	return OperatingPolicyError(p, p.ModelAccess(region, r.group, model))
}

// Account mappings are checked during scheduling, before any upstream send.
// This checks both public and actual upstream names for mixed model groups.
func CheckOperatingAccount(ctx context.Context, a *Account, group *int64, model string) error {
	r, ok := operatingRequestFromContext(ctx)
	if !ok {
		return nil
	}
	target := r.group
	if group != nil {
		target = *group
	}
	p, err := r.settings.GetOperatingPolicy(ctx)
	if err != nil {
		return err
	}
	region, err := operatingContextRegion(ctx, r, p)
	if err != nil {
		return err
	}
	if err = OperatingPolicyError(p, p.ModelAccess(region, target, model)); err != nil {
		return err
	}
	if a == nil {
		return operatingRoutingDenied()
	}
	mapped := a.GetMappedModel(model)
	if a.Platform == PlatformAntigravity {
		mapped = mapAntigravityModel(a, model)
	}
	if a.IsBedrock() {
		if v, ok := ResolveBedrockModelID(a, model); ok {
			mapped = v
		}
	}
	if mapped == "" {
		return operatingRoutingDenied()
	}
	return OperatingPolicyError(p, p.ModelAccess(region, target, mapped))
}
func HasOperatingRequest(ctx context.Context) bool {
	_, ok := operatingRequestFromContext(ctx)
	return ok
}

func operatingRoutingDenied() error {
	return infraerrors.Forbidden("OPERATING_POLICY_RESTRICTED", "当前运营模式不允许此上游模型映射或跨分组兜底")
}

func CheckOperatingRequestFresh(ctx context.Context, model string) error {
	r, ok := operatingRequestFromContext(ctx)
	if !ok {
		return nil
	}
	p, err := r.settings.GetOperatingPolicy(ctx)
	if err != nil {
		return err
	}
	region, err := r.settings.OperatingRegion(ctx, p, r.user)
	if err != nil {
		return err
	}
	return OperatingPolicyError(p, p.ModelAccess(region, r.group, model))
}
func OperatingRequestNeedsModelCheck(ctx context.Context) bool {
	r, ok := operatingRequestFromContext(ctx)
	if !ok {
		return false
	}
	p := r.policy
	if p == nil {
		return true
	}
	region, err := operatingContextRegion(ctx, r, p)
	return err != nil || p.Mode != "all_models" || p.GroupAccess(region, r.group).ModelRestrictions
}
func WithOperatingTargetGroup(ctx context.Context, target int64, model string) (context.Context, error) {
	r, ok := operatingRequestFromContext(ctx)
	if !ok {
		return ctx, nil
	}
	p, err := r.settings.GetOperatingPolicy(ctx)
	if err != nil {
		return ctx, err
	}
	region, err := operatingContextRegion(ctx, r, p)
	if err != nil {
		return ctx, err
	}
	if err = OperatingPolicyError(p, p.ModelAccess(region, target, model)); err != nil {
		return ctx, err
	}
	r.group = target
	r.policy = p
	return context.WithValue(ctx, operatingRequestContextKey{}, r), nil
}
