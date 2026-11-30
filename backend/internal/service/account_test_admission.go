package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

var ErrIntelligentAccountBusy = errors.New("该账号已有检测进行中，等待独立测试名额")

type TestAdmissionWaitError struct {
	Until  time.Time
	Reason string
}

func (e *TestAdmissionWaitError) Error() string { return e.Reason }
func (e *TestAdmissionWaitError) Unwrap() error { return ErrIntelligentAccountBusy }

// Account/model cooldowns apply to probes too. This never changes policy or
// clears limits; it merely delays an attempt until the latest known boundary.
func accountTestCooldown(ctx context.Context, a *Account, model string, now time.Time) error {
	if a == nil {
		return errors.New("账号不存在")
	}
	until, reason := now, ""
	for _, item := range []struct {
		deadline *time.Time
		reason   string
	}{
		{a.RateLimitResetAt, "账号限流冷却尚未结束"}, {a.OverloadUntil, "账号过载冷却尚未结束"}, {a.TempUnschedulableUntil, "账号临时暂停尚未结束"},
	} {
		if item.deadline != nil && item.deadline.After(until) {
			until, reason = *item.deadline, item.reason
		}
	}
	if wait := a.GetModelRateLimitRemainingTimeWithContext(ctx, model); wait > 0 && now.Add(wait).After(until) {
		until, reason = now.Add(wait), "所选模型限流冷却尚未结束"
	}
	if reason != "" {
		return &TestAdmissionWaitError{Until: until, Reason: reason}
	}
	return nil
}

func (s *AccountTestService) acquireTestAccountSlot(ctx context.Context, a *Account) (func(), error) {
	// Production wiring supplies the shared service. Narrow standalone test
	// fixtures can omit it without creating an independent concurrency pool.
	if s.concurrencyService == nil {
		return func() {}, nil
	}
	cache, ok := s.concurrencyService.cache.(DiagnosticConcurrencyCache)
	if !ok {
		return nil, errors.New("独立测试并发服务不可用")
	}
	requestID := generateRequestID()
	acquired, err := cache.AcquireDiagnosticAccountSlot(ctx, a.ID, requestID)
	if err != nil {
		return nil, fmt.Errorf("测试并发准入不可用: %w", err)
	}
	if !acquired {
		return nil, ErrIntelligentAccountBusy
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = cache.ReleaseDiagnosticAccountSlot(releaseCtx, a.ID, requestID)
		})
	}, nil
}

// DiagnosticConcurrencyCache reserves one independent slot per account for
// admin/automatic tests. It never consumes or expands production capacity.
type DiagnosticConcurrencyCache interface {
	AcquireDiagnosticAccountSlot(context.Context, int64, string) (bool, error)
	ReleaseDiagnosticAccountSlot(context.Context, int64, string) error
}

// Internal-only marker, attached after diagnostic admission; never read from client headers.
type diagnosticAccountKey struct{}

func withDiagnosticAccount(ctx context.Context, id int64) context.Context {
	return context.WithValue(ctx, diagnosticAccountKey{}, id)
}
func IsDiagnosticAccountRequest(ctx context.Context, id int64) bool {
	return id > 0 && ctx.Value(diagnosticAccountKey{}) == id
}
