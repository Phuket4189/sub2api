package service

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"
)

type gachaTrialContextKey struct{}

type GachaTrialRequest struct {
	Service   *GachaService
	KeyID     int64
	LeaseID   string
	started   chan struct{}
	startOnce sync.Once
}

func NewGachaTrialRequest(s *GachaService, keyID int64, leaseID string) *GachaTrialRequest {
	return &GachaTrialRequest{Service: s, KeyID: keyID, LeaseID: leaseID, started: make(chan struct{})}
}
func (r *GachaTrialRequest) StartedSignal() <-chan struct{} { return r.started }
func (r *GachaTrialRequest) notifyStarted() {
	r.startOnce.Do(func() {
		if r.started != nil {
			close(r.started)
		}
	})
}

func WithGachaTrialRequest(ctx context.Context, request *GachaTrialRequest) context.Context {
	return context.WithValue(ctx, gachaTrialContextKey{}, request)
}
func GachaTrialRequestFromContext(ctx context.Context) *GachaTrialRequest {
	if ctx == nil {
		return nil
	}
	value, _ := ctx.Value(gachaTrialContextKey{}).(*GachaTrialRequest)
	return value
}
func (s *APIKeyService) SetGachaService(gacha *GachaService) {
	if s.gachaCleanupCancel != nil {
		s.gachaCleanupCancel()
	}
	s.gachaCleanupCancel = nil
	s.gacha = gacha
	if gacha != nil && gacha.db != nil && !gacha.retired {
		ctx, cancel := context.WithCancel(context.Background())
		s.gachaCleanupCancel = cancel
		go RunGachaTrialCleanup(ctx, gacha)
	}
}
func (s *APIKeyService) StopGachaCleanup() {
	if s.gachaCleanupCancel != nil {
		s.gachaCleanupCancel()
	}
}
func (s *APIKeyService) GachaService() *GachaService { return s.gacha }
func (s *GachaService) Retired() bool                { return s == nil || s.retired }
func (s *APIKeyService) TrialCredentialForOwner(ctx context.Context, userID, keyID int64) (string, error) {
	if s.gacha == nil || s.gacha.retired {
		return "", ErrAPIKeyNotFound
	}
	return s.gacha.TrialCredentialForOwner(ctx, userID, keyID)
}
func ProvideManagedGachaService(db *sql.DB, encryptor SecretEncryptor, billing *BillingCacheService, auth APIKeyAuthCacheInvalidator, keys *APIKeyService) *GachaService {
	managed := NewGachaService(db, encryptor, billing, auth)
	managed.retired = true
	keys.SetGachaService(managed)
	return managed
}

func (s *APIKeyService) getTrialKey(ctx context.Context, credential string) (*APIKey, error) {
	if s.gacha == nil || s.gacha.retired {
		return nil, ErrAPIKeyNotFound
	}
	item, err := s.gacha.LookupTrialCredential(ctx, credential)
	if err != nil {
		return nil, err
	}
	if item == nil || item.KeyID <= 0 {
		return nil, ErrAPIKeyNotFound
	}
	key, err := s.apiKeyRepo.GetByID(ctx, item.KeyID)
	if err != nil {
		return nil, err
	}
	if key == nil || key.UserID != item.UserID || key.GroupID == nil || item.TrialConfig == nil || *key.GroupID != item.TrialConfig.GroupID {
		return nil, ErrAPIKeyNotFound
	}
	key.Key = credential
	key.Trial = item
	key.ExpiresAt = item.ExpiresAt
	key.Quota = item.MaxCost
	key.QuotaUsed = item.UsedCost
	s.compileAPIKeyIPRules(key)
	return key, nil
}

func (s *APIKeyService) rejectManagedTrialMutation(ctx context.Context, id int64) error {
	if s.gacha == nil {
		return nil
	}
	item, err := s.gacha.TrialItem(ctx, id)
	if err != nil && !errors.Is(err, ErrAPIKeyNotFound) {
		return err
	}
	if item != nil {
		return gachaBad("历史体验 Key 的授权范围不可修改；扭蛋机和奖励仓库已下架")
	}
	return nil
}

// RunGachaTrialCleanup removes expired credentials while retaining reward/usage history.
// Authentication rechecks the deadline on every request; cleanup is not the access gate.
func RunGachaTrialCleanup(ctx context.Context, s *GachaService) {
	if s == nil {
		return
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		sweep, cancel := context.WithTimeout(ctx, 3*time.Second)
		_, _ = s.CleanupExpiredTrials(sweep)
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func IsGachaTrialCredential(key string) bool { return strings.HasPrefix(key, GachaTrialKeyPrefix) }
