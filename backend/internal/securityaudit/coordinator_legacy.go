package securityaudit

import (
	"context"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

type LegacyModerationAdapter struct {
	service *service.ContentModerationService
}

func NewLegacyModerationAdapter(svc *service.ContentModerationService) LegacyEngine {
	return &LegacyModerationAdapter{service: svc}
}

func (a *LegacyModerationAdapter) Check(ctx context.Context, req Request) (*LegacyDecision, error) {
	if a == nil || a.service == nil {
		return nil, nil
	}
	decision, err := a.service.Check(ctx, service.ContentModerationCheckInput{
		DeferEnforcement: true, EnforcementID: req.EnforcementID, RequestID: req.RequestID, UserID: req.UserID, UserEmail: req.UserEmail,
		APIKeyID: req.APIKeyID, APIKeyName: req.APIKeyName, GroupID: cloneInt64Ptr(req.GroupID),
		GroupName: req.GroupName, Endpoint: req.Endpoint, Provider: req.Provider,
		Model: req.Model, Protocol: req.Protocol, Body: req.Body,
	})
	if err != nil || decision == nil {
		return nil, err
	}
	return &LegacyDecision{
		EnforcementLog: decision.EnforcementLog, Allowed: decision.Allowed, Blocked: decision.Blocked, Flagged: decision.Flagged,
		Message: decision.Message, StatusCode: decision.StatusCode,
		ErrorCode: "content_policy_violation", Action: decision.Action,
	}, nil
}

func (a *LegacyModerationAdapter) Finalize(ctx context.Context, req Request, decision *Decision) error {
	if a == nil || a.service == nil {
		return nil
	}
	var log *service.ContentModerationLog
	if decision.Legacy != nil {
		log = decision.Legacy.EnforcementLog
	}
	// A warning, missing result, malformed response or transport failure is not a confirmed violation.
	guardBlocked := decision.Prompt != nil && decision.Prompt.Kind == DecisionBlock && decision.Prompt.Result != nil && decision.Prompt.Result.Action == ActionBlock && len(decision.Prompt.Result.UnknownCategories) == 0 && len(decision.Prompt.Result.Categories) > 0
	guardUncertain := (decision.Legacy != nil && decision.Legacy.StatusCode >= 500) || req.AsynchronousPrompt || (decision.Prompt != nil && decision.Prompt.Kind != DecisionAllow && !guardBlocked)
	guardClean := decision.Prompt != nil && decision.Prompt.Kind == DecisionAllow && decision.Prompt.Result != nil && decision.Prompt.Result.Action == ActionAllow
	category := ""
	if guardBlocked {
		category = "prompt_guard:" + strings.Join(decision.Prompt.Result.Categories, ",")
	}
	return a.service.FinalizeGatewayEnforcement(ctx, service.ContentModerationCheckInput{
		EnforcementID: req.EnforcementID, RequestID: req.RequestID, UserID: req.UserID, UserEmail: req.UserEmail,
		APIKeyID: req.APIKeyID, APIKeyName: req.APIKeyName, GroupID: req.GroupID, GroupName: req.GroupName,
		Endpoint: req.Endpoint, Provider: req.Provider, Model: req.Model,
	}, log, guardBlocked, guardUncertain, guardClean, category)
}
