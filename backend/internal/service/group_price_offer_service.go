package service

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// GroupPriceOfferService manages pricing schedules independently of retired rewards.
type GroupPriceOfferService struct {
	db        *sql.DB
	authCache APIKeyAuthCacheInvalidator
}

func NewGroupPriceOfferService(db *sql.DB, authCache APIKeyAuthCacheInvalidator) (*GroupPriceOfferService, error) {
	if err := StartGroupPriceOfferRegistry(db); err != nil {
		return nil, err
	}
	return &GroupPriceOfferService{db: db, authCache: authCache}, nil
}

func (s *GroupPriceOfferService) Offers(ctx context.Context) ([]GroupPriceOffer, error) {
	if err := loadGroupPriceOffers(ctx, s.db); err != nil {
		return nil, err
	}
	offerRegistry.RLock()
	out := make([]GroupPriceOffer, 0, len(offerRegistry.rows))
	now := time.Now()
	for _, offer := range offerRegistry.rows {
		offer.ServerTime = now
		out = append(out, offer)
	}
	offerRegistry.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].GroupID < out[j].GroupID })
	return out, nil
}

func (s *GroupPriceOfferService) SaveOffer(ctx context.Context, actor int64, offer GroupPriceOffer) ([]GroupPriceOffer, error) {
	if adminaccess.RestrictedFromContext(ctx) != nil {
		return nil, infraerrors.Forbidden("GROUP_PRICE_OFFER_FORBIDDEN", "管理密钥未获价格方案管理权限")
	}
	if !PlatformFinancialWritesReady() {
		return nil, infraerrors.Conflict("PRICING_UPGRADE_IN_PROGRESS", "升级尚未完成，价格方案暂时只读")
	}
	if actor <= 0 {
		return nil, infraerrors.Forbidden("SUPER_ADMIN_REQUIRED", "只有超级管理员可以修改价格方案")
	}
	if err := offer.Validate(); err != nil {
		return nil, infraerrors.BadRequest("INVALID_GROUP_PRICE_OFFER", err.Error())
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// Recheck the authenticated actor in the transaction; do not trust a client role.
	var role, status string
	if err = tx.QueryRowContext(ctx, `SELECT role,status FROM users WHERE id=$1 AND deleted_at IS NULL FOR SHARE`, actor).Scan(&role, &status); err != nil {
		return nil, err
	}
	if role != RoleSuperAdmin || status != StatusActive {
		return nil, infraerrors.Forbidden("SUPER_ADMIN_REQUIRED", "只有超级管理员可以修改价格方案")
	}
	var name string
	if err = tx.QueryRowContext(ctx, `SELECT name FROM groups WHERE id=$1 AND deleted_at IS NULL FOR UPDATE`, offer.GroupID).Scan(&name); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, infraerrors.BadRequest("GROUP_NOT_FOUND", "分组不存在")
		}
		return nil, err
	}
	var revision int64
	err = tx.QueryRowContext(ctx, `SELECT revision FROM group_price_offers WHERE group_id=$1 FOR UPDATE`, offer.GroupID).Scan(&revision)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if revision != offer.Revision {
		return nil, infraerrors.Conflict("GROUP_PRICE_OFFER_CHANGED", "价格方案已被更新，请刷新后重试")
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO group_price_offers(group_id,standard_rate,sale_rate,enabled,starts_at,ends_at,updated_by) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(group_id) DO UPDATE SET standard_rate=EXCLUDED.standard_rate,sale_rate=EXCLUDED.sale_rate,enabled=EXCLUDED.enabled,starts_at=EXCLUDED.starts_at,ends_at=EXCLUDED.ends_at,revision=group_price_offers.revision+1,updated_by=EXCLUDED.updated_by,updated_at=now()`, offer.GroupID, offer.StandardRate, offer.SaleRate, offer.Enabled, offer.StartsAt, offer.EndsAt, actor)
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE groups SET rate_multiplier=$1,updated_at=now() WHERE id=$2`, offer.StandardRate, offer.GroupID); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	offer.Revision, offer.GroupName = revision+1, name
	putGroupPriceOffer(offer)
	if s.authCache != nil {
		s.authCache.InvalidateAuthCacheByGroupID(ctx, offer.GroupID)
	}
	return s.Offers(ctx)
}
