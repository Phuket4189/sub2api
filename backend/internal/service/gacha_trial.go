package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"
)

type GachaTrialAdmission struct {
	Item    *GachaInventoryItem
	LeaseID string
	Release func()
}

// TrialItem deliberately retains the audit mapping after expiry. Authentication
// and admission separately require active state; billing must still identify
// sponsored usage after its credential has been destroyed.
func (s *GachaService) TrialItem(ctx context.Context, keyID int64) (*GachaInventoryItem, error) {
	if keyID <= 0 {
		return nil, nil
	}
	item, err := scanGachaInventory(s.db.QueryRowContext(ctx, `SELECT `+gachaInventoryColumns+` FROM gacha_inventory WHERE api_key_id=$1 AND kind='trial_key'`, keyID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return item, err
}

func (s *GachaService) LookupTrialCredential(ctx context.Context, credential string) (*GachaInventoryItem, error) {
	if !strings.HasPrefix(credential, GachaTrialKeyPrefix) {
		return nil, nil
	}
	if len(credential) != len(GachaTrialKeyPrefix)+64 {
		return nil, ErrGachaTrialUnavailable
	}
	hash := sha256.Sum256([]byte(credential))
	var keyID int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM api_keys WHERE key_hash=$1 AND LEFT(key_prefix,9)='sk-trial_' AND deleted_at IS NULL AND status IN ('active','quota_exhausted')`, hex.EncodeToString(hash[:])).Scan(&keyID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrGachaTrialUnavailable
	}
	if err != nil {
		return nil, err
	}
	item, err := s.TrialItem(ctx, keyID)
	if err != nil {
		return nil, err
	}
	if item == nil || item.Status != "active" || item.TrialConfig == nil || item.credential == "" {
		return nil, ErrGachaTrialUnavailable
	}
	if gachaTrialExpired(item, time.Now()) {
		_, _ = s.cleanupTrialOwner(ctx, item.UserID)
		return nil, ErrGachaTrialUnavailable
	}
	if item.UsedCost >= item.MaxCost {
		return nil, ErrGachaTrialQuota
	}
	var owner, group int64
	var status string
	err = s.db.QueryRowContext(ctx, `SELECT user_id,COALESCE(group_id,0),status FROM api_keys WHERE id=$1 AND deleted_at IS NULL`, keyID).Scan(&owner, &group, &status)
	if errors.Is(err, sql.ErrNoRows) || owner != item.UserID || group != item.TrialConfig.GroupID || status != "active" {
		return nil, ErrGachaTrialUnavailable
	}
	if err != nil {
		return nil, err
	}
	return item, nil
}

func (s *GachaService) TrialCredentialForOwner(ctx context.Context, userID, keyID int64) (string, error) {
	item, err := s.TrialItem(ctx, keyID)
	if err != nil {
		return "", err
	}
	if item == nil || item.UserID != userID {
		return "", ErrGachaInventoryNotFound
	}
	if s.encryptor == nil || item.Status != "active" || item.credential == "" || gachaTrialExpired(item, time.Now()) {
		return "", ErrGachaTrialUnavailable
	}
	credential, err := s.encryptor.Decrypt(item.credential)
	if err != nil {
		return "", err
	}
	bound, err := s.LookupTrialCredential(ctx, credential)
	if err != nil {
		return "", err
	}
	if bound == nil || bound.KeyID != keyID || bound.UserID != userID {
		return "", ErrGachaTrialUnavailable
	}
	return credential, nil
}

func validateTrialKeyRow(ctx context.Context, tx *sql.Tx, item *GachaInventoryItem) error {
	if item == nil || item.TrialConfig == nil || item.KeyID <= 0 || item.Status != "active" || item.credential == "" {
		return ErrGachaTrialUnavailable
	}
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM api_keys WHERE id=$1 AND user_id=$2 AND group_id=$3 AND deleted_at IS NULL AND key_hash IS NOT NULL AND status IN ('active','quota_exhausted') FOR UPDATE`, item.KeyID, item.UserID, item.TrialConfig.GroupID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrGachaTrialUnavailable
	}
	return err
}

func (s *GachaService) lockTrialKey(ctx context.Context, tx *sql.Tx, keyID int64) (*GachaInventoryItem, time.Time, error) {
	var owner int64
	err := tx.QueryRowContext(ctx, `SELECT user_id FROM gacha_inventory WHERE api_key_id=$1 AND kind='trial_key'`, keyID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, time.Time{}, ErrGachaTrialUnavailable
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	if err = gachaLockInventoryOwner(ctx, tx, owner); err != nil {
		return nil, time.Time{}, err
	}
	item, err := scanGachaInventory(tx.QueryRowContext(ctx, `SELECT `+gachaInventoryColumns+` FROM gacha_inventory WHERE api_key_id=$1 AND user_id=$2 AND kind='trial_key' FOR UPDATE`, keyID, owner))
	if err != nil {
		return nil, time.Time{}, err
	}
	now, err := gachaInventoryNow(ctx, tx)
	if err != nil {
		return nil, now, err
	}
	if err = validateTrialKeyRow(ctx, tx, item); err != nil {
		return nil, now, err
	}
	if gachaTrialExpired(item, now) {
		return item, now, ErrGachaTrialUnavailable
	}
	return item, now, nil
}

// AdmitTrial must be called only after the gateway has validated a generation
// body and its exact public model. Discovery/status/authentication do not call it.
func (s *GachaService) AdmitTrial(ctx context.Context, keyID int64, model string) (*GachaTrialAdmission, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	item, now, err := s.lockTrialKey(ctx, tx, keyID)
	if err != nil {
		if item != nil && gachaTrialExpired(item, now) {
			if e := s.expireTrialTx(ctx, tx, item); e != nil {
				return nil, e
			}
			if e := tx.Commit(); e != nil {
				return nil, e
			}
			s.invalidateTrialOwner(item.UserID)
		}
		return nil, err
	}
	matched := false
	for _, allowed := range item.TrialConfig.Models {
		if model == allowed {
			matched = true
			break
		}
	}
	if !matched {
		return nil, gachaBad("该试用令牌仅支持道具指定的精确模型")
	}
	if item.UsedCost >= item.MaxCost {
		return nil, ErrGachaTrialQuota
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM gacha_trial_leases WHERE inventory_id=$1 AND expires_at<=clock_timestamp()`, item.ID); err != nil {
		return nil, err
	}
	var count int
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM gacha_trial_leases WHERE inventory_id=$1`, item.ID).Scan(&count); err != nil {
		return nil, err
	}
	if count >= item.TrialConfig.Concurrency {
		return nil, ErrGachaTrialConcurrency
	}
	leaseBytes := make([]byte, 24)
	if _, err = rand.Read(leaseBytes); err != nil {
		return nil, err
	}
	leaseID := hex.EncodeToString(leaseBytes)
	if _, err = tx.ExecContext(ctx, `INSERT INTO gacha_trial_leases(id,inventory_id,api_key_id,expires_at) VALUES($1,$2,$3,$4)`, leaseID, item.ID, keyID, now.Add(2*time.Minute)); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = s.db.ExecContext(releaseCtx, `DELETE FROM gacha_trial_leases WHERE id=$1 AND api_key_id=$2`, leaseID, keyID)
		})
	}
	return &GachaTrialAdmission{Item: item, LeaseID: leaseID, Release: release}, nil
}

