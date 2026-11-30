package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	appTimezone "github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	gocache "github.com/patrickmn/go-cache"
	"github.com/shopspring/decimal"
	"golang.org/x/sync/singleflight"
)

// 目前只开放邀请榜；Token 用量榜与消费榜已下线（见提交 43a2245ee）。
const (
	LeaderboardBoardInvites = "invites"

	leaderboardCacheTTL = time.Minute
)

var ErrLeaderboardInvalidQuery = infraerrors.BadRequest("LEADERBOARD_INVALID_QUERY", "invalid leaderboard board or period")

// LeaderboardScore 是仓储返回的一行原始得分（有效邀请数）。
type LeaderboardScore struct {
	UserID   int64
	Username string
	Email    string
	Value    decimal.Decimal
}

// LeaderboardXPInput 是计算赛季经验所需的原始数据。
type LeaderboardXPInput struct {
	ValidRecharge decimal.Decimal
	ValidInvites  int64
}

// LeaderboardRepository 读取排行榜得分与赛季经验输入。
// 所有查询都排除已删除、非 active 以及非普通用户（管理员/观察员）。
// 区间为 [from, to)；from 为零值表示不设下界。
type LeaderboardRepository interface {
	// Top 返回得分 > 0 的前 limit 名，按得分降序、user_id 升序。
	Top(ctx context.Context, board string, from, to time.Time, limit int) ([]LeaderboardScore, error)
	// Rank 返回用户的得分与名次（得分为 0 或不可上榜时 rank=0）。
	Rank(ctx context.Context, board string, userID int64, from, to time.Time) (rank int64, value decimal.Decimal, err error)
	// XPInputs 批量返回用户在区间内的有效充值金额与有效邀请数；缺失的用户视为 0。
	XPInputs(ctx context.Context, userIDs []int64, from, to time.Time) (map[int64]LeaderboardXPInput, error)
}

type leaderboardSettings interface {
	IsLeaderboardEnabled(ctx context.Context) bool
}

// LeaderboardEntry 是榜单上的一行。
type LeaderboardEntry struct {
	Rank      int64  `json:"rank"`
	UserID    int64  `json:"-"`
	Name      string `json:"name"`
	Value     string `json:"value"`
	Level     int    `json:"level"`
	LevelName string `json:"level_name"`
	IsSelf    bool   `json:"is_self"`
}

// LeaderboardView 是一个榜单在一个区间内的结果。
type LeaderboardView struct {
	Enabled bool               `json:"enabled"`
	Board   string             `json:"board"`
	Period  LeaderboardPeriod  `json:"period"`
	Entries []LeaderboardEntry `json:"entries"`
	// Me 为当前用户在本榜的名次；未上榜时 rank=0。
	Me *LeaderboardEntry `json:"me,omitempty"`
}

// LeaderboardSeasonView 是当前用户的赛季等级卡片。
type LeaderboardSeasonView struct {
	Enabled       bool               `json:"enabled"`
	Season        LeaderboardSeason  `json:"season"`
	XP            int64              `json:"xp"`
	RechargeXP    int64              `json:"recharge_xp"`
	InviteXP      int64              `json:"invite_xp"`
	ValidRecharge string             `json:"valid_recharge"`
	ValidInvites  int64              `json:"valid_invites"`
	Level         LeaderboardLevel   `json:"level"`
	NextLevel     *LeaderboardLevel  `json:"next_level"`
	Levels        []LeaderboardLevel `json:"levels"`
	Rules         LeaderboardRules   `json:"rules"`
}

// LeaderboardRules 让前端的规则说明与后端口径保持一致。
type LeaderboardRules struct {
	XPPerYuan        int    `json:"xp_per_yuan"`
	XPPerInvite      int    `json:"xp_per_invite"`
	MinValidRecharge string `json:"min_valid_recharge"`
	TopLimit         int    `json:"top_limit"`
}

type LeaderboardService struct {
	repo     LeaderboardRepository
	settings leaderboardSettings
	now      func() time.Time
	loc      func() *time.Location

	cache *gocache.Cache
	group singleflight.Group
}

func NewLeaderboardService(repo LeaderboardRepository, settingService *SettingService) *LeaderboardService {
	return &LeaderboardService{
		repo:     repo,
		settings: settingService,
		now:      time.Now,
		loc:      appTimezone.Location,
		cache:    gocache.New(leaderboardCacheTTL, 5*time.Minute),
	}
}

func validLeaderboardBoard(board string) bool {
	return board == LeaderboardBoardInvites
}

type leaderboardTop struct {
	period  LeaderboardPeriod
	entries []LeaderboardEntry
}

