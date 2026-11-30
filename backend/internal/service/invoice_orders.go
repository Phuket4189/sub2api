package service

import (
	"context"
	"database/sql"
)

// All callers hold payment locks before the owner lock; owner locking serializes
// applications, releases and manual marks, including concurrent browser tabs.
func invoiceUnavailableOrders(ctx context.Context, tx *sql.Tx, user int64) (map[int64]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT order_id FROM invoice_order_marks WHERE user_id=$1 UNION SELECT (o->>'order_id')::bigint FROM invoice_requests r CROSS JOIN LATERAL jsonb_array_elements(r.orders_snapshot) o WHERE r.user_id=$1 AND r.status NOT IN ('cancelled','rejected')`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}
func invoiceSelectOrders(ctx context.Context, tx *sql.Tx, user int64, payments []invoicePaymentSnapshot, ids []int64) ([]InvoiceOrder, error) {
	held, err := invoiceUnavailableOrders(ctx, tx, user)
	if err != nil {
		return nil, err
	}
	byID := map[int64]invoicePaymentSnapshot{}
	for _, p := range payments {
		byID[p.ID] = p
	}
	out := []InvoiceOrder{}
	for _, id := range ids {
		p, ok := byID[id]
		if !ok || held[id] {
			return nil, invoiceConflict("所选充值订单不属于当前用户、已申请或已开票，请刷新")
		}
		fen, blocked, e := invoiceNetPaymentFen(p.Status, p.Amount, p.Paid, p.Refund, p.Currency, p.Provider, p.PaidAt, p.Trade)
		if e != nil {
			return nil, e
		}
		if blocked != "" || fen <= 0 {
			return nil, invoiceConflict("所选订单付款或退款信息不符合开票条件")
		}
		out = append(out, InvoiceOrder{OrderID: id, AmountFen: fen, CreatedAt: p.CreatedAt})
	}
	return out, nil
}
func invoiceVerifyOrderAmounts(orders []InvoiceOrder, payments []invoicePaymentSnapshot) error {
	byID := map[int64]invoicePaymentSnapshot{}
	for _, p := range payments {
		byID[p.ID] = p
	}
	for _, o := range orders {
		p, ok := byID[o.OrderID]
		if !ok {
			return invoiceConflict("申请订单已失效，请驳回后重新申请")
		}
		fen, blocked, err := invoiceNetPaymentFen(p.Status, p.Amount, p.Paid, p.Refund, p.Currency, p.Provider, p.PaidAt, p.Trade)
		if err != nil {
			return err
		}
		if blocked != "" || fen != o.AmountFen {
			return invoiceConflict("申请订单发生退款或金额变化，请驳回后重新申请")
		}
	}
	return nil
}
func (s *InvoiceService) Orders(ctx context.Context, user int64, limit, offset int) (*InvoiceList[InvoiceOrder], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	payments, err := invoiceLockPayments(ctx, tx, user)
	if err != nil {
		return nil, err
	}
	if err = invoiceLockOwner(ctx, tx, user); err != nil {
		return nil, err
	}
	held, err := invoiceUnavailableOrders(ctx, tx, user)
	if err != nil {
		return nil, err
	}
	all := []InvoiceOrder{}
	for i := len(payments) - 1; i >= 0; i-- {
		p := payments[i]
		if held[p.ID] {
			continue
		}
		fen, blocked, e := invoiceNetPaymentFen(p.Status, p.Amount, p.Paid, p.Refund, p.Currency, p.Provider, p.PaidAt, p.Trade)
		if e != nil {
			return nil, e
		}
		if blocked != "" || fen <= 0 {
			continue
		}
		all = append(all, InvoiceOrder{OrderID: p.ID, AmountFen: fen, CreatedAt: p.CreatedAt})
	}
	limit, offset = invoicePage(limit, offset)
	if offset > len(all) {
		offset = len(all)
	}
	end := offset + limit
	if end > len(all) {
		end = len(all)
	}
	return &InvoiceList[InvoiceOrder]{Items: all[offset:end], HasMore: end < len(all)}, nil
}
