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
	"math/big"
	"regexp"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/shopspring/decimal"
)

type GachaConfig struct {
	Enabled      bool      `json:"enabled"`
	PoolMode     string    `json:"pool_mode"`
	Title        string    `json:"title"`
	Description  string    `json:"description"`
	SpendPerDraw float64   `json:"spend_per_draw"`
	StartsAt     time.Time `json:"starts_at"`
	Revision     int64     `json:"revision"`
}
type GachaPrize struct {
	ID             int64             `json:"id"`
	Name           string            `json:"name"`
	Description    string            `json:"description"`
	Kind           string            `json:"kind"`
	Color          string            `json:"color"`
	Icon           string            `json:"icon"`
	Weight         int64             `json:"weight"`
	Stock          int64             `json:"stock"`
	Enabled        bool              `json:"enabled"`
	BalanceUnits   float64           `json:"balance_units"`
	Revision       int64             `json:"revision"`
	CodesRemaining int64             `json:"codes_remaining"`
	Available      bool              `json:"available"`
	Probability    float64           `json:"probability"`
	RemainingStock int64             `json:"remaining_stock"`
	PoolTickets    int64             `json:"pool_tickets"`
	TrialConfig    *GachaTrialConfig `json:"trial_config,omitempty"`
}
type GachaState struct {
	Config        GachaConfig  `json:"config"`
	TotalTickets  int64        `json:"total_tickets"`
	Spent         float64      `json:"spent"`
	Earned        int64        `json:"earned"`
	Used          int64        `json:"used"`
	Available     int64        `json:"available"`
	Remainder     float64      `json:"remainder"`
	NextDrawSpend float64      `json:"next_draw_spend"`
	Prizes        []GachaPrize `json:"prizes"`
}
type GachaDraw struct {
	ID           int64      `json:"id"`
	InventoryID  int64      `json:"inventory_id,omitempty"`
	UserID       int64      `json:"user_id"`
	PrizeID      int64      `json:"prize_id"`
	Prize        GachaPrize `json:"prize"`
	BalanceUnits float64    `json:"balance_units"`
	RewardCode   string     `json:"reward_code,omitempty"`
	Status       string     `json:"status"`
	Note         string     `json:"note"`
	CreatedAt    time.Time  `json:"created_at"`
	FulfilledAt  *time.Time `json:"fulfilled_at"`
	secret       string
}
type GachaDrawList struct {
	Items []GachaDraw `json:"items"`
	Total int64       `json:"total"`
}
type GachaAdminState struct {
	Config                    GachaConfig  `json:"config"`
	Prizes                    []GachaPrize `json:"prizes"`
	Participants              int64        `json:"participants"`
	DrawCount                 int64        `json:"draw_count"`
	Pending                   int64        `json:"pending"`
	TotalTickets              int64        `json:"total_tickets"`
	ExpectedBalancePerDraw    float64      `json:"expected_balance_per_draw"`
	RemainingBalanceLiability float64      `json:"remaining_balance_liability"`
	BalanceLiabilityFinite    bool         `json:"balance_liability_finite"`
}
type GachaService struct {
	retired           bool // The application provider retires issuance and trial access; historical records remain readable internally.
	operatingSettings *SettingService
	db                *sql.DB
	encryptor         SecretEncryptor
	billing           *BillingCacheService
	auth              APIKeyAuthCacheInvalidator
	roll              func(int64) (int64, error)
}

func NewGachaService(db *sql.DB, encryptor SecretEncryptor, billing *BillingCacheService, auth APIKeyAuthCacheInvalidator) *GachaService {
	return &GachaService{db: db, encryptor: encryptor, billing: billing, auth: auth, roll: func(max int64) (int64, error) {
		v, e := rand.Int(rand.Reader, big.NewInt(max))
		if e != nil {
			return 0, e
		}
		return v.Int64(), nil
	}}
}
func gachaBad(s string) error      { return infraerrors.BadRequest("INVALID_GACHA", s) }
func gachaConflict(s string) error { return infraerrors.Conflict("GACHA_CONFLICT", s) }

