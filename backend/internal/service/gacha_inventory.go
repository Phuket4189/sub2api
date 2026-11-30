package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"time"
	"unicode"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/shopspring/decimal"
)

const GachaTrialKeyPrefix = "sk-trial_"
const gachaTrialMaxDuration int64 = 365 * 24 * 60 * 60
const gachaTrialMaxCost = 1000000

var ErrGachaInventoryNotFound = infraerrors.NotFound("GACHA_INVENTORY_NOT_FOUND", "库存道具不存在")
var ErrGachaTrialUnavailable = infraerrors.Forbidden("GACHA_TRIAL_UNAVAILABLE", "试用令牌已失效或不可用")
var ErrGachaTrialQuota = infraerrors.Forbidden("GACHA_TRIAL_QUOTA", "体验额度不足，或已有请求正在占用额度，请待结算后重试")
var ErrGachaTrialConcurrency = infraerrors.TooManyRequests("GACHA_TRIAL_CONCURRENCY", "试用令牌已达到并发上限")

type GachaTrialConfig struct {
	GroupID         int64    `json:"group_id"`
	Models          []string `json:"models"`
	DurationSeconds int64    `json:"duration_seconds"`
	Concurrency     int      `json:"concurrency"`
	MaxCost         float64  `json:"max_cost"`
}

type GachaInventoryItem struct {
	ID               int64             `json:"id"`
	UserID           int64             `json:"user_id"`
	PrizeID          int64             `json:"prize_id"`
	DrawID           int64             `json:"draw_id"`
	Name             string            `json:"name"`
	Kind             string            `json:"kind"`
	Status           string            `json:"status"`
	TrialConfig      *GachaTrialConfig `json:"trial_config,omitempty"`
	ActivatedAt      *time.Time        `json:"activated_at,omitempty"`
	StartedAt        *time.Time        `json:"started_at,omitempty"`
	ExpiresAt        *time.Time        `json:"expires_at,omitempty"`
	KeyID            int64             `json:"key_id,omitempty"`
	KeyPrefix        string            `json:"key_prefix,omitempty"`
	MaxCost          float64           `json:"max_cost"`
	UsedCost         float64           `json:"used_cost"`
	RemainingCost    float64           `json:"remaining_cost"`
	RemainingSeconds int64             `json:"remaining_seconds"`
	MergedInto       int64             `json:"merged_into,omitempty"`
	CreatedAt        time.Time         `json:"created_at"`
	credential       string
}

type GachaInventoryActivation struct {
	Item             GachaInventoryItem `json:"item"`
	Key              string             `json:"key"`
	AlreadyActivated bool               `json:"already_activated"`
}

const gachaInventoryColumns = `id,user_id,prize_id,draw_id,name,kind,status,trial_config,COALESCE(api_key_id,0),key_prefix,credential_ciphertext,max_cost,used_cost,activated_at,started_at,expires_at,COALESCE(merged_into,0),created_at`

func scanGachaInventory(row gachaScanner) (*GachaInventoryItem, error) {
	i := &GachaInventoryItem{}
	var raw []byte
	if err := row.Scan(&i.ID, &i.UserID, &i.PrizeID, &i.DrawID, &i.Name, &i.Kind, &i.Status, &raw, &i.KeyID, &i.KeyPrefix, &i.credential, &i.MaxCost, &i.UsedCost, &i.ActivatedAt, &i.StartedAt, &i.ExpiresAt, &i.MergedInto, &i.CreatedAt); err != nil {
		return nil, err
	}
	if len(raw) > 0 && string(raw) != "null" {
		i.TrialConfig = &GachaTrialConfig{}
		if err := json.Unmarshal(raw, i.TrialConfig); err != nil {
			return nil, err
		}
	}
	i.RemainingCost = math.Max(0, i.MaxCost-i.UsedCost)
	if i.TrialConfig != nil {
		i.RemainingSeconds = i.TrialConfig.DurationSeconds
		if i.ExpiresAt != nil {
			i.RemainingSeconds = max(0, int64(math.Ceil(time.Until(*i.ExpiresAt).Seconds())))
		}
	}
	if i.Status == "consumed" || i.Status == "expired" {
		i.RemainingCost = 0
		i.RemainingSeconds = 0
	}
	return i, nil
}

