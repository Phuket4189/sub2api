package service

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// This opt-in setting applies only to safely replayable HTTP Responses in the
// legacy scheduler. It does not change response, task or WebSocket ownership.
const SettingKeyOpenAIPriorityFailbackSettings = "openai_priority_failback_settings"

const (
	openAIPriorityFailbackConfigTTL = 30 * time.Second
	openAIPriorityFailbackMaxKeys   = 1024
)

type openAIPriorityFailbackSettings struct {
	EnabledGroupIDs []int64 `json:"enabled_group_ids"`
	RecheckSeconds  int     `json:"recheck_seconds"`
}

type openAIPriorityFailbackProbeKey struct {
	groupID int64
	model   string
}

type openAIPriorityFailbackProbe struct {
	nextAt   time.Time
	inFlight bool
}

type openAIPriorityFailbackState struct {
	mu            sync.Mutex
	settings      openAIPriorityFailbackSettings
	settingsUntil time.Time
	probes        map[openAIPriorityFailbackProbeKey]*openAIPriorityFailbackProbe
}

func parseOpenAIPriorityFailbackSettings(raw string) openAIPriorityFailbackSettings {
	var settings openAIPriorityFailbackSettings
	if len(raw) > 8192 || json.Unmarshal([]byte(raw), &settings) != nil || len(settings.EnabledGroupIDs) > 128 {
		return openAIPriorityFailbackSettings{}
	}
	if settings.RecheckSeconds == 0 {
		settings.RecheckSeconds = 60
	}
	if settings.RecheckSeconds < 60 || settings.RecheckSeconds > 3600 {
		return openAIPriorityFailbackSettings{}
	}
	for _, id := range settings.EnabledGroupIDs {
		if id <= 0 {
			return openAIPriorityFailbackSettings{}
		}
	}
	return settings
}

func (s *OpenAIGatewayService) openAIPriorityFailbackInterval(ctx context.Context, groupID *int64) time.Duration {
	if s == nil || groupID == nil || *groupID <= 0 {
		return 0
	}
	state := &s.openaiPriorityFailback
	state.mu.Lock()
	defer state.mu.Unlock()
	now := time.Now()
	if !now.Before(state.settingsUntil) {
		// A failed settings read disables probing; it never impairs the ordinary
		// sticky route. Cache failures too, avoiding a database query per request.
		state.settings = openAIPriorityFailbackSettings{}
		state.settingsUntil = now.Add(openAIPriorityFailbackConfigTTL)
		var repo SettingRepository
		if s.settingService != nil {
			repo = s.settingService.settingRepo
		} else if s.rateLimitService != nil && s.rateLimitService.settingService != nil {
			repo = s.rateLimitService.settingService.settingRepo
		}
		if repo != nil {
			readCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
			raw, err := repo.GetValue(readCtx, SettingKeyOpenAIPriorityFailbackSettings)
			cancel()
			if err == nil {
				state.settings = parseOpenAIPriorityFailbackSettings(raw)
			}
		}
	}
	for _, enabled := range state.settings.EnabledGroupIDs {
		if enabled == *groupID {
			return time.Duration(state.settings.RecheckSeconds) * time.Second
		}
	}
	return 0
}

// OpenAIPriorityFailbackEnabled lets the HTTP handler avoid inspecting large
// request bodies in groups that have not explicitly enabled safe failback.
func (s *OpenAIGatewayService) OpenAIPriorityFailbackEnabled(ctx context.Context, groupID *int64) bool {
	return s.openAIPriorityFailbackInterval(ctx, groupID) > 0
}

// begin is atomic across sessions: one scheduling probe per group/model/window,
// with no overlapping probe even if an unusually slow read exceeds the window.
// The limiter is process-local and bounded; full tables fail closed.
func (state *openAIPriorityFailbackState) begin(key openAIPriorityFailbackProbeKey, now time.Time, interval time.Duration) (func(), bool) {
	state.mu.Lock()
	defer state.mu.Unlock()
	if current := state.probes[key]; current != nil && (current.inFlight || now.Before(current.nextAt)) {
		return nil, false
	}
	for oldKey, old := range state.probes {
		if !old.inFlight && !now.Before(old.nextAt) {
			delete(state.probes, oldKey)
		}
	}
	if len(state.probes) >= openAIPriorityFailbackMaxKeys {
		return nil, false
	}
	if state.probes == nil {
		state.probes = make(map[openAIPriorityFailbackProbeKey]*openAIPriorityFailbackProbe)
	}
	probe := &openAIPriorityFailbackProbe{nextAt: now.Add(interval), inFlight: true}
	state.probes[key] = probe
	return func() {
		state.mu.Lock()
		defer state.mu.Unlock()
		probe.inFlight = false
	}, true
}