type gachaQuery interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readGachaConfig(ctx context.Context, q gachaQuery, lock bool) (GachaConfig, error) {
	var c GachaConfig
	sqlText := `SELECT enabled,title,description,spend_per_draw,starts_at,revision,pool_mode FROM gacha_config WHERE id=TRUE`
	if lock {
		sqlText += ` FOR SHARE`
	}
	e := q.QueryRowContext(ctx, sqlText).Scan(&c.Enabled, &c.Title, &c.Description, &c.SpendPerDraw, &c.StartsAt, &c.Revision, &c.PoolMode)
	return c, e
}
func readGachaPrizes(ctx context.Context, q gachaQuery, lock bool, poolMode ...string) ([]GachaPrize, error) {
	if lock {
		rows, e := q.QueryContext(ctx, `SELECT id FROM gacha_prizes ORDER BY id FOR UPDATE`)
		if e != nil {
			return nil, e
		}
		for rows.Next() {
			var id int64
			if e = rows.Scan(&id); e != nil {
				rows.Close()
				return nil, e
			}
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return nil, e
		}
		// A fresh statement after acquiring stock locks sees codes consumed by a prior draw.
		return readGachaPrizes(ctx, q, false, poolMode...)
	}
	query := `SELECT p.id,p.name,p.description,p.kind,p.color,p.icon,p.weight,p.stock,p.enabled,p.balance_units,p.revision,p.trial_config,
 (SELECT COUNT(*) FROM gacha_codes c WHERE c.prize_id=p.id AND c.draw_id IS NULL) FROM gacha_prizes p ORDER BY p.id`
	if lock {
		query += ` FOR UPDATE OF p`
	}
	rows, e := q.QueryContext(ctx, query)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []GachaPrize{}
	for rows.Next() {
		var p GachaPrize
		var trialRaw []byte
		if e = rows.Scan(&p.ID, &p.Name, &p.Description, &p.Kind, &p.Color, &p.Icon, &p.Weight, &p.Stock, &p.Enabled, &p.BalanceUnits, &p.Revision, &trialRaw, &p.CodesRemaining); e != nil {
			return nil, e
		}
		if len(trialRaw) > 0 && string(trialRaw) != "null" {
			if e = json.Unmarshal(trialRaw, &p.TrialConfig); e != nil {
				return nil, e
			}
		}
		out = append(out, p)
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	setGachaProbabilities(out, poolMode...)
	return out, nil
}

const (
	GachaPoolWeight   = "weight"
	GachaPoolQuantity = "quantity"
)

func gachaMode(poolMode []string) string {
	if len(poolMode) > 0 && poolMode[0] == GachaPoolQuantity {
		return GachaPoolQuantity
	}
	return GachaPoolWeight
}
func setGachaProbabilities(prizes []GachaPrize, poolMode ...string) int64 {
	mode := gachaMode(poolMode)
	var total int64
	for i := range prizes {
		p := &prizes[i]
		p.RemainingStock = p.Stock
		if p.Kind == "code" && (p.Stock < 0 || p.CodesRemaining < p.Stock) {
			p.RemainingStock = max(p.CodesRemaining, 0)
		}
		p.Available = p.Enabled && p.Stock != 0 && p.RemainingStock != 0 && p.Weight > 0 && (p.Kind != "trial_key" || p.TrialConfig != nil)
		p.Probability = 0
		p.PoolTickets = 0
		if mode == GachaPoolQuantity && p.Stock < 0 {
			p.Available = false
		}
		if !p.Available {
			continue
		}
		p.PoolTickets = p.Weight
		if mode == GachaPoolQuantity {
			p.PoolTickets = p.RemainingStock
		}
		if p.PoolTickets < 1 || p.PoolTickets > math.MaxInt64-total {
			for j := range prizes {
				prizes[j].Available = false
				prizes[j].PoolTickets = 0
				prizes[j].Probability = 0
			}
			return 0
		}
		total += p.PoolTickets
	}
	if total > 0 {
		for i := range prizes {
			if prizes[i].Available {
				prizes[i].Probability = float64(prizes[i].PoolTickets) / float64(total) * 100
			}
		}
	}
	return total
}
func validateGachaQuantityPool(prizes []GachaPrize) error {
	for _, p := range prizes {
		if p.Enabled && p.Stock < 0 {
			return gachaBad("数量奖池中的每个启用奖品都必须设置有限库存，包括谢谢参与和兑换码奖品")
		}
	}
	return nil
}
func setGachaPoolMetrics(out *GachaAdminState) {
	out.TotalTickets = setGachaProbabilities(out.Prizes, out.Config.PoolMode)
	out.BalanceLiabilityFinite = true
	out.ExpectedBalancePerDraw = 0
	weighted, liability := decimal.Zero, decimal.Zero
	for _, p := range out.Prizes {
		if !p.Enabled || p.Kind != "balance" {
			continue
		}
		amount := decimal.NewFromFloat(p.BalanceUnits)
		if p.Stock < 0 {
			out.BalanceLiabilityFinite = false
		} else {
			liability = liability.Add(amount.Mul(decimal.NewFromInt(p.Stock)))
		}
		weighted = weighted.Add(amount.Mul(decimal.NewFromInt(p.PoolTickets)))
	}
	out.RemainingBalanceLiability = liability.InexactFloat64()
	if out.TotalTickets > 0 {
		out.ExpectedBalancePerDraw = weighted.Div(decimal.NewFromInt(out.TotalTickets)).InexactFloat64()
	}
}
func gachaEntitlement(spent decimal.Decimal, used int64) (earned, available int64, remainder decimal.Decimal) {
	threshold := decimal.NewFromInt(20)
	earned = spent.Div(threshold).Floor().IntPart()
	available = earned - used
	if available < 0 {
		available = 0
	}
	remainder = spent.Mod(threshold)
	return
}
func readGachaSpend(ctx context.Context, q gachaQuery, user int64) (decimal.Decimal, error) {
	var raw string
	e := q.QueryRowContext(ctx, `SELECT COALESCE(SUM(credited_cny),0)::text FROM gacha_spend_ledger WHERE user_id=$1`, user).Scan(&raw)
	if e != nil {
		return decimal.Zero, e
	}
	return decimal.NewFromString(raw)
}
func (s *GachaService) State(ctx context.Context, user int64) (*GachaState, error) {
	out := &GachaState{}
	var e error
	// One consistent snapshot: an intervening draw must not mix new used with old spent.
	tx, e := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	out.Config, e = readGachaConfig(ctx, tx, false)
	if e != nil {
		return nil, e
	}
	out.Prizes, e = readGachaPrizes(ctx, tx, false, out.Config.PoolMode)
	if e != nil {
		return nil, e
	}
	public := []GachaPrize{}
	for _, prize := range out.Prizes {
		if prize.Enabled {
			public = append(public, prize)
		}
	}
	out.Prizes = public
	out.TotalTickets = setGachaProbabilities(out.Prizes, out.Config.PoolMode)
	spent, e := readGachaSpend(ctx, tx, user)
	if e != nil {
		return nil, e
	}
	e = tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT draws_used FROM gacha_accounts WHERE user_id=$1),0)`, user).Scan(&out.Used)
	if e != nil {
		return nil, e
	}
	earned, available, remainder := gachaEntitlement(spent, out.Used)
	out.Spent = spent.InexactFloat64()
	out.Earned = earned
	out.Available = available
	out.Remainder = remainder.InexactFloat64()
	nextEarned := earned
	if out.Used > nextEarned {
		nextEarned = out.Used
	}
	out.NextDrawSpend = decimal.NewFromInt(nextEarned + 1).Mul(decimal.NewFromInt(20)).Sub(spent).InexactFloat64()
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	return out, nil
}
func (s *GachaService) AdminState(ctx context.Context) (*GachaAdminState, error) {
	out := &GachaAdminState{}
	tx, e := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	out.Config, e = readGachaConfig(ctx, tx, false)
	if e != nil {
		return nil, e
	}
	out.Prizes, e = readGachaPrizes(ctx, tx, false, out.Config.PoolMode)
	if e != nil {
		return nil, e
	}
	e = tx.QueryRowContext(ctx, `SELECT (SELECT COUNT(DISTINCT user_id) FROM gacha_spend_ledger),(SELECT COUNT(*) FROM gacha_draws),(SELECT COUNT(*) FROM gacha_draws WHERE status='pending')`).Scan(&out.Participants, &out.DrawCount, &out.Pending)
	if e != nil {
		return nil, e
	}
	setGachaPoolMetrics(out)
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	return out, nil
}
func (s *GachaService) SaveConfig(ctx context.Context, in GachaConfig) (*GachaAdminState, error) {
	in.Title = strings.TrimSpace(in.Title)
	in.Description = strings.TrimSpace(in.Description)
	if in.PoolMode != "" && in.PoolMode != GachaPoolWeight && in.PoolMode != GachaPoolQuantity {
		return nil, gachaBad("奖池模式不正确")
	}
	if in.Title == "" || len([]rune(in.Title)) > 80 || len([]rune(in.Description)) > 600 || in.Revision < 1 {
		return nil, gachaBad("请填写有效的活动名称和说明")
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	var revision int64
	var currentMode string
	if e = tx.QueryRowContext(ctx, `SELECT revision,pool_mode FROM gacha_config WHERE id=TRUE FOR UPDATE`).Scan(&revision, &currentMode); e != nil {
		return nil, e
	}
	if revision != in.Revision {
		return nil, gachaConflict("活动配置已更新，请刷新后重试")
	}
	if in.PoolMode == "" {
		in.PoolMode = currentMode
	}
	if in.Enabled || in.PoolMode == GachaPoolQuantity {
		prizes, e := readGachaPrizes(ctx, tx, false, in.PoolMode)
		if e != nil {
			return nil, e
		}
		if in.PoolMode == GachaPoolQuantity {
			if e = validateGachaQuantityPool(prizes); e != nil {
				return nil, e
			}
		}
		ready := false
		for _, p := range prizes {
			ready = ready || p.Available
		}
		if in.Enabled && !ready {
			return nil, gachaBad("请先配置至少一个可发放的奖品，再开启抽奖")
		}
	}
	_, e = tx.ExecContext(ctx, `UPDATE gacha_config SET enabled=$1,title=$2,description=$3,pool_mode=$4,revision=revision+1,updated_at=NOW() WHERE id=TRUE`, in.Enabled, in.Title, in.Description, in.PoolMode)
	if e != nil {
		return nil, e
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	return s.AdminState(ctx)
}

var gachaColor = regexp.MustCompile(`^#[a-fA-F0-9]{6}$`)
var gachaRequestKey = regexp.MustCompile(`^[a-zA-Z0-9_-]{16,80}$`)

