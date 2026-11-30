package service

import (
	"context"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// CheckOperatingWebSocket runs for each new generation, including on sockets
// opened before an administrator changed the operating policy.
func CheckOperatingWebSocket(ctx context.Context) error {
	r, ok := operatingRequestFromContext(ctx)
	if !ok {
		return nil
	}
	p, err := r.settings.GetOperatingPolicy(ctx)
	if err != nil {
		return infraerrors.ServiceUnavailable("OPERATING_POLICY_UNAVAILABLE", "运营策略暂不可用")
	}
	region, err := r.settings.OperatingRegion(ctx, p, r.user)
	if err != nil {
		return infraerrors.ServiceUnavailable("OPERATING_POLICY_UNAVAILABLE", "区域设置暂不可用")
	}
	access := p.GroupAccess(region, r.group)
	if err := OperatingPolicyError(p, access); err != nil {
		return err
	}
	if p.Mode != "all_models" || access.ModelRestrictions {
		return infraerrors.Forbidden("OPERATING_POLICY_RESTRICTED", "运营模式已变更，请使用 HTTP API 重新发起请求")
	}
	// A socket keeps a connection-scoped account. When any fallback group has
	// regional blocks, use HTTP so each new request resolves its current scope.
	for _, group := range p.Groups {
		if operatingContains(group.DisabledRegions, region) {
			return infraerrors.Forbidden("OPERATING_POLICY_RESTRICTED", "当前区域配置了分组限制，请使用 HTTP API")
		}
		for _, model := range group.Models {
			if operatingContains(model.DisabledRegions, region) {
				return infraerrors.Forbidden("OPERATING_POLICY_RESTRICTED", "当前区域配置了模型限制，请使用 HTTP API")
			}
		}
	}
	return nil
}