// tryOpenAIPriorityFailback never waits for primary capacity or removes the
// original sticky binding. A primary must pass the normal admission checks and
// acquire its slot before the binding can change. A subsequent upstream failure
// follows ordinary failover, with this probe suppressed until the next window.
func (s *OpenAIGatewayService) tryOpenAIPriorityFailback(ctx context.Context, groupID *int64, platform, sessionHash, requestedModel string, stickyID int64, excludedIDs map[int64]struct{}, requireCompact bool, requiredCapability OpenAIEndpointCapability) *AccountSelectionResult {
	if s == nil || s.cache == nil || s.concurrencyService == nil ||
		platform != PlatformOpenAI || sessionHash == "" || stickyID <= 0 ||
		requireCompact || (requiredCapability != "" && requiredCapability != OpenAIEndpointCapabilityResponses && requiredCapability != OpenAIEndpointCapabilityChatCompletions) ||
		!openAIPriorityFailbackRequestSafe(ctx) || gatewayProfitControlGateActive(ctx) ||
		preserveOpenAIGuardianParentBinding(ctx, sessionHash) || groupFallbackHasFailedAccountExclusions(ctx, excludedIDs) {
		return nil
	}
	model := strings.TrimSpace(requestedModel)
	if model == "" || len(model) > 256 {
		return nil
	}
	interval := s.openAIPriorityFailbackInterval(ctx, groupID)
	if interval <= 0 {
		return nil
	}
	sticky, err := s.getSchedulableAccount(ctx, stickyID)
	if err != nil || sticky == nil || sticky.Type != AccountTypeAPIKey || sticky.Platform != PlatformOpenAI ||
		!s.openAIAccountMatchesSchedulingGroup(sticky, groupID) {
		return nil
	}
	finish, ok := s.openaiPriorityFailback.begin(openAIPriorityFailbackProbeKey{groupID: *groupID, model: model}, time.Now(), interval)
	if !ok {
		return nil
	}
	defer finish()

	accounts, err := s.listSchedulableAccounts(ctx, groupID, platform)
	if err != nil {
		return nil
	}
	candidates := make([]*Account, 0, len(accounts))
	for i := range accounts {
		account := &accounts[i]
		if _, excluded := excludedIDs[account.ID]; excluded || !groupFallbackAccountAllowed(ctx, account.ID) {
			continue
		}
		if account.Type == AccountTypeOAuth && account.Priority < sticky.Priority &&
			s.openAIAccountMatchesSchedulingGroup(account, groupID) {
			candidates = append(candidates, account)
		}
	}
	sortAccountsByPriorityAndLastUsed(candidates, false)
	needsUpstreamCheck := s.needsUpstreamChannelRestrictionCheck(ctx, groupID)
	for _, account := range candidates {
		fresh := s.resolveFreshSchedulableOpenAIAccount(ctx, account, groupID, platform, requestedModel, false, requiredCapability)
		fresh = s.recheckSelectedOpenAIAccountFromDB(ctx, fresh, groupID, platform, requestedModel, false, requiredCapability)
		if fresh == nil || fresh.Type != AccountTypeOAuth || fresh.Priority >= sticky.Priority ||
			!s.openAIAccountMatchesSchedulingGroup(fresh, groupID) ||
			(needsUpstreamCheck && s.isUpstreamModelRestrictedByChannel(ctx, *groupID, fresh, requestedModel, false)) {
			continue
		}
		slot, err := s.tryAcquireAccountSlot(ctx, fresh.ID, fresh.Mode1EffectiveConcurrency())
		if err != nil || slot == nil || !slot.Acquired {
			continue
		}
		selection, err := s.newAcquiredSelectionResult(ctx, fresh, slot.ReleaseFunc)
		if err != nil {
			continue // newAcquiredSelectionResult releases on hydration failure.
		}
		// A concurrent request may have changed this session while we inspected
		// candidates. Do not overwrite a different, newly established binding.
		currentID, err := s.getStickySessionAccountID(ctx, groupID, sessionHash)
		if err != nil || currentID != stickyID {
			if selection.ReleaseFunc != nil {
				selection.ReleaseFunc()
			}
			return nil
		}
		if err := s.bindOpenAIStickySessionDuringSelection(ctx, groupID, sessionHash, fresh.ID); err != nil {
			if selection.ReleaseFunc != nil {
				selection.ReleaseFunc()
			}
			return nil
		}
		slog.Info("openai_priority_failback", "group_id", *groupID, "model", requestedModel,
			"from_account_id", stickyID, "to_account_id", fresh.ID)
		return selection
	}
	return nil
}