func NormalizeGachaTrialConfig(in GachaTrialConfig) (GachaTrialConfig, error) {
	if in.GroupID <= 0 || in.DurationSeconds < 1 || in.DurationSeconds > gachaTrialMaxDuration || in.Concurrency < 1 || in.Concurrency > 64 || math.IsNaN(in.MaxCost) || math.IsInf(in.MaxCost, 0) || in.MaxCost < 0.00000001 || in.MaxCost > gachaTrialMaxCost || len(in.Models) < 1 || len(in.Models) > 100 {
		return in, gachaBad("试用分组、模型、时长、并发或消费额度无效")
	}
	models := make([]string, 0, len(in.Models))
	seen := map[string]bool{}
	for _, model := range in.Models {
		model = strings.TrimSpace(model)
		if model == "" || len(model) > 256 || strings.ContainsAny(model, "*?\x00") || strings.ContainsFunc(model, unicode.IsControl) {
			return in, gachaBad("试用模型必须是精确模型编号，不能使用通配符")
		}
		if !GachaTrialTextModel(model) {
			return in, gachaBad("当前试用道具仅支持文字对话模型，不支持图片、视频、音频或向量模型")
		}
		if !seen[model] {
			models = append(models, model)
			seen[model] = true
		}
	}
	sort.Strings(models)
	in.Models = models
	in.MaxCost = decimal.NewFromFloat(in.MaxCost).Round(8).InexactFloat64()
	return in, nil
}

func (s *GachaService) ValidateGachaTrialConfig(ctx context.Context, q gachaQuery, in GachaTrialConfig) (GachaTrialConfig, error) {
	cfg, err := NormalizeGachaTrialConfig(in)
	if err != nil {
		return cfg, err
	}
	var id int64
	if err = q.QueryRowContext(ctx, `SELECT id FROM groups WHERE id=$1 AND status='active' AND deleted_at IS NULL`, cfg.GroupID).Scan(&id); errors.Is(err, sql.ErrNoRows) {
		return cfg, gachaBad("试用分组不存在或已停用")
	} else if err != nil {
		return cfg, err
	}
	return cfg, nil
}

