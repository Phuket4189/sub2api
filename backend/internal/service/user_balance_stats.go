package service

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"time"

	appTimezone "github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/shopspring/decimal"
)

// 活跃用户余额统计：看清站内真实用户手里还有多少余额（平台对用户的负债）。
//
// 口径：
//   - 活跃 = 最近 ActiveDays 个自然日（服务端时区，含今天）内调用过 API，
//     以 usage_dashboard_daily_users 为准（由用量日志聚合，覆盖只用 API Key 的用户；
//     不使用 last_active_at——它只在网页登录时刷新）。
//   - 只统计 role='user'：管理员、超管、观察员都排除，他们的内部额度会把总数撑到失真。
//   - 已删除用户排除；禁用用户仍计入（余额依旧是负债），单独给出人数。
const (
	UserBalanceStatsActiveDays = 14
	userBalanceStatsCacheTTL   = time.Minute
)

// userBalanceStatsBands 余额分布区间（左闭右开，单位与 users.balance 相同）。
var userBalanceStatsBands = []struct {
	Label string
	Min   decimal.Decimal
	Max   *decimal.Decimal // nil = 无上限
}{
	{Label: "0", Min: decimal.Zero, Max: decPtr("0.01")},
	{Label: "0.01-1", Min: decimal.RequireFromString("0.01"), Max: decPtr("1")},
	{Label: "1-10", Min: decimal.NewFromInt(1), Max: decPtr("10")},
	{Label: "10-50", Min: decimal.NewFromInt(10), Max: decPtr("50")},
	{Label: "50-200", Min: decimal.NewFromInt(50), Max: decPtr("200")},
	{Label: "200+", Min: decimal.NewFromInt(200)},
}

func decPtr(s string) *decimal.Decimal {
	d := decimal.RequireFromString(s)
	return &d
}

// UserBalanceBand 是一个余额区间的人数与余额合计。
type UserBalanceBand struct {
	Label   string `json:"label"`
	Users   int64  `json:"users"`
	Balance string `json:"balance"`
}

// UserBalanceTopUser 是余额最高的活跃用户之一（管理员查看，邮箱不脱敏）。
type UserBalanceTopUser struct {
	UserID   int64  `json:"user_id"`
	Email    string `json:"email"`
	Username string `json:"username"`
	Balance  string `json:"balance"`
}

// UserBalanceStats 是统计结果。金额均为字符串，避免前端浮点误差。
type UserBalanceStats struct {
	ActiveDays    int                  `json:"active_days"`
	Since         string               `json:"since"` // 统计起始日期（含）
	ActiveUsers   int64                `json:"active_users"`
	PositiveUsers int64                `json:"positive_users"` // 余额 > 0 的人数
	DisabledUsers int64                `json:"disabled_users"`
	TotalBalance  string               `json:"total_balance"`
	FrozenBalance string               `json:"frozen_balance"`
	AvgBalance    string               `json:"avg_balance"`
	MedianBalance string               `json:"median_balance"`
	P90Balance    string               `json:"p90_balance"`
	MaxBalance    string               `json:"max_balance"`
	Top10Share    string               `json:"top10_share"` // 余额前 10 名占总余额百分比
	Bands         []UserBalanceBand    `json:"bands"`
	TopUsers      []UserBalanceTopUser `json:"top_users"`
	// 参考：全部非管理员用户（不限活跃）的余额合计
	AllUsersTotalBalance string    `json:"all_users_total_balance"`
	AllUsers             int64     `json:"all_users"`
	ComputedAt           time.Time `json:"computed_at"`
}

type UserBalanceStatsService struct {
	db  *sql.DB
	now func() time.Time
	loc func() *time.Location

	mu       sync.Mutex
	cached   *UserBalanceStats
	cachedAt time.Time
}

func NewUserBalanceStatsService(db *sql.DB) *UserBalanceStatsService {
	return &UserBalanceStatsService{db: db, now: time.Now, loc: appTimezone.Location}
}

// Stats 返回统计（进程内缓存 1 分钟；refresh=true 强制重算）。
func (s *UserBalanceStatsService) Stats(ctx context.Context, refresh bool) (*UserBalanceStats, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !refresh && s.cached != nil && s.now().Sub(s.cachedAt) < userBalanceStatsCacheTTL {
		return s.cached, nil
	}
	stats, err := s.compute(ctx)
	if err != nil {
		return nil, err
	}
	s.cached, s.cachedAt = stats, s.now()
	return stats, nil
}

