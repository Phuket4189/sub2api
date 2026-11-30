package service

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"math"
	"os"
	"sync"
	"time"
)

type GroupPriceOffer struct {
	ServerTime   time.Time  `json:"server_time"`
	GroupID      int64      `json:"group_id"`
	GroupName    string     `json:"group_name"`
	StandardRate float64    `json:"standard_rate"`
	SaleRate     float64    `json:"sale_rate"`
	Enabled      bool       `json:"enabled"`
	StartsAt     *time.Time `json:"starts_at"`
	EndsAt       *time.Time `json:"ends_at"`
	Revision     int64      `json:"revision"`
}

func (o GroupPriceOffer) ActiveAt(at time.Time) bool {
	return o.Enabled && (o.StartsAt == nil || !at.Before(*o.StartsAt)) && (o.EndsAt == nil || at.Before(*o.EndsAt))
}
func (o GroupPriceOffer) RateAt(at time.Time) float64 {
	if o.ActiveAt(at) {
		return o.SaleRate
	}
	return o.StandardRate
}
func (o GroupPriceOffer) Validate() error {
	if o.GroupID <= 0 || math.IsNaN(o.StandardRate) || math.IsInf(o.StandardRate, 0) || math.IsNaN(o.SaleRate) || math.IsInf(o.SaleRate, 0) || o.StandardRate < 0 || o.StandardRate > 1000000 || o.SaleRate < 0 || o.SaleRate > o.StandardRate {
		return errors.New("标准倍率与优惠倍率不正确，优惠价不得高于标准价")
	}
	if o.StartsAt != nil && o.EndsAt != nil && !o.EndsAt.After(*o.StartsAt) {
		return errors.New("活动结束时间必须晚于开始时间")
	}
	return nil
}

var offerRegistry = struct {
	sync.RWMutex
	rows map[int64]GroupPriceOffer
}{rows: map[int64]GroupPriceOffer{}}
var offerRegistryOnce sync.Once

func GetGroupPriceOffer(id int64) *GroupPriceOffer {
	offerRegistry.RLock()
	o, ok := offerRegistry.rows[id]
	offerRegistry.RUnlock()
	if !ok {
		return nil
	}
	o.ServerTime = time.Now()
	return &o
}
func EffectiveGroupRateAt(groupID int64, fallback float64, at time.Time) float64 {
	if o := GetGroupPriceOffer(groupID); o != nil {
		return o.RateAt(at)
	}
	return fallback
}
func GroupStandardRate(groupID int64, fallback float64) float64 {
	if o := GetGroupPriceOffer(groupID); o != nil {
		return o.StandardRate
	}
	return fallback
}
func putGroupPriceOffer(o GroupPriceOffer) {
	offerRegistry.Lock()
	offerRegistry.rows[o.GroupID] = o
	offerRegistry.Unlock()
}
func loadGroupPriceOffers(ctx context.Context, db *sql.DB) error {
	rows, e := db.QueryContext(ctx, `SELECT o.group_id,g.name,o.standard_rate,o.sale_rate,o.enabled,o.starts_at,o.ends_at,o.revision FROM group_price_offers o JOIN groups g ON g.id=o.group_id WHERE g.deleted_at IS NULL`)
	if e != nil {
		return e
	}
	defer rows.Close()
	out := map[int64]GroupPriceOffer{}
	for rows.Next() {
		var o GroupPriceOffer
		if e = rows.Scan(&o.GroupID, &o.GroupName, &o.StandardRate, &o.SaleRate, &o.Enabled, &o.StartsAt, &o.EndsAt, &o.Revision); e != nil {
			return e
		}
		if e = o.Validate(); e != nil {
			return e
		}
		out[o.GroupID] = o
	}
	if e = rows.Err(); e != nil {
		return e
	}
	offerRegistry.Lock()
	for id, old := range offerRegistry.rows {
		if current, exists := out[id]; !exists || old.Revision > current.Revision {
			out[id] = old
		}
	}
	offerRegistry.rows = out
	offerRegistry.Unlock()
	return nil
}

// Schedules, not evaluated prices, are shared. Expiry is evaluated per bill even
// while repository/auth caches remain warm. A read failure keeps the last facts.
func StartGroupPriceOfferRegistry(db *sql.DB) error {
	if db == nil {
		return errors.New("operations database unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	err := loadGroupPriceOffers(ctx, db)
	cancel()
	if err != nil {
		return err
	}
	offerRegistryOnce.Do(func() {
		go func() {
			t := time.NewTicker(10 * time.Second)
			defer t.Stop()
			for range t.C {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				if err := loadGroupPriceOffers(ctx, db); err != nil {
					slog.Warn("group_price_offer_refresh_failed", "error", err)
				}
				cancel()
			}
		}()
	})
	return nil
}

// During a blue/green upgrade, new financial mutations stay closed until the
// previous API worker has drained. Normal API inference is unaffected.
func PlatformFinancialWritesReady() bool {
	p := os.Getenv("PLATFORM_OPS_WRITES_READY_FILE")
	if p == "" {
		return true
	}
	_, e := os.Stat(p)
	return e == nil
}
