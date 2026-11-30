package service

import (
	"context"
	"errors"
	"fmt"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"strings"
	"sync"
	"time"
)

const PelicanGroupTestMaxAttempts = 3
const pelicanGroupTestSlotWait = time.Minute

var errPelicanGroupAccountBusy = errors.New("every routed account stayed at its concurrency limit")

type PelicanGroupTestPlan struct {
	ID                  int64              `json:"id"`
	GroupID             int64              `json:"group_id"`
	GroupName           string             `json:"group_name"`
	TodayCostUSD        float64            `json:"today_cost_usd"`
	TotalCostUSD        float64            `json:"total_cost_usd"`
	TodayCostIncomplete bool               `json:"today_cost_incomplete"`
	TotalCostIncomplete bool               `json:"total_cost_incomplete"`
	GroupPlatform       string             `json:"group_platform"`
	GroupStatus         string             `json:"group_status"`
	ModelID             string             `json:"model_id"`
	CronExpression      string             `json:"cron_expression"`
	Enabled             bool               `json:"enabled"`
	PelicanConfig       *PelicanTestConfig `json:"pelican_config"`
	LastRunAt           *time.Time         `json:"last_run_at"`
	NextRunAt           *time.Time         `json:"next_run_at"`
	RunningUntil        *time.Time         `json:"running_until,omitempty"`
	// LastResult is the newest result without its HTML, for the admin overview.
	LastResult *PelicanGroupTestResult `json:"last_result,omitempty"`
	CreatedAt  time.Time               `json:"created_at"`
	UpdatedAt  time.Time               `json:"updated_at"`
}

// PelicanGroupTestAttempt is an account a sample left after a retryable failure.
type PelicanGroupTestAttempt struct {
	AccountID   int64  `json:"account_id"`
	AccountName string `json:"account_name"`
	Error       string `json:"error"`
}

// PelicanGroupTestResult is one sample. AccountID is the account that gave the final
// answer (0 when the scheduler found none); only admins see it.
type PelicanGroupTestResult struct {
	ID             int64                     `json:"id"`
	PlanID         int64                     `json:"plan_id"`
	GroupID        int64                     `json:"group_id"`
	GroupName      string                    `json:"group_name,omitempty"`
	AccountID      int64                     `json:"account_id"`
	AccountName    string                    `json:"account_name"`
	Attempts       []PelicanGroupTestAttempt `json:"attempts"`
	Status         string                    `json:"status"`
	ResponseText   string                    `json:"response_text,omitempty"`
	ErrorMessage   string                    `json:"error_message"`
	LatencyMs      int64                     `json:"latency_ms"`
	CostUSD        *float64                  `json:"cost_usd"`
	CostIncomplete bool                      `json:"cost_incomplete"`
	PelicanConfig  *PelicanTestConfig        `json:"pelican_config,omitempty"`
	StartedAt      time.Time                 `json:"started_at"`
	FinishedAt     time.Time                 `json:"finished_at"`
	CreatedAt      time.Time                 `json:"created_at"`
}

// pelicanGroupRoute is the scheduler's pick for one sample. release frees the
// concurrency slot held while the sample runs.
type pelicanGroupRoute struct {
	account *Account
	model   string
	release func()
}

// pelicanGroupRouter picks the account a user request to the group would reach right now.
type pelicanGroupRouter interface {
	route(ctx context.Context, group *Group, model string, excluded map[int64]struct{}) (*pelicanGroupRoute, error)
}

type pelicanGroupTestGroups interface {
	GetByID(ctx context.Context, id int64) (*Group, error)
}
type PelicanGroupTestService struct {
	groups     pelicanGroupTestGroups
	router     pelicanGroupRouter
	runAccount func(context.Context, int64, string, *PelicanTestConfig) (*ScheduledTestResult, error)
	billing    *BillingService
	now        func() time.Time
}

func (s *PelicanGroupTestService) runSamples(ctx context.Context, plan *PelicanGroupTestPlan) []*PelicanGroupTestResult {
	group, err := s.groups.GetByID(ctx, plan.GroupID)
	if err == nil && group != nil && group.Status != StatusActive {
		err = fmt.Errorf("group is %s", group.Status)
	}
	if err != nil || group == nil {
		if err == nil {
			err = ErrGroupNotFound
		}
		now := s.now()
		return []*PelicanGroupTestResult{s.newResult(plan, now, now, fmt.Sprintf("group_unavailable: %v", err))}
	}
	count := 1
	if plan.PelicanConfig != nil && plan.PelicanConfig.ParallelCount > 1 {
		count = plan.PelicanConfig.ParallelCount
	}
	results := make([]*PelicanGroupTestResult, count)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			results[index] = s.runSample(ctx, plan, group)
		}(i)
	}
	wg.Wait()
	return results
}

