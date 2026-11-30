package service

import (
	"context"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	gocache "github.com/patrickmn/go-cache"
	"golang.org/x/sync/singleflight"
)

type userGroupRateResolver struct {
	repo         UserGroupRateRepository
	cache        *gocache.Cache
	cacheTTL     time.Duration
	sf           *singleflight.Group
	logComponent string
}

func newUserGroupRateResolver(repo UserGroupRateRepository, cache *gocache.Cache, cacheTTL time.Duration, sf *singleflight.Group, logComponent string) *userGroupRateResolver {
	if cacheTTL <= 0 {
		cacheTTL = defaultUserGroupRateCacheTTL
	}
	if cache == nil {
		cache = gocache.New(cacheTTL, time.Minute)
	}
	if logComponent == "" {
		logComponent = "service.gateway"
	}
	if sf == nil {
		sf = &singleflight.Group{}
	}

	return &userGroupRateResolver{
		repo:         repo,
		cache:        cache,
		cacheTTL:     cacheTTL,
		sf:           sf,
		logComponent: logComponent,
	}
}

type cachedUserGroupRate struct {
	Multiplier float64
	Explicit   bool
}

func (r *userGroupRateResolver) Resolve(ctx context.Context, userID, groupID int64, groupDefaultMultiplier float64) float64 {
	defaultRate := func() float64 { return EffectiveGroupRateAt(groupID, groupDefaultMultiplier, time.Now()) }
	if r == nil || userID <= 0 || groupID <= 0 {
		return defaultRate()
	}
	key := fmt.Sprintf("%d:%d", userID, groupID)
	resolve := func(v any) (float64, bool) {
		switch x := v.(type) {
		case cachedUserGroupRate:
			if x.Explicit {
				return x.Multiplier, true
			}
			return defaultRate(), true
		case float64:
			return x, true
		}
		return 0, false
	}
	if r.cache != nil {
		if v, ok := r.cache.Get(key); ok {
			if rate, valid := resolve(v); valid {
				userGroupRateCacheHitTotal.Add(1)
				return rate
			}
		}
	}
	if r.repo == nil {
		return defaultRate()
	}
	userGroupRateCacheMissTotal.Add(1)
	value, err, shared := r.sf.Do(key, func() (any, error) {
		if r.cache != nil {
			if v, ok := r.cache.Get(key); ok {
				if _, valid := resolve(v); valid {
					return v, nil
				}
			}
		}
		userGroupRateCacheLoadTotal.Add(1)
		userRate, e := r.repo.GetByUserAndGroup(ctx, userID, groupID)
		if e != nil {
			return nil, e
		}
		entry := cachedUserGroupRate{}
		if userRate != nil {
			entry.Multiplier = *userRate
			entry.Explicit = true
		}
		if r.cache != nil {
			if entry.Explicit {
				r.cache.Set(key, entry.Multiplier, r.cacheTTL)
			} else {
				r.cache.Set(key, entry, r.cacheTTL)
			}
		}
		return entry, nil
	})
	if shared {
		userGroupRateCacheSFSharedTotal.Add(1)
	}
	if err != nil {
		userGroupRateCacheFallbackTotal.Add(1)
		logger.LegacyPrintf(r.logComponent, "get user group rate failed, fallback to group default: user=%d group=%d err=%v", userID, groupID, err)
		return defaultRate()
	}
	if result, ok := resolve(value); ok {
		return result
	}
	return defaultRate()
}