func (s *GachaService) AddGachaInventory(ctx context.Context, tx *sql.Tx, draw *GachaDraw) (*GachaInventoryItem, error) {
	if draw == nil || draw.ID <= 0 || draw.UserID <= 0 {
		return nil, gachaBad("库存发放记录无效")
	}
	if draw.Prize.Kind != "trial_key" && draw.Prize.Kind != "item" && draw.Prize.Kind != "code" {
		return nil, nil
	}
	existing, err := scanGachaInventory(tx.QueryRowContext(ctx, `SELECT `+gachaInventoryColumns+` FROM gacha_inventory WHERE draw_id=$1`, draw.ID))
	if err == nil {
		if existing.UserID != draw.UserID {
			return nil, ErrGachaInventoryNotFound
		}
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	var raw any
	maxCost := 0.0
	if draw.Prize.Kind == "trial_key" {
		if draw.Prize.TrialConfig == nil {
			return nil, gachaBad("试用道具缺少发放快照")
		}
		cfg, e := NormalizeGachaTrialConfig(*draw.Prize.TrialConfig)
		if e != nil {
			return nil, e
		}
		encoded, e := json.Marshal(cfg)
		if e != nil {
			return nil, e
		}
		raw = string(encoded)
		maxCost = cfg.MaxCost
	}
	status := "available"
	if draw.Prize.Kind == "code" || (draw.Prize.Kind == "item" && draw.Status == "delivered") {
		status = "consumed"
	}
	item, err := scanGachaInventory(tx.QueryRowContext(ctx, `INSERT INTO gacha_inventory(user_id,prize_id,draw_id,name,kind,trial_config,max_cost,status) VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT(draw_id) DO NOTHING RETURNING `+gachaInventoryColumns, draw.UserID, draw.PrizeID, draw.ID, draw.Prize.Name, draw.Prize.Kind, raw, maxCost, status))
	if errors.Is(err, sql.ErrNoRows) {
		return scanGachaInventory(tx.QueryRowContext(ctx, `SELECT `+gachaInventoryColumns+` FROM gacha_inventory WHERE draw_id=$1 AND user_id=$2`, draw.ID, draw.UserID))
	}
	return item, err
}

func gachaLockInventoryOwner(ctx context.Context, tx *sql.Tx, user int64) error {
	if user <= 0 {
		return ErrGachaInventoryNotFound
	}
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE id=$1 AND deleted_at IS NULL AND status='active' FOR UPDATE`, user).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrGachaInventoryNotFound
	}
	return err
}
func readOwnedGachaInventory(ctx context.Context, tx *sql.Tx, user, id int64) (*GachaInventoryItem, error) {
	i, err := scanGachaInventory(tx.QueryRowContext(ctx, `SELECT `+gachaInventoryColumns+` FROM gacha_inventory WHERE id=$1 AND user_id=$2 FOR UPDATE`, id, user))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrGachaInventoryNotFound
	}
	return i, err
}
func gachaInventoryNow(ctx context.Context, tx *sql.Tx) (time.Time, error) {
	var now time.Time
	err := tx.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&now)
	return now, err
}
func gachaTrialExpired(i *GachaInventoryItem, now time.Time) bool {
	return i.Status == "expired" || (i.ExpiresAt != nil && !now.Before(*i.ExpiresAt))
}

func (s *GachaService) Inventory(ctx context.Context, user int64) ([]GachaInventoryItem, error) {
	return s.inventoryPage(ctx, user, 0, 0)
}
func (s *GachaService) InventoryPage(ctx context.Context, user int64, limit, offset int) ([]GachaInventoryItem, error) {
	limit = min(max(limit, 1), 100)
	offset = min(max(offset, 0), 10000000)
	return s.inventoryPage(ctx, user, limit, offset)
}
func (s *GachaService) inventoryPage(ctx context.Context, user int64, limit, offset int) ([]GachaInventoryItem, error) {
	if user <= 0 {
		return nil, ErrGachaInventoryNotFound
	}
	if _, err := s.cleanupTrialOwner(ctx, user); err != nil {
		return nil, err
	}
	query := `SELECT ` + gachaInventoryColumns + ` FROM gacha_inventory WHERE user_id=$1`
	args := []any{user}
	if limit > 0 {
		query += ` ORDER BY CASE status WHEN 'active' THEN 0 WHEN 'available' THEN 1 WHEN 'consumed' THEN 2 ELSE 3 END,id DESC LIMIT $2 OFFSET $3`
		args = append(args, limit, offset)
	} else {
		query += ` ORDER BY id DESC`
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GachaInventoryItem{}
	for rows.Next() {
		item, e := scanGachaInventory(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, *item)
	}
	return out, rows.Err()
}

func (s *GachaService) ActivateInventory(ctx context.Context, user, id int64) (*GachaInventoryActivation, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = gachaLockInventoryOwner(ctx, tx, user); err != nil {
		return nil, err
	}
	item, err := readOwnedGachaInventory(ctx, tx, user, id)
	if err != nil {
		return nil, err
	}
	if item.Kind != "trial_key" || item.TrialConfig == nil {
		return nil, gachaBad("该道具不是可激活的试用令牌")
	}

	now, err := gachaInventoryNow(ctx, tx)
	if err != nil {
		return nil, err
	}
	if gachaTrialExpired(item, now) {
		if err = s.expireTrialTx(ctx, tx, item); err != nil {
			return nil, err
		}
		if err = tx.Commit(); err != nil {
			return nil, err
		}
		s.invalidateTrialOwner(user)
		return nil, ErrGachaTrialUnavailable
	}
	if s.encryptor == nil {
		return nil, errors.New("trial credential encryption unavailable")
	}
	if item.Status == "active" {
		if err = validateTrialKeyRow(ctx, tx, item); err != nil {
			return nil, err
		}
		if item.credential == "" {
			return nil, ErrGachaTrialUnavailable
		}
		key, e := s.encryptor.Decrypt(item.credential)
		if e != nil {
			return nil, e
		}
		if err = tx.Commit(); err != nil {
			return nil, err
		}
		return &GachaInventoryActivation{Item: *item, Key: key, AlreadyActivated: true}, nil
	}
	if item.Status != "available" {
		return nil, gachaConflict("道具已经使用或合并，不能再次激活")
	}
	policy, policyErr := s.operatingSettings.GetOperatingPolicy(ctx)
	if policyErr != nil {
		return nil, policyErr
	}
	region, policyErr := s.operatingSettings.OperatingRegion(ctx, policy, user)
	if policyErr != nil {
		return nil, policyErr
	}
	for _, model := range item.TrialConfig.Models {
		if policyErr = OperatingPolicyError(policy, policy.ModelAccess(region, item.TrialConfig.GroupID, model)); policyErr != nil {
			return nil, policyErr
		}
	}

	if _, err = s.ValidateGachaTrialConfig(ctx, tx, *item.TrialConfig); err != nil {
		return nil, err
	}
	credentialBytes := make([]byte, 32)
	if _, err = rand.Read(credentialBytes); err != nil {
		return nil, err
	}
	key := GachaTrialKeyPrefix + hex.EncodeToString(credentialBytes)
	hash := sha256.Sum256([]byte(key))
	prefix := key[:16]
	ciphertext, err := s.encryptor.Encrypt(key)
	if err != nil {
		return nil, err
	}
	var keyID int64
	keyName := []rune("试用 · " + item.Name)
	if len(keyName) > 100 {
		keyName = keyName[:100]
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO api_keys(user_id,key,key_hash,key_prefix,name,group_id,status,quota,quota_used) VALUES($1,NULL,$2,$3,$4,$5,'active',$6,0) RETURNING id`, user, hex.EncodeToString(hash[:]), prefix, string(keyName), item.TrialConfig.GroupID, item.MaxCost).Scan(&keyID)
	if err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE gacha_inventory SET status='active',api_key_id=$1,key_prefix=$2,credential_ciphertext=$3,activated_at=$4,updated_at=clock_timestamp() WHERE id=$5`, keyID, prefix, ciphertext, now, item.ID)
	if err != nil {
		return nil, err
	}
	item.Status = "active"
	item.KeyID = keyID
	item.KeyPrefix = prefix
	item.ActivatedAt = &now
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	s.invalidateTrialOwner(user)
	return &GachaInventoryActivation{Item: *item, Key: key}, nil
}

func normalizeGachaInventoryIDs(ids []int64, minCount int) ([]int64, error) {
	if len(ids) < minCount || len(ids) > 50 {
		return nil, gachaBad("请选择有效的道具，单次最多50个")
	}
	out := append([]int64(nil), ids...)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	for i, id := range out {
		if id <= 0 || (i > 0 && id == out[i-1]) {
			return nil, gachaBad("道具编号无效或重复")
		}
	}
	return out, nil
}
func compatibleGachaTrial(a, b *GachaInventoryItem) bool {
	if a.Kind != "trial_key" || b.Kind != "trial_key" || a.TrialConfig == nil || b.TrialConfig == nil {
		return false
	}
	x, y := a.TrialConfig, b.TrialConfig
	if x.GroupID != y.GroupID || x.Concurrency != y.Concurrency || len(x.Models) != len(y.Models) {
		return false
	}
	for i := range x.Models {
		if x.Models[i] != y.Models[i] {
			return false
		}
	}
	return true
}
func combineGachaTrial(target *GachaInventoryItem, sources []*GachaInventoryItem) (GachaTrialConfig, error) {
	if target.TrialConfig == nil {
		return GachaTrialConfig{}, gachaBad("试用道具配置缺失")
	}
	cfg := *target.TrialConfig
	cost := decimal.NewFromFloat(target.MaxCost)
	for _, source := range sources {
		if !compatibleGachaTrial(target, source) || source.Status != "available" || source.StartedAt != nil || source.KeyID != 0 || source.UsedCost != 0 {
			return cfg, gachaConflict("只能使用同分组、相同模型集合和并发数的未使用道具")
		}
		if source.TrialConfig.DurationSeconds > gachaTrialMaxDuration-cfg.DurationSeconds {
			return cfg, gachaBad("合并后的试用时长超过上限")
		}
		cfg.DurationSeconds += source.TrialConfig.DurationSeconds
		cost = cost.Add(decimal.NewFromFloat(source.MaxCost))
	}
	cfg.MaxCost = cost.InexactFloat64()
	return NormalizeGachaTrialConfig(cfg)
}

func (s *GachaService) MergeInventory(ctx context.Context, user int64, ids []int64) (*GachaInventoryItem, error) {
	ids, err := normalizeGachaInventoryIDs(ids, 2)
	if err != nil {
		return nil, err
	}
	return s.combineInventory(ctx, user, ids[0], ids[1:], false)
}
func (s *GachaService) ExtendInventory(ctx context.Context, user, targetID int64, ids []int64) (*GachaInventoryItem, error) {
	ids, err := normalizeGachaInventoryIDs(ids, 1)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if id == targetID {
			return nil, gachaBad("续期来源不能包含目标令牌")
		}
	}
	return s.combineInventory(ctx, user, targetID, ids, true)
}
func (s *GachaService) combineInventory(ctx context.Context, user, targetID int64, sourceIDs []int64, extend bool) (*GachaInventoryItem, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = gachaLockInventoryOwner(ctx, tx, user); err != nil {
		return nil, err
	}
	target, err := readOwnedGachaInventory(ctx, tx, user, targetID)
	if err != nil {
		return nil, err
	}
	sources := make([]*GachaInventoryItem, 0, len(sourceIDs))
	replay := true
	for _, id := range sourceIDs {
		source, e := readOwnedGachaInventory(ctx, tx, user, id)
		if e != nil {
			return nil, e
		}
		sources = append(sources, source)
		replay = replay && source.Status == "consumed" && source.MergedInto == targetID
	}
	if replay {
		if err = tx.Commit(); err != nil {
			return nil, err
		}
		return target, nil
	}
	now, err := gachaInventoryNow(ctx, tx)
	if err != nil {
		return nil, err
	}
	if gachaTrialExpired(target, now) {
		if err = s.expireTrialTx(ctx, tx, target); err != nil {
			return nil, err
		}
		if err = tx.Commit(); err != nil {
			return nil, err
		}
		s.invalidateTrialOwner(user)
		return nil, ErrGachaTrialUnavailable
	}
	if (!extend && (target.Status != "available" || target.KeyID != 0 || target.StartedAt != nil || target.UsedCost != 0)) || (extend && (target.Status != "active" || target.KeyID <= 0)) {
		return nil, gachaConflict("请选择未使用道具进行合并，或有效的已激活令牌进行续期")
	}
	if extend {
		if err = validateTrialKeyRow(ctx, tx, target); err != nil {
			return nil, err
		}
	}
	cfg, err := combineGachaTrial(target, sources)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	var expiry *time.Time
	if target.ExpiresAt != nil {
		value := target.ExpiresAt.Add(time.Duration(cfg.DurationSeconds-target.TrialConfig.DurationSeconds) * time.Second)
		expiry = &value
	}
	_, err = tx.ExecContext(ctx, `UPDATE gacha_inventory SET trial_config=$1,max_cost=$2,expires_at=$3,updated_at=clock_timestamp() WHERE id=$4`, string(raw), cfg.MaxCost, expiry, target.ID)
	if err != nil {
		return nil, err
	}
	for _, source := range sources {
		if _, err = tx.ExecContext(ctx, `UPDATE gacha_inventory SET status='consumed',merged_into=$1,updated_at=clock_timestamp() WHERE id=$2 AND status='available'`, target.ID, source.ID); err != nil {
			return nil, err
		}
	}
	if extend {
		var result sql.Result
		if result, err = tx.ExecContext(ctx, `UPDATE api_keys SET quota=$1,expires_at=$2,status='active',updated_at=clock_timestamp() WHERE id=$3 AND user_id=$4 AND deleted_at IS NULL`, cfg.MaxCost, expiry, target.KeyID, user); err != nil {
			return nil, err
		}
		if n, e := result.RowsAffected(); e != nil {
			return nil, e
		} else if n != 1 {
			return nil, ErrGachaTrialUnavailable
		}
	}
	target.TrialConfig = &cfg
	target.MaxCost = cfg.MaxCost
	target.RemainingCost = math.Max(0, cfg.MaxCost-target.UsedCost)
	target.ExpiresAt = expiry
	target.RemainingSeconds = cfg.DurationSeconds
	if expiry != nil {
		target.RemainingSeconds = max(0, int64(math.Ceil(expiry.Sub(now).Seconds())))
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	if extend {
		s.invalidateTrialOwner(user)
	}
	return target, nil
}

func (s *GachaService) invalidateTrialOwner(user int64) {
	if s.auth == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.auth.InvalidateAuthCacheByUserID(ctx, user)
}