// runSample uses the user-request scheduler, but buffers each answer before publishing.
// A transient stream failure can therefore restart on another account even after partial
// output; an answer that is not HTML is the group's real answer and is kept. Each sample runs
// in its own goroutine outside Gin's recovery, so a panic becomes a failed result.
func (s *PelicanGroupTestService) runSample(ctx context.Context, plan *PelicanGroupTestPlan, group *Group) (result *PelicanGroupTestResult) {
	started := s.now()
	var costUSD float64
	priced, attempted, incomplete := false, false, false
	defer func() {
		if result != nil {
			if priced || !attempted {
				result.CostUSD = &costUSD
			} else {
				result.CostUSD = nil
			}
			result.CostIncomplete = incomplete || (attempted && !priced)
		}
	}()
	defer func() {
		if recover() != nil {
			result = s.newResult(plan, started, s.now(), "pelican_group_test_panic: sample failed")
			logger.LegacyPrintf("service.pelican_group_test", "plan=%d group=%d sample panicked", plan.ID, plan.GroupID)
		}
	}()
	excluded := make(map[int64]struct{})
	attempts := []PelicanGroupTestAttempt{}
	var lastSample *ScheduledTestResult
	for {
		route, err := s.router.route(ctx, group, plan.ModelID, excluded)
		if err != nil {
			if len(attempts) == 0 {
				return s.newResult(plan, started, s.now(), fmt.Sprintf("no_available_account: %v", err))
			}
			// Keep the final failed answer, including its partial output, if routing is exhausted.
			last := attempts[len(attempts)-1]
			result = s.newResult(plan, started, s.now(), last.Error)
			result.AccountID, result.AccountName, result.Attempts = last.AccountID, last.AccountName, attempts[:len(attempts)-1]
			result.ResponseText = lastSample.ResponseText
			return result
		}
		var sample *ScheduledTestResult
		attempted = true
		usage := &pelicanTestUsageCollector{model: route.account.GetMappedModel(route.model)}
		func() {
			defer route.release()
			defer func() {
				cost, partial := usage.cost(s.billing, route.account)
				incomplete = incomplete || partial
				if cost != nil {
					costUSD += *cost
					priced = true
				}
			}()
			sample, err = s.runAccount(context.WithValue(ctx, pelicanTestUsageKey{}, usage), route.account.ID, route.model, plan.PelicanConfig)
		}()
		if err != nil || sample == nil {
			sample = &ScheduledTestResult{Status: "failed", ErrorMessage: fmt.Sprint(err)}
			if err == nil {
				sample.ErrorMessage = "pelican_group_test_empty_result: account test returned no result"
			}
		}
		if ctx.Err() != nil || !pelicanGroupTestRetryable(sample) || len(attempts)+1 >= PelicanGroupTestMaxAttempts {
			result = s.newResult(plan, started, s.now(), sample.ErrorMessage)
			result.Status = sample.Status
			result.ResponseText = sample.ResponseText
			if len(attempts) == 0 {
				result.LatencyMs = sample.LatencyMs
			}
			result.AccountID, result.AccountName, result.Attempts = route.account.ID, route.account.Name, attempts
			return result
		}
		attempts = append(attempts, PelicanGroupTestAttempt{AccountID: route.account.ID, AccountName: route.account.Name, Error: sample.ErrorMessage})
		lastSample = sample
		excluded[route.account.ID] = struct{}{}
	}
}

// newResult is a failed result carrying the plan's config snapshot, labelled with the
// public model the plan asks for (composite groups may send an upstream model instead).
func (s *PelicanGroupTestService) newResult(plan *PelicanGroupTestPlan, started, finished time.Time, message string) *PelicanGroupTestResult {
	zero := 0.0
	result := &PelicanGroupTestResult{
		PlanID:       plan.ID,
		GroupID:      plan.GroupID,
		Attempts:     []PelicanGroupTestAttempt{},
		Status:       "failed",
		CostUSD:      &zero,
		ErrorMessage: message,
		LatencyMs:    finished.Sub(started).Milliseconds(),
		StartedAt:    started,
		FinishedAt:   finished,
	}
	if plan.PelicanConfig != nil {
		snapshot := *plan.PelicanConfig
		snapshot.ModelID = plan.ModelID
		result.PelicanConfig = &snapshot
	}
	return result
}

// pelicanGroupTestRetryable preserves model-answer failures while allowing explicitly
// transient upstream/stream failures to discard partial output and start a fresh answer.
// This applies only to buffered group tests, not streams already sent to API clients.
func pelicanGroupTestRetryable(result *ScheduledTestResult) bool {
	if result.Status != "failed" {
		return false
	}
	switch result.ErrorMessage {
	case pelicanErrEmptyOutput, pelicanErrCaptureLimit, pelicanErrHistoryLimit, pelicanErrMaxTokens:
		return false
	}
	if strings.HasPrefix(result.ErrorMessage, pelicanErrRefused) {
		return false
	}
	if result.ResponseText == "" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(result.ErrorMessage)) {
	case "the service is temporarily unavailable. please retry later.",
		"service temporarily unavailable", "service unavailable",
		"stream ended before response.completed",
		"generation stream ended before completion",
		"chat completions stream from /v1/chat/completions ended before [done]",
		"excel bps test response was interrupted",
		"excel bps test response ended before completion":
		return true
	}
	return strings.HasPrefix(result.ErrorMessage, "Stream read error: ") ||
		strings.HasPrefix(result.ErrorMessage, "Chat Completions stream read error from /v1/chat/completions: ")
}

