package service

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

func (s *entAccountDeskStore) insertIntake(ctx context.Context, owner int64, rows []deskIntakeSealedRow) (int, error) {
	tx, err := s.client.Tx(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var q strings.Builder
	q.WriteString(`INSERT INTO account_desk_intake (owner_id,account,account_key,note,has_mailbox,sealed_material) VALUES `)
	args := make([]any, 1, 1+5*len(rows))
	args[0] = owner
	for i, r := range rows {
		if i > 0 {
			q.WriteByte(',')
		}
		n := len(args) + 1
		fmt.Fprintf(&q, "($1,$%d,$%d,$%d,$%d,$%d)", n, n+1, n+2, n+3, n+4)
		args = append(args, r.account, r.key, r.note, r.hasMailbox, r.sealed)
	}
	q.WriteString(` ON CONFLICT (owner_id,account_key) DO NOTHING`)
	res, err := tx.Client().ExecContext(ctx, q.String(), args...)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return int(n), nil
}

const intakeCountSQL = `SELECT COUNT(*) FROM account_desk_intake WHERE owner_id=$1`
const intakeListBaseSQL = `SELECT id,account,note,has_mailbox,created_at,oauth_row_id,admin_note,recharge_cards,stock_status,cost_cents,revenue_cents,quota_5h_percent,quota_7d_percent,quota_checked_at,admin_key_count,project_key_count FROM account_desk_intake WHERE owner_id=$1`
const intakeListSQL = intakeListBaseSQL + ` ORDER BY id DESC NULLS LAST LIMIT $2 OFFSET $3`

func (s *entAccountDeskStore) listIntake(ctx context.Context, owner int64, limit int, offset int64) (*AccountDeskIntakePage, error) {
	return s.listIntakeSorted(ctx, owner, limit, offset, AccountDeskIntakeSort{})
}

func (s *entAccountDeskStore) listIntakeSorted(ctx context.Context, owner int64, limit int, offset int64, ordering AccountDeskIntakeSort) (*AccountDeskIntakePage, error) {
	order, err := ordering.orderSQL()
	if err != nil {
		return nil, err
	}
	// order contains only trusted literals selected by orderSQL, never request text.
	query := intakeListBaseSQL + " ORDER BY " + order + " LIMIT $2 OFFSET $3"
	// Keep count and page in the same snapshot, including pages past the last record.
	tx, err := s.client.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	c := tx.Client()
	total, err := c.QueryContext(ctx, intakeCountSQL, owner)
	if err != nil {
		return nil, err
	}
	result := &AccountDeskIntakePage{Items: []AccountDeskIntakeSummary{}}
	if err := deskScanOne(total, &result.Total); err != nil {
		return nil, err
	}
	if offset < result.Total {
		rows, err := c.QueryContext(ctx, query, owner, limit, offset)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var r AccountDeskIntakeSummary
			if err := rows.Scan(&r.ID, &r.Account, &r.Note, &r.HasMailbox, &r.CreatedAt, &r.OAuthRowID,
				&r.AdminNote, &r.RechargeCards, &r.StockStatus, &r.CostCents, &r.RevenueCents,
				&r.Quota5hPercent, &r.Quota7dPercent, &r.QuotaCheckedAt, &r.AdminKeyCount, &r.ProjectKeyCount); err != nil {
				return nil, err
			}
			result.Items = append(result.Items, r)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return result, nil
}