// userBalanceStatsSince 返回统计起始日期：今天往前 ActiveDays-1 天（服务端时区）。
func userBalanceStatsSince(now time.Time, loc *time.Location) string {
	local := now.In(loc)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	return day.AddDate(0, 0, -(UserBalanceStatsActiveDays - 1)).Format("2006-01-02")
}

const userBalanceActiveCTE = `
	WITH active AS (
		SELECT u.id, u.email, u.username, u.status, u.balance, u.frozen_balance
		FROM users u
		WHERE u.deleted_at IS NULL
			AND u.role = 'user'
			AND EXISTS (
				SELECT 1 FROM usage_dashboard_daily_users d
				WHERE d.user_id = u.id AND d.bucket_date >= $1::date
			)
	)`

func (s *UserBalanceStatsService) compute(ctx context.Context) (*UserBalanceStats, error) {
	since := userBalanceStatsSince(s.now(), s.loc())
	out := &UserBalanceStats{ActiveDays: UserBalanceStatsActiveDays, Since: since, ComputedAt: s.now().UTC()}

	var total, frozen, avg, median, p90, max, top10 decimal.NullDecimal
	err := s.db.QueryRowContext(ctx, userBalanceActiveCTE+`
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE balance > 0),
			COUNT(*) FILTER (WHERE status <> 'active'),
			COALESCE(SUM(balance), 0),
			COALESCE(SUM(frozen_balance), 0),
			COALESCE(AVG(balance), 0),
			COALESCE(percentile_cont(0.5) WITHIN GROUP (ORDER BY balance), 0),
			COALESCE(percentile_cont(0.9) WITHIN GROUP (ORDER BY balance), 0),
			COALESCE(MAX(balance), 0),
			COALESCE((SELECT SUM(balance) FROM (SELECT balance FROM active ORDER BY balance DESC LIMIT 10) t), 0)
		FROM active`, since).Scan(
		&out.ActiveUsers, &out.PositiveUsers, &out.DisabledUsers,
		&total, &frozen, &avg, &median, &p90, &max, &top10)
	if err != nil {
		return nil, fmt.Errorf("统计活跃用户余额: %w", err)
	}
	out.TotalBalance = total.Decimal.StringFixed(2)
	out.FrozenBalance = frozen.Decimal.StringFixed(2)
	out.AvgBalance = avg.Decimal.StringFixed(2)
	out.MedianBalance = median.Decimal.StringFixed(2)
	out.P90Balance = p90.Decimal.StringFixed(2)
	out.MaxBalance = max.Decimal.StringFixed(2)
	out.Top10Share = "0.0"
	if total.Decimal.IsPositive() {
		out.Top10Share = top10.Decimal.Div(total.Decimal).Mul(decimal.NewFromInt(100)).StringFixed(1)
	}

	out.Bands = make([]UserBalanceBand, len(userBalanceStatsBands))
	for i, b := range userBalanceStatsBands {
		var users int64
		var sum decimal.NullDecimal
		var maxArg any
		if b.Max != nil {
			maxArg = b.Max.String()
		}
		if err := s.db.QueryRowContext(ctx, userBalanceActiveCTE+`
			SELECT COUNT(*), COALESCE(SUM(balance), 0) FROM active
			WHERE balance >= $2::numeric AND ($3::numeric IS NULL OR balance < $3::numeric)`,
			since, b.Min.String(), maxArg).Scan(&users, &sum); err != nil {
			return nil, fmt.Errorf("统计余额区间 %s: %w", b.Label, err)
		}
		out.Bands[i] = UserBalanceBand{Label: b.Label, Users: users, Balance: sum.Decimal.StringFixed(2)}
	}

	rows, err := s.db.QueryContext(ctx, userBalanceActiveCTE+`
		SELECT id, email, username, balance FROM active
		WHERE balance > 0 ORDER BY balance DESC, id ASC LIMIT 10`, since)
	if err != nil {
		return nil, fmt.Errorf("查询余额最高用户: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out.TopUsers = make([]UserBalanceTopUser, 0, 10)
	for rows.Next() {
		var u UserBalanceTopUser
		var bal decimal.Decimal
		if err := rows.Scan(&u.UserID, &u.Email, &u.Username, &bal); err != nil {
			return nil, err
		}
		u.Balance = bal.StringFixed(2)
		out.TopUsers = append(out.TopUsers, u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var allTotal decimal.NullDecimal
	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*), COALESCE(SUM(balance), 0) FROM users
		WHERE deleted_at IS NULL AND role = 'user'`).Scan(&out.AllUsers, &allTotal); err != nil {
		return nil, fmt.Errorf("统计全部用户余额: %w", err)
	}
	out.AllUsersTotalBalance = allTotal.Decimal.StringFixed(2)
	return out, nil
}