// Board 返回指定榜单。前 N 名按 (board, period, offset) 缓存 1 分钟；“我的名次”每次实时查询。
func (s *LeaderboardService) Board(ctx context.Context, board, periodKind string, offset int, userID int64) (*LeaderboardView, error) {
	if !validLeaderboardBoard(board) {
		return nil, ErrLeaderboardInvalidQuery
	}
	period, ok := ResolveLeaderboardPeriod(periodKind, offset, s.now(), s.loc())
	if !ok {
		return nil, ErrLeaderboardInvalidQuery
	}
	if !s.settings.IsLeaderboardEnabled(ctx) {
		return &LeaderboardView{Enabled: false, Board: board, Period: period, Entries: []LeaderboardEntry{}}, nil
	}

	key := fmt.Sprintf("%s|%s|%d|%d", board, period.Kind, period.Start.Unix(), period.End.Unix())
	top, err := s.cachedTop(ctx, key, board, period)
	if err != nil {
		return nil, err
	}

	view := &LeaderboardView{Enabled: true, Board: board, Period: period, Entries: make([]LeaderboardEntry, len(top.entries))}
	copy(view.Entries, top.entries)
	for i := range view.Entries {
		if view.Entries[i].UserID == userID {
			view.Entries[i].IsSelf = true
			me := view.Entries[i]
			view.Me = &me
		}
	}
	if view.Me == nil && userID > 0 {
		rank, value, err := s.repo.Rank(ctx, board, userID, period.From(), period.End)
		if err != nil {
			return nil, err
		}
		me := LeaderboardEntry{Rank: rank, Value: formatLeaderboardValue(board, value), IsSelf: true}
		if err := s.decorateLevels(ctx, []*LeaderboardEntry{&me}, []int64{userID}); err != nil {
			return nil, err
		}
		view.Me = &me
	}
	return view, nil
}

func (s *LeaderboardService) cachedTop(ctx context.Context, key, board string, period LeaderboardPeriod) (*leaderboardTop, error) {
	if v, ok := s.cache.Get(key); ok {
		return v.(*leaderboardTop), nil
	}
	v, err, _ := s.group.Do(key, func() (any, error) {
		scores, err := s.repo.Top(ctx, board, period.From(), period.End, LeaderboardTopLimit)
		if err != nil {
			return nil, err
		}
		entries := make([]LeaderboardEntry, len(scores))
		ptrs := make([]*LeaderboardEntry, len(scores))
		ids := make([]int64, len(scores))
		for i, sc := range scores {
			entries[i] = LeaderboardEntry{
				Rank:   int64(i + 1),
				UserID: sc.UserID,
				Name:   leaderboardDisplayName(sc.Username, sc.Email),
				Value:  formatLeaderboardValue(board, sc.Value),
			}
			ptrs[i] = &entries[i]
			ids[i] = sc.UserID
		}
		if err := s.decorateLevels(ctx, ptrs, ids); err != nil {
			return nil, err
		}
		top := &leaderboardTop{period: period, entries: entries}
		s.cache.Set(key, top, gocache.DefaultExpiration)
		return top, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*leaderboardTop), nil
}

// decorateLevels 填入每行用户的当前赛季等级。
func (s *LeaderboardService) decorateLevels(ctx context.Context, entries []*LeaderboardEntry, userIDs []int64) error {
	if len(userIDs) == 0 {
		return nil
	}
	season := ResolveLeaderboardSeason(s.now(), s.loc())
	inputs, err := s.repo.XPInputs(ctx, userIDs, season.Start, season.End)
	if err != nil {
		return err
	}
	for i, id := range userIDs {
		in := inputs[id]
		r, inv := LeaderboardXP(in.ValidRecharge, in.ValidInvites)
		lv, _ := LeaderboardLevelFor(r + inv)
		entries[i].Level = lv.Level
		entries[i].LevelName = lv.Name
	}
	return nil
}

// Season 返回当前用户的赛季等级卡片。
func (s *LeaderboardService) Season(ctx context.Context, userID int64) (*LeaderboardSeasonView, error) {
	season := ResolveLeaderboardSeason(s.now(), s.loc())
	view := &LeaderboardSeasonView{
		Season: season,
		Levels: LeaderboardLevels,
		Rules: LeaderboardRules{
			XPPerYuan:        LeaderboardXPPerYuan,
			XPPerInvite:      LeaderboardXPPerInvite,
			MinValidRecharge: LeaderboardMinValidRecharge.StringFixed(2),
			TopLimit:         LeaderboardTopLimit,
		},
	}
	view.Level, view.NextLevel = LeaderboardLevelFor(0)
	view.ValidRecharge = decimal.Zero.StringFixed(2)
	if !s.settings.IsLeaderboardEnabled(ctx) {
		return view, nil
	}
	view.Enabled = true
	inputs, err := s.repo.XPInputs(ctx, []int64{userID}, season.Start, season.End)
	if err != nil {
		return nil, err
	}
	in := inputs[userID]
	view.RechargeXP, view.InviteXP = LeaderboardXP(in.ValidRecharge, in.ValidInvites)
	view.XP = view.RechargeXP + view.InviteXP
	view.ValidRecharge = in.ValidRecharge.StringFixed(2)
	view.ValidInvites = in.ValidInvites
	view.Level, view.NextLevel = LeaderboardLevelFor(view.XP)
	return view, nil
}

// From 返回区间下界；总榜返回零值。
func (p LeaderboardPeriod) From() time.Time {
	return p.Start
}

func formatLeaderboardValue(_ string, v decimal.Decimal) string {
	return v.Floor().String()
}

// leaderboardDisplayName 优先用户名；否则用脱敏邮箱，绝不暴露完整邮箱。
func leaderboardDisplayName(username, email string) string {
	if name := strings.TrimSpace(username); name != "" {
		return name
	}
	if masked := maskEmail(email); masked != "" {
		return masked
	}
	return "***"
}