func validateGachaPrize(p GachaPrize) error {
	if strings.TrimSpace(p.Name) == "" || len([]rune(p.Name)) > 100 || len([]rune(p.Description)) > 1000 || p.ID < 0 || p.Weight < 1 || p.Weight > 1000000 || p.Stock < -1 || p.Stock > 100000000 || !gachaColor.MatchString(p.Color) {
		return gachaBad("奖品名称、概率权重、颜色或库存不正确")
	}
	if p.Icon != "gift" && p.Icon != "coin" && p.Icon != "ticket" && p.Icon != "star" && p.Icon != "heart" {
		return gachaBad("奖品图标不正确")
	}
	if p.Kind != "balance" && p.Kind != "code" && p.Kind != "item" && p.Kind != "none" && p.Kind != "trial_key" {
		return gachaBad("奖品类型不正确")
	}
	if p.Kind == "trial_key" && p.TrialConfig == nil {
		return gachaBad("试用令牌奖品必须设置试用配置")
	}
	if math.IsNaN(p.BalanceUnits) || math.IsInf(p.BalanceUnits, 0) || p.BalanceUnits < 0 || p.BalanceUnits > 1000000 || (p.Kind == "balance" && p.BalanceUnits < 0.00000001) {
		return gachaBad("余额奖品须设置有效到账额度")
	}
	return nil
}
func (s *GachaService) SavePrize(ctx context.Context, p GachaPrize) (*GachaAdminState, error) {
	p.Name = strings.TrimSpace(p.Name)
	p.Description = strings.TrimSpace(p.Description)
	if e := validateGachaPrize(p); e != nil {
		return nil, e
	}
	if p.Kind != "balance" {
		p.BalanceUnits = 0
	}
	if p.Kind != "trial_key" {
		p.TrialConfig = nil
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	cfg, e := readGachaConfig(ctx, tx, true)
	if e != nil {
		return nil, e
	}
	if cfg.PoolMode == GachaPoolQuantity && p.Stock < 0 {
		return nil, gachaBad("数量奖池的奖品库存必须为有限数量")
	}
	var trialJSON any
	if p.Kind == "trial_key" {
		validated, err := s.ValidateGachaTrialConfig(ctx, tx, *p.TrialConfig)
		if err != nil {
			return nil, err
		}
		p.TrialConfig = &validated
		raw, err := json.Marshal(p.TrialConfig)
		if err != nil {
			return nil, err
		}
		trialJSON = string(raw)
	}
	if p.ID == 0 {
		_, e = tx.ExecContext(ctx, `INSERT INTO gacha_prizes(name,description,kind,color,icon,weight,stock,enabled,balance_units,trial_config) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10::jsonb)`, p.Name, p.Description, p.Kind, p.Color, p.Icon, p.Weight, p.Stock, p.Enabled, QuantizeUsageBillingAmount(p.BalanceUnits), trialJSON)
	} else {
		var kind string
		var rev int64
		if e = tx.QueryRowContext(ctx, `SELECT kind,revision FROM gacha_prizes WHERE id=$1 FOR UPDATE`, p.ID).Scan(&kind, &rev); errors.Is(e, sql.ErrNoRows) {
			return nil, gachaBad("奖品不存在")
		} else if e != nil {
			return nil, e
		}
		if rev != p.Revision {
			return nil, gachaConflict("奖品库存或配置已变化，请刷新后重试")
		}
		if kind != p.Kind {
			return nil, gachaBad("已创建奖品不能更换类型，请停用后新增奖品")
		}
		_, e = tx.ExecContext(ctx, `UPDATE gacha_prizes SET name=$1,description=$2,color=$3,icon=$4,weight=$5,stock=$6,enabled=$7,balance_units=$8,trial_config=$9::jsonb,revision=revision+1,updated_at=NOW() WHERE id=$10`, p.Name, p.Description, p.Color, p.Icon, p.Weight, p.Stock, p.Enabled, QuantizeUsageBillingAmount(p.BalanceUnits), trialJSON, p.ID)
	}
	if e != nil {
		return nil, e
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	return s.AdminState(ctx)
}
func (s *GachaService) ImportCodes(ctx context.Context, prize int64, codes []string) (int, error) {
	if len(codes) < 1 || len(codes) > 500 {
		return 0, gachaBad("每次请导入 1–500 个兑换码")
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return 0, e
	}
	defer tx.Rollback()
	if _, e = readGachaConfig(ctx, tx, true); e != nil {
		return 0, e
	}
	var kind string
	if e = tx.QueryRowContext(ctx, `SELECT kind FROM gacha_prizes WHERE id=$1 FOR UPDATE`, prize).Scan(&kind); e != nil {
		return 0, gachaBad("奖品不存在")
	}
	if kind != "code" {
		return 0, gachaBad("只能向兑换码奖品导入兑换码")
	}
	added := 0
	for _, code := range codes {
		code = strings.TrimSpace(code)
		if code == "" || len(code) > 2000 {
			return 0, gachaBad("兑换码不能为空且不能超过 2000 字节")
		}
		secret, e := s.encryptor.Encrypt(code)
		if e != nil {
			return 0, e
		}
		hash := sha256.Sum256([]byte(code))
		result, e := tx.ExecContext(ctx, `INSERT INTO gacha_codes(prize_id,secret,code_hash) VALUES($1,$2,$3) ON CONFLICT(code_hash) DO NOTHING`, prize, secret, hex.EncodeToString(hash[:]))
		if e != nil {
			return 0, e
		}
		n, _ := result.RowsAffected()
		added += int(n)
	}
	if _, e = tx.ExecContext(ctx, `UPDATE gacha_prizes SET revision=revision+1,updated_at=NOW() WHERE id=$1`, prize); e != nil {
		return 0, e
	}
	if e = tx.Commit(); e != nil {
		return 0, e
	}
	return added, nil
}

const gachaDrawColumns = `id,user_id,prize_id,prize_snapshot,balance_units,reward_secret,status,note,created_at,fulfilled_at,COALESCE((SELECT i.id FROM gacha_inventory i WHERE i.draw_id=gacha_draws.id AND i.user_id=gacha_draws.user_id),0)`

type gachaScanner interface{ Scan(...any) error }

func scanGachaDraw(row gachaScanner) (GachaDraw, error) {
	var d GachaDraw
	var raw []byte
	e := row.Scan(&d.ID, &d.UserID, &d.PrizeID, &raw, &d.BalanceUnits, &d.secret, &d.Status, &d.Note, &d.CreatedAt, &d.FulfilledAt, &d.InventoryID)
	if e != nil {
		return d, e
	}
	e = json.Unmarshal(raw, &d.Prize)
	return d, e
}
func (s *GachaService) reveal(d *GachaDraw) error {
	if d.secret != "" {
		code, e := s.encryptor.Decrypt(d.secret)
		if e != nil {
			return e
		}
		d.RewardCode = code
	}
	return nil
}
func (s *GachaService) Draw(ctx context.Context, user int64, key string) (*GachaDraw, error) {
	if !gachaRequestKey.MatchString(key) {
		return nil, gachaBad("抽奖请求编号无效，请刷新页面后重试")
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	cfg, e := readGachaConfig(ctx, tx, true)
	if e != nil {
		return nil, e
	}
	// Balance and draw credits share this owner lock. Duplicate requests are replayed before checking the pool.
	var owner int64
	if e = tx.QueryRowContext(ctx, `SELECT id FROM users WHERE id=$1 AND deleted_at IS NULL AND status='active' FOR UPDATE`, user).Scan(&owner); e != nil {
		return nil, gachaBad("账号暂不可参与抽奖")
	}
	existing, e := scanGachaDraw(tx.QueryRowContext(ctx, `SELECT `+gachaDrawColumns+` FROM gacha_draws WHERE user_id=$1 AND request_key=$2`, user, key))
	if e == nil {
		if e = s.reveal(&existing); e != nil {
			return nil, e
		}
		_ = tx.Rollback()
		s.invalidateGachaBalance(user, existing.BalanceUnits)
		return &existing, nil
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return nil, e
	}
	if !cfg.Enabled || time.Now().Before(cfg.StartsAt) {
		return nil, gachaBad("扭蛋机尚未开放，请稍后再来")
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO gacha_accounts(user_id) VALUES($1) ON CONFLICT DO NOTHING`, user); e != nil {
		return nil, e
	}
	var used int64
	if e = tx.QueryRowContext(ctx, `SELECT draws_used FROM gacha_accounts WHERE user_id=$1 FOR UPDATE`, user).Scan(&used); e != nil {
		return nil, e
	}
	spent, e := readGachaSpend(ctx, tx, user)
	if e != nil {
		return nil, e
	}
	_, available, _ := gachaEntitlement(spent, used)
	if available < 1 {
		return nil, gachaBad("抽奖机会不足，再消费一些就能扭一次")
	}
	prizes, e := readGachaPrizes(ctx, tx, true, cfg.PoolMode)
	if e != nil {
		return nil, e
	}
	total := setGachaProbabilities(prizes, cfg.PoolMode)
	if total == 0 {
		return nil, gachaBad("奖品暂时领完了，你的抽奖机会会保留")
	}
	ticket, e := s.roll(total)
	if e != nil {
		return nil, e
	}
	if ticket < 0 || ticket >= total {
		return nil, errors.New("invalid gacha random result")
	}
	var winner GachaPrize
	for _, p := range prizes {
		if !p.Available {
			continue
		}
		if ticket < p.PoolTickets {
			winner = p
			break
		}
		ticket -= p.PoolTickets
	}
	if winner.Kind == "trial_key" {
		validated, err := s.ValidateGachaTrialConfig(ctx, tx, *winner.TrialConfig)
		if err != nil {
			return nil, err
		}
		winner.TrialConfig = &validated
	}
	status := "delivered"
	if winner.Kind == "item" {
		status = "pending"
	}
	if winner.Kind == "none" {
		status = "none"
	}
	secret := ""
	var codeID int64
	if winner.Kind == "code" {
		if e = tx.QueryRowContext(ctx, `SELECT id,secret FROM gacha_codes WHERE prize_id=$1 AND draw_id IS NULL ORDER BY id LIMIT 1 FOR UPDATE`, winner.ID).Scan(&codeID, &secret); e != nil {
			return nil, e
		}
		if _, e = s.encryptor.Decrypt(secret); e != nil {
			return nil, e
		}
	}
	snapshot, e := json.Marshal(winner)
	if e != nil {
		return nil, e
	}
	out, e := scanGachaDraw(tx.QueryRowContext(ctx, `INSERT INTO gacha_draws(user_id,request_key,prize_id,prize_snapshot,balance_units,reward_secret,status,fulfilled_at) VALUES($1,$2,$3,$4,$5,$6,$7::varchar,CASE WHEN $7::varchar='delivered' THEN NOW() ELSE NULL END) RETURNING `+gachaDrawColumns, user, key, winner.ID, string(snapshot), winner.BalanceUnits, secret, status))
	if e != nil {
		return nil, e
	}
	if winner.Kind == "trial_key" || winner.Kind == "item" || winner.Kind == "code" {
		item, err := s.AddGachaInventory(ctx, tx, &out)
		if err != nil {
			return nil, err
		}
		out.InventoryID = item.ID
	}
	if codeID > 0 {
		if _, e = tx.ExecContext(ctx, `UPDATE gacha_codes SET draw_id=$1 WHERE id=$2 AND draw_id IS NULL`, out.ID, codeID); e != nil {
			return nil, e
		}
	}
	if winner.Stock > 0 || winner.Kind == "code" {
		if _, e = tx.ExecContext(ctx, `UPDATE gacha_prizes SET stock=CASE WHEN stock>0 THEN stock-1 ELSE stock END,revision=revision+1,updated_at=NOW() WHERE id=$1`, winner.ID); e != nil {
			return nil, e
		}
	}
	if winner.Kind == "balance" {
		if _, e = tx.ExecContext(ctx, `UPDATE users SET balance=balance+$1,updated_at=NOW() WHERE id=$2 AND deleted_at IS NULL`, winner.BalanceUnits, user); e != nil {
			return nil, e
		}
	}
	if _, e = tx.ExecContext(ctx, `UPDATE gacha_accounts SET draws_used=draws_used+1,updated_at=NOW() WHERE user_id=$1`, user); e != nil {
		return nil, e
	}
	if e = s.reveal(&out); e != nil {
		return nil, e
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	s.invalidateGachaBalance(user, out.BalanceUnits)
	return &out, nil
}
func (s *GachaService) invalidateGachaBalance(user int64, amount float64) {
	if amount <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if s.auth != nil {
		s.auth.InvalidateAuthCacheByUserID(ctx, user)
	}
	if s.billing != nil {
		_ = s.billing.InvalidateUserBalance(ctx, user)
	}
}
func (s *GachaService) History(ctx context.Context, user int64, admin bool, limit, offset int) (*GachaDrawList, error) {
	limit = min(max(limit, 1), 100)
	offset = min(max(offset, 0), 1000000)
	out := &GachaDrawList{Items: []GachaDraw{}}
	query := ` FROM gacha_draws WHERE ($1::bigint=0 OR user_id=$1)`
	if !admin && user <= 0 {
		return nil, gachaBad("用户编号无效")
	}
	if e := s.db.QueryRowContext(ctx, `SELECT COUNT(*)`+query, user).Scan(&out.Total); e != nil {
		return nil, e
	}
	rows, e := s.db.QueryContext(ctx, `SELECT `+gachaDrawColumns+query+` ORDER BY id DESC LIMIT $2 OFFSET $3`, user, limit, offset)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		d, e := scanGachaDraw(rows)
		if e != nil {
			return nil, e
		}
		if !admin {
			if e = s.reveal(&d); e != nil {
				return nil, e
			}
		}
		out.Items = append(out.Items, d)
	}
	return out, rows.Err()
}
func (s *GachaService) Fulfill(ctx context.Context, actor, id int64, note string) error {
	note = strings.TrimSpace(note)
	if id <= 0 || len([]rune(note)) > 1000 {
		return gachaBad("请填写有效的发放说明")
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	result, e := tx.ExecContext(ctx, `UPDATE gacha_draws SET status='delivered',note=$1,fulfilled_by=$2,fulfilled_at=NOW() WHERE id=$3 AND status='pending'`, note, actor, id)
	if e != nil {
		return e
	}
	n, e := result.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return gachaConflict("记录不存在或已发放，请刷新后确认")
	}
	if _, e = tx.ExecContext(ctx, `UPDATE gacha_inventory SET status='consumed',updated_at=NOW() WHERE draw_id=$1 AND kind='item' AND status='available'`, id); e != nil {
		return e
	}
	return tx.Commit()
}