// gatewayPelicanGroupRouter selects through the same scheduler entry points as the
// /v1/responses and /v1/messages handlers, holding the account's concurrency slot while
// the sample runs.
type gatewayPelicanGroupRouter struct {
	gateway     *GatewayService
	openai      *OpenAIGatewayService
	concurrency *ConcurrencyService
	slotWait    time.Duration
}

type pelicanGroupTestRoutingKey struct{}

// pelicanGroupTestModelAllowed keeps a non-empty account mapping authoritative for
// group tests, even when alias mode or passthrough permits other models in user traffic.
// An empty mapping retains the existing unrestricted behavior. Check this before
// ranking/acquiring slots so ineligible accounts cannot crowd out eligible candidates.
func pelicanGroupTestModelAllowed(ctx context.Context, account *Account, model string) bool {
	if enabled, _ := ctx.Value(pelicanGroupTestRoutingKey{}).(bool); !enabled {
		return true
	}
	if len(account.GetModelMapping()) == 0 {
		return true
	}
	_, matched := account.ResolveMappedModel(model)
	return matched
}

func (r *gatewayPelicanGroupRouter) route(ctx context.Context, group *Group, model string, excluded map[int64]struct{}) (*pelicanGroupRoute, error) {
	ctx = context.WithValue(ctx, pelicanGroupTestRoutingKey{}, true)
	platform, upstreamModel := group.Platform, model
	if platform == PlatformComposite {
		decision, matched, err := r.gateway.resolveCompositeRouteDecision(ctx, group, model, CompositeRouteEndpointAny)
		if err != nil {
			return nil, err
		}
		if !matched {
			return nil, fmt.Errorf("%w supporting model: %s (composite target platform unknown)", ErrNoAvailableAccounts, model)
		}
		ctx = WithCompositeRouteDecision(ctx, decision)
		platform = decision.TargetPlatform
		if rewritten := strings.TrimSpace(decision.UpstreamModel); rewritten != "" {
			upstreamModel = rewritten
		}
	}
	var selection *AccountSelectionResult
	var err error
	if isOpenAIResponsesGatewayPlatform(platform) {
		selection, _, err = r.openai.SelectAccountWithSchedulerForCapability(ctx, &group.ID, "", "", upstreamModel, excluded,
			OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityChatCompletions, false, false, true, NormalizeOpenAICompatiblePlatform(platform))
	} else {
		selection, err = r.gateway.SelectAccountWithLoadAwareness(ctx, &group.ID, "", upstreamModel, excluded, "", 0)
	}
	if err != nil {
		return nil, err
	}
	if selection == nil || selection.Account == nil {
		return nil, ErrNoAvailableAccounts
	}
	release, err := r.holdSlot(ctx, selection)
	if err != nil {
		return nil, err
	}
	return &pelicanGroupRoute{account: selection.Account, model: upstreamModel, release: release}, nil
}

// holdSlot returns the slot the scheduler acquired, or waits for one like a queued user
// request would, up to slotWait.
func (r *gatewayPelicanGroupRouter) holdSlot(ctx context.Context, selection *AccountSelectionResult) (func(), error) {
	if selection.Acquired || selection.WaitPlan == nil || r.concurrency == nil {
		return releaseOnce(selection.ReleaseFunc), nil
	}
	plan := selection.WaitPlan
	wait := r.slotWait
	if plan.Timeout > 0 && plan.Timeout < wait {
		wait = plan.Timeout
	}
	deadline := time.Now().Add(wait)
	for {
		acquired, err := r.concurrency.AcquireAccountSlot(ctx, plan.AccountID, plan.MaxConcurrency)
		if err == nil && acquired != nil && acquired.Acquired {
			return releaseOnce(acquired.ReleaseFunc), nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, errPelicanGroupAccountBusy
		}
		if remaining > 500*time.Millisecond {
			remaining = 500 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(remaining):
		}
	}
}

func releaseOnce(release func()) func() {
	if release == nil {
		return func() {}
	}
	var once sync.Once
	return func() { once.Do(release) }
}

// isOpenAIResponsesGatewayPlatform mirrors the /v1/responses routing in server/routes/gateway.go:
// these platforms are served by the OpenAI-compatible handlers and scheduler.
func isOpenAIResponsesGatewayPlatform(platform string) bool {
	switch platform {
	case PlatformOpenAI, PlatformGrok, PlatformKimi, PlatformZhipu, PlatformDeepseek, PlatformMiniMax, PlatformOpenCodeGo:
		return true
	default:
		return false
	}
}
