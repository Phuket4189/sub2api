package service

import "context"

// Operator ledger writes. Every statement is owner-scoped and touches only the
// private intake row; no account, scheduler or provider state changes here.

func (s *entAccountDeskStore) updateIntakeLedger(ctx context.Context, owner int64, e DeskIntakeEdit) (*AccountDeskIntakeSummary, error) {
	const q = `UPDATE account_desk_intake SET
        admin_note   = COALESCE($3, admin_note),
        recharge_cards = CASE WHEN $4 THEN $5 ELSE recharge_cards END,
        stock_status = COALESCE($6, stock_status),
        cost_cents   = CASE WHEN $7 THEN $8 ELSE cost_cents END,
        revenue_cents = CASE WHEN $9 THEN $10 ELSE revenue_cents END
      WHERE owner_id=$1 AND id=$2
      RETURNING id,account,note,has_mailbox,created_at,oauth_row_id,admin_note,recharge_cards,stock_status,cost_cents,revenue_cents,quota_5h_percent,quota_7d_percent,quota_checked_at,admin_key_count,project_key_count`
	var setCards, setCost, setRevenue bool
	var cards, cost, revenue int64
	if e.RechargeCards != nil {
		setCards, cards = true, *e.RechargeCards
	}
	if e.CostCents != nil {
		setCost, cost = true, *e.CostCents
	}
	if e.RevenueCents != nil {
		setRevenue, revenue = true, *e.RevenueCents
	}
	rows, err := s.client.QueryContext(ctx, q, owner, e.ID, e.AdminNote, setCards, cards, e.StockStatus, setCost, cost, setRevenue, revenue)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, deskNotFound
	}
	var r AccountDeskIntakeSummary
	if err := rows.Scan(&r.ID, &r.Account, &r.Note, &r.HasMailbox, &r.CreatedAt, &r.OAuthRowID,
		&r.AdminNote, &r.RechargeCards, &r.StockStatus, &r.CostCents, &r.RevenueCents,
		&r.Quota5hPercent, &r.Quota7dPercent, &r.QuotaCheckedAt, &r.AdminKeyCount, &r.ProjectKeyCount); err != nil {
		return nil, err
	}
	return &r, rows.Close()
}

// setIntakeQuota stores a usage snapshot. Only a successful provider read is
// written; a failure leaves the previous values untouched.
func (s *entAccountDeskStore) setIntakeQuota(ctx context.Context, owner, id int64, h5, d7 float64) error {
	_, err := s.client.ExecContext(ctx, `UPDATE account_desk_intake SET quota_5h_percent=$3,quota_7d_percent=$4,quota_checked_at=now() WHERE owner_id=$1 AND id=$2`, owner, id, h5, d7)
	return err
}

// syncIntakeKeyCounts recomputes the two key counters from the platform ledger.
func (s *entAccountDeskStore) syncIntakeKeyCounts(ctx context.Context, owner int64) error {
	_, err := s.client.ExecContext(ctx, `UPDATE account_desk_intake i SET
        admin_key_count = COALESCE((SELECT count(*) FROM account_desk_platform_credentials c WHERE c.owner_id=i.owner_id),0),
        project_key_count = COALESCE((SELECT count(*) FROM account_desk_project_keys k WHERE k.owner_id=i.owner_id),0)
      WHERE i.owner_id=$1`, owner)
	return err
}

const intakeRowColumns = `id,account,note,has_mailbox,created_at,oauth_row_id,admin_note,recharge_cards,stock_status,cost_cents,revenue_cents,quota_5h_percent,quota_7d_percent,quota_checked_at,admin_key_count,project_key_count`

func (s *entAccountDeskStore) findIntake(ctx context.Context, owner, id int64) (*AccountDeskIntakeSummary, error) {
	rows, err := s.client.QueryContext(ctx, `SELECT `+intakeRowColumns+` FROM account_desk_intake WHERE owner_id=$1 AND id=$2`, owner, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, deskNotFound
	}
	var r AccountDeskIntakeSummary
	if err := rows.Scan(&r.ID, &r.Account, &r.Note, &r.HasMailbox, &r.CreatedAt, &r.OAuthRowID,
		&r.AdminNote, &r.RechargeCards, &r.StockStatus, &r.CostCents, &r.RevenueCents,
		&r.Quota5hPercent, &r.Quota7dPercent, &r.QuotaCheckedAt, &r.AdminKeyCount, &r.ProjectKeyCount); err != nil {
		return nil, err
	}
	return &r, rows.Close()
}
