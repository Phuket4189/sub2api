package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// GroupFallbackRoutingKey is internal JSON metadata, never a model pattern.
// Keeping it in model_routing preserves existing ent, auth-cache and scheduler projections.
const GroupFallbackRoutingKey = "__group_fallback_v1__"

type GroupFallbackConfig struct {
	Enabled        bool  `json:"enabled"`
	AccountID      int64 `json:"account_id"`
	TimeoutSeconds int64 `json:"timeout_seconds"`
}

func (g *Group) FallbackConfig() GroupFallbackConfig {
	if g == nil {
		return GroupFallbackConfig{}
	}
	raw := g.ModelRouting[GroupFallbackRoutingKey]
	if len(raw) != 2 || raw[0] <= 0 || raw[1] < 0 || raw[1] > 600 {
		return GroupFallbackConfig{}
	}
	return GroupFallbackConfig{Enabled: true, AccountID: raw[0], TimeoutSeconds: raw[1]}
}

// PublicModelRouting omits internal metadata from model editors and API payloads.
func PublicModelRouting(routing map[string][]int64) map[string][]int64 {
	if routing == nil {
		return nil
	}
	out := make(map[string][]int64, len(routing))
	for k, v := range routing {
		if k != GroupFallbackRoutingKey {
			out[k] = append([]int64(nil), v...)
		}
	}
	return out
}

func MergeGroupFallback(routing map[string][]int64, previous map[string][]int64, cfg *GroupFallbackConfig) (map[string][]int64, error) {
	if _, collision := routing[GroupFallbackRoutingKey]; collision {
		return nil, infraerrors.BadRequest("INVALID_GROUP_FALLBACK", "reserved model routing key")
	}
	if routing == nil {
		routing = PublicModelRouting(previous)
	} else {
		routing = PublicModelRouting(routing)
	}
	if routing == nil {
		routing = make(map[string][]int64)
	}
	if cfg == nil {
		if raw, ok := previous[GroupFallbackRoutingKey]; ok {
			routing[GroupFallbackRoutingKey] = append([]int64(nil), raw...)
		}
	} else if cfg.Enabled {
		if cfg.AccountID <= 0 || cfg.TimeoutSeconds < 0 || cfg.TimeoutSeconds > 600 {
			return nil, infraerrors.BadRequest("INVALID_GROUP_FALLBACK", "fallback requires an account and a timeout between 0 and 600 seconds")
		}
		routing[GroupFallbackRoutingKey] = []int64{cfg.AccountID, cfg.TimeoutSeconds}
	}
	return routing, nil
}

func (s *adminServiceImpl) validateGroupFallback(ctx context.Context, group *Group) error {
	raw, exists := group.ModelRouting[GroupFallbackRoutingKey]
	if !exists {
		return nil
	}
	cfg := group.FallbackConfig()
	bad := func(message string) error {
		return infraerrors.New(http.StatusBadRequest, "INVALID_GROUP_FALLBACK", message)
	}
	if len(raw) != 2 || !cfg.Enabled {
		return bad("invalid group fallback configuration")
	}
	if group.ID <= 0 {
		return bad("create the group and bind accounts before enabling fallback")
	}
	if group.Platform == PlatformComposite {
		return bad("fallback currently requires a single-platform group")
	}
	accounts, err := s.accountRepo.ListByGroup(ctx, group.ID)
	if err != nil {
		return fmt.Errorf("validate group fallback membership: %w", err)
	}
	for i := range accounts {
		account := &accounts[i]
		if account.ID != cfg.AccountID {
			continue
		}
		if account.Platform != group.Platform || !account.IsSchedulable() {
			return bad("fallback account must be schedulable and use the group platform")
		}
		if group.RequireOAuthOnly && account.Type == AccountTypeAPIKey {
			return bad("fallback account does not satisfy OAuth-only policy")
		}
		if group.RequirePrivacySet && !account.IsPrivacySet() {
			return bad("fallback account does not satisfy privacy policy")
		}
		return nil
	}
	return bad("fallback account must belong to this group")
}

type groupFallbackContextKey struct{}
type groupFallbackState struct {
	groupID   int64
	config    GroupFallbackConfig
	active    bool
	exhausted bool
}

// WithGroupFallback starts one request-scoped failover budget. Never put this state in cached Group.
func WithGroupFallback(ctx context.Context, group *Group) context.Context {
	if group == nil {
		return context.WithValue(ctx, groupFallbackContextKey{}, (*groupFallbackState)(nil))
	}
	if state, _ := ctx.Value(groupFallbackContextKey{}).(*groupFallbackState); state != nil && state.groupID == group.ID {
		return ctx
	}
	return context.WithValue(ctx, groupFallbackContextKey{}, &groupFallbackState{groupID: group.ID, config: group.FallbackConfig()})
}

// The container is owned by this request. A gateway may resolve an effective
// group after auth (Claude Code restriction); update the container shared by the
// selector and Forward, without mutating cached group/auth objects.
func syncGroupFallbackGroup(ctx context.Context, group *Group) {
	state := groupFallbackStateFromContext(ctx)
	if state == nil {
		return
	}
	if group == nil {
		return
	}
	if state.groupID != group.ID {
		*state = groupFallbackState{groupID: group.ID, config: group.FallbackConfig()}
	}
}

