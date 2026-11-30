package service

import (
	"time"

	"github.com/shopspring/decimal"
)

// 排行榜与赛季等级的全部可调规则集中在这里。
//
// 口径（2026-10 按生产分布标定：付费用户 90 天充值 p50≈¥11、p90≈¥123、p99≈¥789）：
//   - 有效充值：payment_orders.order_type='balance'，状态 COMPLETED / PARTIALLY_REFUNDED，
//     金额 = amount - refund_amount，且不低于 LeaderboardMinValidRecharge。
//     卡密和管理员加款不计（无真实付款，且后续红包会按等级发放）。
//   - 有效邀请：被邀请人（user_affiliates.inviter_id）产生过至少一笔有效充值，
//     计入其首笔有效充值所在的时间段。
//   - 经验：每 ¥1 有效充值 1 经验（向下取整）+ 每个有效邀请 LeaderboardXPPerInvite 经验。
//   - 赛季：服务端时区的自然季度，赛季切换时经验自然归零（按时间窗口实时计算，无需轮转作业）。
const (
	LeaderboardXPPerYuan   = 1
	LeaderboardXPPerInvite = 50
	LeaderboardTopLimit    = 50
)

// LeaderboardMinValidRecharge 单笔有效充值下限（元）。
var LeaderboardMinValidRecharge = decimal.NewFromInt(10)

// LeaderboardLevel 是等级表中的一级。
type LeaderboardLevel struct {
	Level int    `json:"level"`
	Name  string `json:"name"`
	MinXP int64  `json:"min_xp"`
}

// LeaderboardLevels 按 MinXP 升序。第一级必须为 0。
var LeaderboardLevels = []LeaderboardLevel{
	{Level: 1, Name: "新手", MinXP: 0},
	{Level: 2, Name: "青铜", MinXP: 10},
	{Level: 3, Name: "白银", MinXP: 30},
	{Level: 4, Name: "黄金", MinXP: 60},
	{Level: 5, Name: "铂金", MinXP: 120},
	{Level: 6, Name: "钻石", MinXP: 250},
	{Level: 7, Name: "星耀", MinXP: 500},
	{Level: 8, Name: "王者", MinXP: 1000},
	{Level: 9, Name: "传奇", MinXP: 2000},
	{Level: 10, Name: "至尊", MinXP: 4000},
}

// LeaderboardXP 由有效充值金额与有效邀请数计算赛季经验。
func LeaderboardXP(validRecharge decimal.Decimal, validInvites int64) (rechargeXP, inviteXP int64) {
	if validRecharge.IsPositive() {
		rechargeXP = validRecharge.Mul(decimal.NewFromInt(LeaderboardXPPerYuan)).Floor().IntPart()
	}
	if validInvites > 0 {
		inviteXP = validInvites * LeaderboardXPPerInvite
	}
	return rechargeXP, inviteXP
}

// LeaderboardLevelFor 返回经验对应的等级以及下一级（已满级时 next 为 nil）。
func LeaderboardLevelFor(xp int64) (current LeaderboardLevel, next *LeaderboardLevel) {
	current = LeaderboardLevels[0]
	for i, lv := range LeaderboardLevels {
		if xp < lv.MinXP {
			n := LeaderboardLevels[i]
			return current, &n
		}
		current = lv
	}
	return current, nil
}

// LeaderboardPeriod 是排行榜的统计区间 [Start, End)。总榜 Start 为零值。
type LeaderboardPeriod struct {
	Kind  string    `json:"kind"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

const (
	LeaderboardPeriodWeek  = "week"
	LeaderboardPeriodMonth = "month"
	LeaderboardPeriodAll   = "all"
)

// ResolveLeaderboardPeriod 计算 now 所在（offset=0）或上一个（offset=1）周/月区间。
// 周从周一 00:00 开始。所有边界都按 loc 的本地日历计算后转回 UTC。
func ResolveLeaderboardPeriod(kind string, offset int, now time.Time, loc *time.Location) (LeaderboardPeriod, bool) {
	if offset < 0 || offset > 1 {
		return LeaderboardPeriod{}, false
	}
	local := now.In(loc)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	switch kind {
	case LeaderboardPeriodWeek:
		weekday := (int(day.Weekday()) + 6) % 7 // 周一 = 0
		start := day.AddDate(0, 0, -weekday-7*offset)
		return LeaderboardPeriod{Kind: kind, Start: start.UTC(), End: start.AddDate(0, 0, 7).UTC()}, true
	case LeaderboardPeriodMonth:
		start := time.Date(local.Year(), local.Month()-time.Month(offset), 1, 0, 0, 0, 0, loc)
		return LeaderboardPeriod{Kind: kind, Start: start.UTC(), End: start.AddDate(0, 1, 0).UTC()}, true
	case LeaderboardPeriodAll:
		if offset != 0 {
			return LeaderboardPeriod{}, false
		}
		return LeaderboardPeriod{Kind: kind, End: day.AddDate(0, 0, 1).UTC()}, true
	}
	return LeaderboardPeriod{}, false
}

// LeaderboardSeason 是一个自然季度赛季。
type LeaderboardSeason struct {
	Name  string    `json:"name"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// ResolveLeaderboardSeason 返回 now 所在的自然季度赛季（loc 本地日历）。
func ResolveLeaderboardSeason(now time.Time, loc *time.Location) LeaderboardSeason {
	local := now.In(loc)
	q := (int(local.Month()) - 1) / 3
	start := time.Date(local.Year(), time.Month(q*3+1), 1, 0, 0, 0, 0, loc)
	return LeaderboardSeason{
		Name:  start.Format("2006") + " S" + string(rune('1'+q)),
		Start: start.UTC(),
		End:   start.AddDate(0, 3, 0).UTC(),
	}
}
