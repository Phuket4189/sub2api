package repository

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

type leaderboardRepository struct {
	db *sql.DB
}

func NewLeaderboardRepository(db *sql.DB) service.LeaderboardRepository {
	return &leaderboardRepository{db: db}
}

// 可上榜用户：未删除、active、普通用户角色（排除管理员与观察员）。
const leaderboardEligibleUser = `u.deleted_at IS NULL AND u.status = 'active' AND u.role = 'user'`

// 有效充值订单条件；$min 为单笔下限。支付时间优先 paid_at。
const leaderboardValidOrder = `po.order_type = 'balance'
	AND po.status IN ('COMPLETED', 'PARTIALLY_REFUNDED')
	AND po.amount - po.refund_amount >= %s`

const leaderboardOrderTime = `COALESCE(po.paid_at, po.completed_at, po.created_at)`

// inviteScoreSource 统计每个邀请人的有效邀请数：被邀请人首笔有效充值落在 [$1, $2) 内。
// $1 为 NULL 表示不设下界；$3 为单笔有效充值下限。
func inviteScoreSource() string {
	return `
		SELECT ua.inviter_id AS user_id, COUNT(*)::numeric AS v
		FROM user_affiliates ua
		JOIN users invitee ON invitee.id = ua.user_id AND invitee.deleted_at IS NULL
		JOIN LATERAL (
			SELECT MIN(` + leaderboardOrderTime + `) AS first_at
			FROM payment_orders po
			WHERE po.user_id = ua.user_id AND ` + fmt.Sprintf(leaderboardValidOrder, "$3") + `
		) fv ON fv.first_at IS NOT NULL
		WHERE ua.inviter_id IS NOT NULL
			AND ua.inviter_id <> ua.user_id
			AND ($1::timestamptz IS NULL OR fv.first_at >= $1)
			AND fv.first_at < $2
		GROUP BY ua.inviter_id`
}

// scoresQuery 返回 (scores CTE 的 SQL, 参数 $1..$3)。目前只有邀请榜。
func (r *leaderboardRepository) scoresQuery(_ context.Context, board string, from, to time.Time) (string, []any, error) {
	if board != service.LeaderboardBoardInvites {
		return "", nil, fmt.Errorf("unsupported leaderboard board %q", board)
	}
	return inviteScoreSource(), []any{nullableTime(from.UTC()), to.UTC(), service.LeaderboardMinValidRecharge.String()}, nil
}

func (r *leaderboardRepository) Top(ctx context.Context, board string, from, to time.Time, limit int) (out []service.LeaderboardScore, err error) {
	src, args, err := r.scoresQuery(ctx, board, from, to)
	if err != nil {
		return nil, err
	}
	n := len(args) + 1
	query := `WITH scores AS (` + src + `)
		SELECT s.user_id, u.username, u.email, s.v
		FROM scores s
		JOIN users u ON u.id = s.user_id
		WHERE ` + leaderboardEligibleUser + ` AND s.v > 0
		ORDER BY s.v DESC, s.user_id ASC
		LIMIT $` + fmt.Sprint(n)
	rows, err := r.db.QueryContext(ctx, query, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if cerr := rows.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()
	out = make([]service.LeaderboardScore, 0, limit)
	for rows.Next() {
		var s service.LeaderboardScore
		if err := rows.Scan(&s.UserID, &s.Username, &s.Email, &s.Value); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (r *leaderboardRepository) Rank(ctx context.Context, board string, userID int64, from, to time.Time) (int64, decimal.Decimal, error) {
	src, args, err := r.scoresQuery(ctx, board, from, to)
	if err != nil {
		return 0, decimal.Zero, err
	}
	n := len(args) + 1
	query := `WITH scores AS (` + src + `),
		ranked AS (
			SELECT s.user_id, ROW_NUMBER() OVER (ORDER BY s.v DESC, s.user_id ASC) AS rank
			FROM scores s
			JOIN users u ON u.id = s.user_id
			WHERE ` + leaderboardEligibleUser + ` AND s.v > 0
		)
		SELECT
			COALESCE((SELECT v FROM scores WHERE user_id = $` + fmt.Sprint(n) + `), 0),
			COALESCE((SELECT rank FROM ranked WHERE user_id = $` + fmt.Sprint(n) + `), 0)`
	var value decimal.Decimal
	var rank int64
	if err := r.db.QueryRowContext(ctx, query, append(args, userID)...).Scan(&value, &rank); err != nil {
		return 0, decimal.Zero, err
	}
	return rank, value, nil
}

func (r *leaderboardRepository) XPInputs(ctx context.Context, userIDs []int64, from, to time.Time) (out map[int64]service.LeaderboardXPInput, err error) {
	out = make(map[int64]service.LeaderboardXPInput, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}
	query := `
		WITH ids AS (SELECT DISTINCT unnest($1::bigint[]) AS user_id),
		recharge AS (
			SELECT po.user_id, SUM(po.amount - po.refund_amount) AS v
			FROM payment_orders po
			WHERE po.user_id = ANY($1::bigint[])
				AND ` + fmt.Sprintf(leaderboardValidOrder, "$4") + `
				AND ` + leaderboardOrderTime + ` >= $2
				AND ` + leaderboardOrderTime + ` < $3
			GROUP BY po.user_id
		),
		invites AS (
			SELECT ua.inviter_id AS user_id, COUNT(*) AS v
			FROM user_affiliates ua
			JOIN users invitee ON invitee.id = ua.user_id AND invitee.deleted_at IS NULL
			JOIN LATERAL (
				SELECT MIN(` + leaderboardOrderTime + `) AS first_at
				FROM payment_orders po
				WHERE po.user_id = ua.user_id AND ` + fmt.Sprintf(leaderboardValidOrder, "$4") + `
			) fv ON fv.first_at IS NOT NULL
			WHERE ua.inviter_id = ANY($1::bigint[])
				AND ua.inviter_id <> ua.user_id
				AND fv.first_at >= $2 AND fv.first_at < $3
			GROUP BY ua.inviter_id
		)
		SELECT ids.user_id, COALESCE(recharge.v, 0), COALESCE(invites.v, 0)
		FROM ids
		LEFT JOIN recharge ON recharge.user_id = ids.user_id
		LEFT JOIN invites ON invites.user_id = ids.user_id`
	rows, err := r.db.QueryContext(ctx, query, pq.Array(userIDs), from.UTC(), to.UTC(), service.LeaderboardMinValidRecharge.String())
	if err != nil {
		return nil, err
	}
	defer func() {
		if cerr := rows.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()
	for rows.Next() {
		var id int64
		var in service.LeaderboardXPInput
		if err := rows.Scan(&id, &in.ValidRecharge, &in.ValidInvites); err != nil {
			return nil, err
		}
		out[id] = in
	}
	return out, rows.Err()
}