func (s *OpenAIGatewayService) openAIGroupFallbackExclusions(ctx context.Context, groupID *int64, excluded map[int64]struct{}) (map[int64]struct{}, error) {
	if groupID == nil {
		return excluded, nil
	}
	group, _ := ctx.Value(ctxkey.Group).(*Group)
	if (group == nil || group.ID != *groupID) && s.schedulerSnapshot != nil {
		var err error
		group, err = s.schedulerSnapshot.GetGroupByIDLite(ctx, *groupID)
		if err != nil {
			return nil, err
		}
	}
	return groupFallbackExclusions(ctx, groupID, group, s.accountRepo, excluded)
}

// ActivateGroupFallbackOnSelectionError covers a primary pool with no eligible
// accounts, including a group whose only available account is its fallback.
func ActivateGroupFallbackOnSelectionError(ctx context.Context, err error) bool {
	if ctx.Err() != nil || (!errors.Is(err, ErrNoAvailableAccounts) && !errors.Is(err, ErrNoAvailableCompactAccounts)) {
		return false
	}
	state := groupFallbackStateFromContext(ctx)
	if state == nil || !state.config.Enabled || state.active || state.exhausted {
		return false
	}
	state.active = true
	slog.WarnContext(ctx, "group_fallback_activated", "group_id", state.groupID, "fallback_account_id", state.config.AccountID, "reason", "primary_pool_unavailable")
	return true
}

func GroupFallbackActive(ctx context.Context) bool {
	state := groupFallbackStateFromContext(ctx)
	return state != nil && state.active
}

// A reserved fallback is not a failed attempt. Preserve native priority recovery
// for ordinary accounts while preventing it from selecting the reserved account
// or escaping the terminal fallback phase.
func groupFallbackHasFailedAccountExclusions(ctx context.Context, excluded map[int64]struct{}) bool {
	state := groupFallbackStateFromContext(ctx)
	if state != nil && state.active {
		return true
	}
	for id := range excluded {
		if state == nil || !state.config.Enabled || id != state.config.AccountID {
			return true
		}
	}
	return false
}

func groupFallbackAccountAllowed(ctx context.Context, accountID int64) bool {
	group, _ := ctx.Value(ctxkey.Group).(*Group)
	state := groupFallbackStateFromContext(ctx)
	if state != nil && (group == nil || group.ID == state.groupID) {
		if state.active {
			return !state.exhausted && accountID == state.config.AccountID
		}
		return accountID != state.config.AccountID
	}
	cfg := group.FallbackConfig()
	return !cfg.Enabled || accountID != cfg.AccountID
}

func groupFallbackError(ctx context.Context, err error) *UpstreamFailoverError {
	state := groupFallbackStateFromContext(ctx)
	if state == nil || !state.config.Enabled {
		return nil
	}
	var failover *UpstreamFailoverError
	if errors.As(err, &failover) {
		return failover
	}
	return nil
}

func groupFallbackStateFromContext(ctx context.Context) *groupFallbackState {
	state, _ := ctx.Value(groupFallbackContextKey{}).(*groupFallbackState)
	return state
}

// groupFallbackExclusions only narrows the existing scheduler; it never bypasses
// platform, model, endpoint capability, privacy, profit, quota or concurrency checks.
func groupFallbackExclusions(ctx context.Context, groupID *int64, group *Group, repo AccountRepository, excluded map[int64]struct{}) (map[int64]struct{}, error) {
	if groupID == nil {
		return excluded, nil
	}
	if group == nil {
		group, _ = ctx.Value(ctxkey.Group).(*Group)
	}
	if group == nil || group.ID != *groupID {
		return excluded, nil
	}
	cfg := group.FallbackConfig()
	if !cfg.Enabled {
		return excluded, nil
	}
	out := make(map[int64]struct{}, len(excluded)+1)
	for id := range excluded {
		out[id] = struct{}{}
	}
	state := groupFallbackStateFromContext(ctx)
	if state == nil || state.groupID != *groupID || !state.active {
		out[cfg.AccountID] = struct{}{}
		return out, nil
	}
	if state.exhausted {
		return nil, fmt.Errorf("%w: group fallback attempt exhausted", ErrNoAvailableAccounts)
	}
	// Fresh membership/state check: stale auth and scheduler snapshots cannot resurrect
	// an account that has been deleted, disabled, or moved out of this group.
	members, err := repo.ListByGroup(ctx, *groupID)
	if err != nil {
		return nil, err
	}
	valid := false
	for i := range members {
		account := &members[i]
		if account.ID == cfg.AccountID {
			valid = account.Platform == group.Platform && account.IsSchedulable()
		} else {
			out[account.ID] = struct{}{}
		}
	}
	if !valid {
		return nil, fmt.Errorf("%w: group fallback is no longer an available member", ErrNoAvailableAccounts)
	}
	return out, nil
}