// Renew alongside the request's fresh-expiry watch every 30 seconds. The lease
// is independent of the original deadline, so extending a key can keep a stream.
func (s *GachaService) TouchTrialLease(ctx context.Context, leaseID string) error {
	result, err := s.db.ExecContext(ctx, `UPDATE gacha_trial_leases l SET expires_at=clock_timestamp()+INTERVAL '2 minutes' FROM gacha_inventory i WHERE l.id=$1 AND i.id=l.inventory_id AND i.status='active' AND (i.expires_at IS NULL OR i.expires_at>clock_timestamp())`, leaseID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrGachaTrialUnavailable
	}
	return nil
}

func (s *GachaService) ReserveTrialCost(ctx context.Context, keyID int64, requestToken string, estimate float64) (func(), error) {
	if len(requestToken) < 16 || len(requestToken) > 100 || strings.ContainsAny(requestToken, " \t\n\r") || math.IsNaN(estimate) || math.IsInf(estimate, 0) || estimate <= 0 || estimate > gachaTrialMaxCost {
		return nil, gachaBad("试用调用缺少有效的费用预估或请求编号")
	}
	estimate = decimal.NewFromFloat(estimate).RoundCeil(8).InexactFloat64()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	item, now, err := s.lockTrialKey(ctx, tx, keyID)
	if err != nil {
		return nil, err
	}
	var lease string
	err = tx.QueryRowContext(ctx, `SELECT id FROM gacha_trial_leases WHERE id=$1 AND api_key_id=$2 AND inventory_id=$3 AND expires_at>clock_timestamp() FOR UPDATE`, requestToken, keyID, item.ID).Scan(&lease)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrGachaTrialUnavailable
	}
	if err != nil {
		return nil, err
	}
	var existing float64
	var existingKey int64
	err = tx.QueryRowContext(ctx, `SELECT api_key_id,reserved_cost FROM gacha_trial_cost_reservations WHERE request_token=$1 FOR UPDATE`, requestToken).Scan(&existingKey, &existing)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err == nil && existingKey != keyID {
		return nil, ErrGachaTrialUnavailable
	}
	amount := math.Max(existing, estimate)
	var reservedRaw string
	if err = tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(reserved_cost),0)::text FROM gacha_trial_cost_reservations WHERE inventory_id=$1`, item.ID).Scan(&reservedRaw); err != nil {
		return nil, err
	}
	reserved, err := decimal.NewFromString(reservedRaw)
	if err != nil {
		return nil, err
	}
	needed := decimal.NewFromFloat(item.UsedCost).Add(reserved).Sub(decimal.NewFromFloat(existing)).Add(decimal.NewFromFloat(amount))
	if needed.GreaterThan(decimal.NewFromFloat(item.MaxCost)) {
		return nil, ErrGachaTrialQuota
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO gacha_trial_cost_reservations(request_token,inventory_id,api_key_id,reserved_cost,expires_at) VALUES($1,$2,$3,$4,clock_timestamp()+INTERVAL '24 hours') ON CONFLICT(request_token) DO UPDATE SET reserved_cost=EXCLUDED.reserved_cost,expires_at=EXCLUDED.expires_at`, requestToken, item.ID, keyID, amount)
	if err != nil {
		return nil, err
	}
	// The timer starts only after both syntax/model admission and a successful
	// price-backed wallet reservation. Rejected/unpriced requests consume no time.
	if item.StartedAt == nil {
		expiry := now.Add(time.Duration(item.TrialConfig.DurationSeconds) * time.Second)
		if _, err = tx.ExecContext(ctx, `UPDATE gacha_inventory SET started_at=$1,expires_at=$2,updated_at=clock_timestamp() WHERE id=$3`, now, expiry, item.ID); err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE api_keys SET expires_at=$1,updated_at=clock_timestamp() WHERE id=$2`, expiry, keyID); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = s.db.ExecContext(releaseCtx, `DELETE FROM gacha_trial_cost_reservations WHERE request_token=$1 AND api_key_id=$2`, requestToken, keyID)
		})
	}, nil
}

func (s *GachaService) expireTrialTx(ctx context.Context, tx *sql.Tx, item *GachaInventoryItem) error {
	if item.Kind != "trial_key" {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE gacha_inventory SET status='expired',credential_ciphertext='',updated_at=clock_timestamp() WHERE id=$1`, item.ID); err != nil {
		return err
	}
	if item.KeyID > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE api_keys SET key=NULL,key_hash=NULL,status='expired',deleted_at=COALESCE(deleted_at,clock_timestamp()),updated_at=clock_timestamp() WHERE id=$1 AND user_id=$2`, item.KeyID, item.UserID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM gacha_trial_leases WHERE inventory_id=$1`, item.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM gacha_trial_cost_reservations WHERE inventory_id=$1`, item.ID); err != nil {
			return err
		}
	}
	return nil
}

func (s *GachaService) cleanupTrialOwner(ctx context.Context, user int64) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var owner int64
	if err = tx.QueryRowContext(ctx, `SELECT id FROM users WHERE id=$1 AND deleted_at IS NULL FOR UPDATE`, user).Scan(&owner); errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+gachaInventoryColumns+` FROM gacha_inventory WHERE user_id=$1 AND kind='trial_key' AND status='active' AND expires_at<=clock_timestamp() ORDER BY id FOR UPDATE`, user)
	if err != nil {
		return 0, err
	}
	items := []*GachaInventoryItem{}
	for rows.Next() {
		item, e := scanGachaInventory(rows)
		if e != nil {
			rows.Close()
			return 0, e
		}
		items = append(items, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, err
	}
	for _, item := range items {
		if err = s.expireTrialTx(ctx, tx, item); err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	if len(items) > 0 {
		s.invalidateTrialOwner(user)
	}
	return int64(len(items)), nil
}

func (s *GachaService) CleanupExpiredTrials(ctx context.Context) (int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT user_id FROM gacha_inventory WHERE kind='trial_key' AND status='active' AND expires_at<=clock_timestamp() LIMIT 100`)
	if err != nil {
		return 0, err
	}
	users := []int64{}
	for rows.Next() {
		var user int64
		if err = rows.Scan(&user); err != nil {
			rows.Close()
			return 0, err
		}
		users = append(users, user)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, err
	}
	var expired int64
	for _, user := range users {
		n, e := s.cleanupTrialOwner(ctx, user)
		if e != nil {
			return expired, e
		}
		expired += n
	}
	if _, err = s.db.ExecContext(ctx, `DELETE FROM gacha_trial_leases WHERE expires_at<=clock_timestamp()`); err != nil {
		return expired, err
	}
	if _, err = s.db.ExecContext(ctx, `DELETE FROM gacha_trial_cost_reservations r USING gacha_inventory i WHERE r.inventory_id=i.id AND (i.status IN ('expired','consumed') OR (i.expires_at IS NOT NULL AND i.expires_at<=clock_timestamp()))`); err != nil {
		return expired, err
	}
	return expired, nil
}
