package handler

import (
	"crypto/sha256"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/requesttiming"
	"github.com/Wei-Shaw/sub2api/internal/securityaudit"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

const securityAuditCompletedContextKey = "sub2api.security_audit.completed"
const securityAuditWSTurnContextKey = "sub2api.security_audit.ws_turn"
const securityAuditWSDedupeContextKey = "sub2api.security_audit.ws_dedupe"

type securityAuditWSDedupeEntry struct {
	stage        string
	turn         int
	bodyHash     [sha256.Size]byte
	decision     *securityaudit.Decision
	auditEnabled bool
}

// cachesSecurityAuditCompletion reports whether a successful audit may be
// reused for the rest of the gin request. WebSocket turns share one Context
// across many response.create frames and must be audited independently.
func cachesSecurityAuditCompletion(stage string) bool {
	switch strings.TrimSpace(stage) {
	case "", "http":
		return true
	default:
		return false
	}
}

func isSecurityAuditWebSocketStage(stage string) bool {
	switch strings.TrimSpace(stage) {
	case "first_turn", "subsequent_turn":
		return true
	default:
		return false
	}
}

func (h *GatewayHandler) checkSecurityAudit(c *gin.Context, reqLog *zap.Logger, apiKey *service.APIKey, subject middleware2.AuthSubject, protocol, model string, body []byte) *securityaudit.Decision {
	if h == nil {
		return nil
	}
	return runSecurityAudit(c, reqLog, h.securityAuditCoordinator, h.contentModerationService, apiKey, subject, protocol, model, body, "http", h.securityPolicyService, h.userRequestTestForward)
}

func (h *OpenAIGatewayHandler) checkSecurityAudit(c *gin.Context, reqLog *zap.Logger, apiKey *service.APIKey, subject middleware2.AuthSubject, protocol, model string, body []byte) *securityaudit.Decision {
	if h == nil {
		return nil
	}
	return runSecurityAudit(c, reqLog, h.securityAuditCoordinator, h.contentModerationService, apiKey, subject, protocol, model, body, "http", h.securityPolicyService, h.userRequestTestForward)
}

func (h *OpenAIGatewayHandler) checkSecurityAuditStage(c *gin.Context, reqLog *zap.Logger, apiKey *service.APIKey, subject middleware2.AuthSubject, protocol, model string, body []byte, stage string) *securityaudit.Decision {
	if h == nil {
		return nil
	}
	return runSecurityAudit(c, reqLog, h.securityAuditCoordinator, h.contentModerationService, apiKey, subject, protocol, model, body, stage, h.securityPolicyService, h.userRequestTestForward)
}

func runSecurityAudit(c *gin.Context, reqLog *zap.Logger, coordinator *securityaudit.Coordinator, legacy *service.ContentModerationService, apiKey *service.APIKey, subject middleware2.AuthSubject, protocol, model string, body []byte, stage string, securityPolicy *service.SecurityPolicyService, forward *service.UserRequestTestForwardService) (result *securityaudit.Decision) {
	if c == nil || c.Request == nil {
		return nil
	}
	defer requesttiming.Observe(c.Request.Context(), "security_audit")()
	pipeline := forward.Pipeline()
	enabled := pipeline.AuditEnabled()
	ctx := c.Request.Context()
	// Preserve the source's group-policy precedence, including on cached HTTP requests.
	if enabled && (legacy == nil || !legacy.UsesConsecutiveEnforcement(ctx)) {
		result = checkGroupSecurityPolicy(c, securityPolicy, apiKey, protocol, model, body)
	}
	httpStage := cachesSecurityAuditCompletion(stage)
	const guardrailHTTPBlock = "sub2api.security_audit.guardrail_block"
	if httpStage {
		if c.GetBool(securityAuditCompletedContextKey) {
			return result
		}
		if v, ok := c.Get(guardrailHTTPBlock); ok && enabled && result == nil {
			d := v.(securityaudit.Decision)
			return &d
		}
	}
	request := buildSecurityAuditRequest(c, apiKey, subject, protocol, model, body, stage)
	turn, hasTurn := securityAuditWSTurn(c)
	ws := hasTurn && isSecurityAuditWebSocketStage(request.Stage)
	var hash [sha256.Size]byte
	if ws {
		hash = sha256.Sum256(body)
		v, _ := c.Get(securityAuditWSDedupeContextKey)
		if entry, ok := v.(securityAuditWSDedupeEntry); ok && result == nil && entry.stage == request.Stage && entry.turn == turn && entry.bodyHash == hash && entry.auditEnabled == enabled {
			if entry.decision == nil {
				return nil
			}
			d := *entry.decision
			logSecurityAuditDone(reqLog, request, d, true)
			return &d
		}
	}
	if enabled && result == nil {
		if coordinator != nil {
			logSecurityAuditStart(reqLog, request, len(body), false)
			d := coordinator.Check(ctx, request)
			result = &d
		} else {
			result = sourceLegacyAudit(c, reqLog, legacy, apiKey, subject, protocol, model, body)
		}
	}
	var guard *service.TestForwardGuardrail
	if enabled && (result == nil || result.AllowNextStage) {
		guard = pipeline.BlockingReview(ctx, protocol, body)
		if guard != nil && guard.Blocked {
			block := securityaudit.Decision{Kind: securityaudit.DecisionBlock, HTTPStatus: http.StatusForbidden, ErrorCode: "content_policy_violation", ClientMessage: "内容安全审查拦截了该请求，请调整输入后重试", AllowNextStage: false}
			if result != nil {
				block.Legacy, block.Prompt = result.Legacy, result.Prompt
			}
			result = &block
		}
	}
	blockedByModel := guard != nil && guard.Blocked
	if httpStage {
		if blockedByModel {
			c.Set(guardrailHTTPBlock, *result)
		} else if (result != nil && result.AllowNextStage) || (result == nil && (!enabled || legacy == nil || guard != nil)) {
			c.Set(securityAuditCompletedContextKey, true)
		}
	}
	if ws && (result == nil || result.Kind == securityaudit.DecisionAllow || blockedByModel) {
		var cached *securityaudit.Decision
		if result != nil {
			d := *result
			cached = &d
		}
		c.Set(securityAuditWSDedupeContextKey, securityAuditWSDedupeEntry{stage: request.Stage, turn: turn, bodyHash: hash, auditEnabled: enabled, decision: cached})
	}
	if result != nil {
		logSecurityAuditDone(reqLog, request, *result, false)
	}
	if forward != nil {
		if request.RequestID == "" {
			request.RequestID = c.Writer.Header().Get("X-Request-Id")
		}
		record := testForwardAuditRecord(request, result)
		if guard != nil {
			record.Guardrail = *guard
		}
		pipeline.Observe(record, body)
	}
	return result
}

func sourceLegacyAudit(c *gin.Context, reqLog *zap.Logger, legacy *service.ContentModerationService, apiKey *service.APIKey, subject middleware2.AuthSubject, protocol, model string, body []byte) *securityaudit.Decision {
	l := runContentModeration(c, reqLog, legacy, apiKey, subject, protocol, model, body)
	if l == nil {
		return nil
	}
	d := securityaudit.Decision{Kind: securityaudit.DecisionAllow, HTTPStatus: http.StatusOK, AllowNextStage: true,
		Legacy: &securityaudit.LegacyDecision{Allowed: l.Allowed, Blocked: l.Blocked, Flagged: l.Flagged, Message: l.Message, StatusCode: l.StatusCode, ErrorCode: "content_policy_violation", Action: l.Action}}
	if l.Blocked {
		d.Kind, d.HTTPStatus, d.ErrorCode, d.ClientMessage, d.AllowNextStage = securityaudit.DecisionBlock, contentModerationStatus(l), "content_policy_violation", l.Message, false
	}
	return &d
}

// Snapshot the completed production verdict; forwarding never participates in it.
func testForwardAuditRecord(req securityaudit.Request, d *securityaudit.Decision) service.TestForwardRecord {
	c := service.TestForwardCompliance{Compliant: true, DecisionKind: string(securityaudit.DecisionAllow), HTTPStatus: http.StatusOK}
	if d != nil {
		c.Compliant = d.Kind == securityaudit.DecisionAllow && d.AllowNextStage &&
			(d.Legacy == nil || (!d.Legacy.Blocked && !d.Legacy.Flagged)) &&
			(d.Prompt == nil || d.Prompt.Kind == securityaudit.DecisionAllow)
		c.DecisionKind, c.HTTPStatus, c.ErrorCode, c.Reason = string(d.Kind), d.HTTPStatus, d.ErrorCode, d.ClientMessage
		c.Blocked, c.Flagged = !d.AllowNextStage || d.Kind == securityaudit.DecisionBlock, d.Kind == securityaudit.DecisionFlag
		if l := d.Legacy; l != nil {
			c.Blocked, c.Flagged = c.Blocked || l.Blocked, c.Flagged || l.Flagged
			c.Action = l.Action
			if c.Reason == "" {
				c.Reason = l.Message
			}
			if !c.Compliant && c.ErrorCode == "" {
				c.ErrorCode = l.ErrorCode
			}
		}
		if p := d.Prompt; p != nil {
			c.Blocked, c.Flagged = c.Blocked || p.Kind == securityaudit.DecisionBlock, c.Flagged || p.Kind == securityaudit.DecisionFlag
			if c.ErrorCode == "" {
				c.ErrorCode = p.ErrorCode
			}
			if p.Result != nil && c.Action == "" {
				c.Action = string(p.Result.Action)
			}
		}
	}
	return service.TestForwardRecord{RequestID: req.RequestID, EnforcementID: req.EnforcementID, UserID: req.UserID,
		UserEmail: req.UserEmail, Username: req.Username, APIKeyID: req.APIKeyID, APIKeyName: req.APIKeyName, GroupID: req.GroupID,
		GroupName: req.GroupName, Provider: req.Provider, Protocol: req.Protocol, Endpoint: req.Endpoint, Model: req.Model, Stage: req.Stage, Compliance: c}
}

func logSecurityAuditStart(reqLog *zap.Logger, request securityaudit.Request, bodyBytes int, cached bool) {
	if reqLog == nil {
		return
	}
	reqLog.Info("security_audit.gateway_check_start",
		zap.String("request_id", request.RequestID), zap.Int64("user_id", request.UserID),
		zap.Int64("api_key_id", request.APIKeyID), zap.Int64p("group_id", request.GroupID),
		zap.String("endpoint", request.Endpoint), zap.String("provider", request.Provider),
		zap.String("protocol", request.Protocol), zap.String("model", request.Model), zap.String("stage", request.Stage),
		zap.Int("body_bytes", bodyBytes), zap.Bool("cached", cached))
}

func logSecurityAuditDone(reqLog *zap.Logger, request securityaudit.Request, decision securityaudit.Decision, cached bool) {
	if reqLog == nil {
		return
	}
	reqLog.Info("security_audit.gateway_check_done",
		zap.String("request_id", request.RequestID), zap.String("decision", string(decision.Kind)),
		zap.String("error_code", decision.ErrorCode), zap.Bool("allow_next_stage", decision.AllowNextStage),
		zap.String("stage", request.Stage), zap.Bool("cached", cached))
}

func securityAuditWSTurn(c *gin.Context) (int, bool) {
	turn, exists := c.Get(securityAuditWSTurnContextKey)
	if !exists {
		return 0, false
	}
	turnNo, ok := turn.(int)
	return turnNo, ok
}

func buildSecurityAuditRequest(c *gin.Context, apiKey *service.APIKey, subject middleware2.AuthSubject, protocol, model string, body []byte, stage string) securityaudit.Request {
	legacy := buildContentModerationInput(c, apiKey, subject, protocol, model, body)
	request := securityaudit.Request{
		EnforcementID: legacy.EnforcementID, RequestID: legacy.RequestID, UserID: legacy.UserID, UserEmail: legacy.UserEmail,
		APIKeyID: legacy.APIKeyID, APIKeyName: legacy.APIKeyName, GroupID: cloneSecurityAuditGroupID(legacy.GroupID),
		GroupName: legacy.GroupName, Provider: legacy.Provider, Endpoint: legacy.Endpoint,
		Protocol: legacy.Protocol, Model: legacy.Model, Body: body, Stage: strings.TrimSpace(stage),
	}
	if apiKey != nil && apiKey.User != nil {
		request.Username = apiKey.User.Username
		if request.UserEmail == "" {
			request.UserEmail = apiKey.User.Email
		}
	}
	if request.Stage == "" {
		request.Stage = "http"
	}
	return request
}

func securityAuditStatus(decision *securityaudit.Decision) int {
	if decision == nil || decision.HTTPStatus < 400 || decision.HTTPStatus > 599 {
		return http.StatusForbidden
	}
	return decision.HTTPStatus
}

func securityAuditErrorCode(decision *securityaudit.Decision) string {
	if decision == nil || strings.TrimSpace(decision.ErrorCode) == "" {
		return "content_policy_violation"
	}
	return decision.ErrorCode
}

func securityAuditMessage(decision *securityaudit.Decision) string {
	if decision == nil {
		return "Request blocked by content policy"
	}
	if decision.Legacy != nil && decision.Legacy.Blocked && strings.TrimSpace(decision.Legacy.Message) != "" {
		return decision.Legacy.Message
	}
	if strings.TrimSpace(decision.ClientMessage) != "" {
		return decision.ClientMessage
	}
	return "Request blocked by content policy"
}

func cloneSecurityAuditGroupID(value *int64) *int64 {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}
