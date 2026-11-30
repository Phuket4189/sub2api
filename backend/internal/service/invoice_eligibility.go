package service

import (
	"context"
	"database/sql"
	"strings"

	"github.com/shopspring/decimal"
)

type InvoiceEligibility struct {
	ReservedFen    int64  `json:"reserved_fen"`
	IssuedFen      int64  `json:"issued_fen"`
	ConsumptionFen int64  `json:"consumption_fen"`
	PaidNetFen     int64  `json:"paid_net_fen"`
	CommittedFen   int64  `json:"committed_fen"`
	AvailableFen   int64  `json:"available_fen"`
	BlockedReason  string `json:"blocked_reason"`
	Scope          string `json:"scope"`
}

// Reconcile is a POST operation: it refreshes the persisted, automatically
// assessed recharge pool. Nothing calls a fiscal service or creates a ticket.
func (s *InvoiceService) Reconcile(ctx context.Context, user int64) (*InvoiceEligibility, error) {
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
	out, err := s.reconcileTx(ctx, tx, user, payments)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

// Payment rows, then the owner row, must already be locked. Monetary calculations
// stay decimal in SQL or in shopspring/decimal; only integral fen leave here.
// Reuse the captured payment values without acquiring any further payment locks.
// Those share locks remain until commit, preventing a refund from changing the
// checked snapshot halfway through an application. A future real
// issuer MUST reconcile again just before submission: a later refund can still
// change eligibility after an application was accepted.
func (s *InvoiceService) reconcileTx(ctx context.Context, tx *sql.Tx, user int64, payments []invoicePaymentSnapshot) (*InvoiceEligibility, error) {
	out := &InvoiceEligibility{Scope: "余额充值人民币净实付；扣除退款、已申请和已开票；不受消费额限制；赠送和订阅不计入"}
	for _, payment := range payments {
		net, blocked, e := invoiceNetPaymentFen(payment.Status, payment.Amount, payment.Paid, payment.Refund, payment.Currency, payment.Provider, payment.PaidAt, payment.Trade)
		if e != nil {
			return nil, e
		}
		if blocked != "" {
			out.BlockedReason = blocked
		}
		if out.PaidNetFen > invoiceMaxFen-net {
			return nil, invoiceBad("累计付款超过核对上限")
		}
		out.PaidNetFen += net
	}
	// Keep old consumption allocations as historical evidence, but remove their
	// uncommitted entitlement. All new applications share one recharge pool.
	rows, err := tx.QueryContext(ctx, `SELECT reference,reserved_fen,issued_fen FROM invoice_sources WHERE user_id=$1 ORDER BY id FOR UPDATE`, user)
	if err != nil {
		return nil, err
	}
	var legacyHeld, poolHeld int64
	for rows.Next() {
		var ref string
		var reserved, issued int64
		if err = rows.Scan(&ref, &reserved, &issued); err != nil {
			rows.Close()
			return nil, err
		}
		if ref == "recharge:balance" {
			poolHeld += reserved + issued
		} else {
			legacyHeld += reserved + issued
		}
		out.ReservedFen += reserved
		out.IssuedFen += issued
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(amount_fen),0)::bigint FROM invoice_requests WHERE user_id=$1 AND status NOT IN ('cancelled','rejected')`, user).Scan(&out.CommittedFen)
	if err != nil {
		return nil, err
	}
	var marked int64
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(m.amount_fen),0)::bigint FROM invoice_order_marks m WHERE m.user_id=$1 AND NOT EXISTS (SELECT 1 FROM invoice_requests r WHERE r.user_id=$1 AND r.status NOT IN ('cancelled','rejected') AND r.orders_snapshot @> jsonb_build_array(jsonb_build_object('order_id',m.order_id)))`, user).Scan(&marked)
	if err != nil {
		return nil, err
	}
	out.CommittedFen += marked
	if legacyHeld+poolHeld != out.CommittedFen {
		out.BlockedReason = "开票台账占用不一致，请联系管理员核对"
	}
	if out.CommittedFen > out.PaidNetFen {
		out.BlockedReason = "退款后净实付低于已申请或已开票金额，请联系管理员核对"
	}
	_, err = tx.ExecContext(ctx, `UPDATE invoice_sources SET amount_fen=reserved_fen+issued_fen,updated_at=NOW() WHERE user_id=$1 AND reference<>'recharge:balance'`, user)
	if err != nil {
		return nil, err
	}
	pool := out.PaidNetFen - legacyHeld
	if pool < poolHeld {
		pool = poolHeld
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO invoice_sources(user_id,reference,description,evidence_ref,amount_fen,created_by) VALUES ($1,'recharge:balance','余额充值净实付','payment_orders:balance;net_CNY',$2,$1) ON CONFLICT (user_id,reference) DO UPDATE SET amount_fen=EXCLUDED.amount_fen,updated_at=NOW()`, user, pool)
	if err != nil {
		return nil, err
	}
	if out.BlockedReason == "" {
		out.AvailableFen = out.PaidNetFen - out.CommittedFen
	}
	return out, nil
}

func invoiceParseFen(raw string) (int64, error) {
	v, err := decimal.NewFromString(raw)
	if err != nil || v.IsNegative() || !v.Equal(v.Truncate(0)) || v.GreaterThan(decimal.NewFromInt(invoiceMaxFen)) {
		return 0, invoiceBad("账单金额格式异常，无法自动核对")
	}
	return v.IntPart(), nil
}

// refund_amount is credited balance, not gateway money! Convert it back using
// exactly the proportional, 2-decimal gateway refund rule in payment_amounts.go.
func invoiceNetPaymentFen(status, amountRaw, paidRaw, refundRaw, currency, provider string, paidAt bool, trade string) (int64, string, error) {
	if status == "REFUND_REQUESTED" || status == "REFUNDING" || status == "REFUND_PENDING" || status == "REFUND_FAILED" {
		return 0, "存在退款中或退款结果待确认的余额订单，请待退款结果明确后重试", nil
	}
	if status != "COMPLETED" && status != "PARTIALLY_REFUNDED" {
		return 0, "", nil
	}
	if !paidAt || strings.TrimSpace(trade) == "" {
		return 0, "", nil
	}
	currency = strings.ToUpper(strings.TrimSpace(currency))
	// Legacy Alipay/WeChat/EasyPay orders have an unambiguous CNY default. For foreign
	// gateways without an immutable currency snapshot, fail closed for that order.
	if currency == "" && (provider == "alipay" || provider == "wxpay" || provider == "easypay") {
		currency = "CNY"
	}
	if currency != "CNY" {
		return 0, "", nil
	}
	paid, err := decimal.NewFromString(paidRaw)
	if err != nil || !paid.IsPositive() {
		return 0, "", invoiceBad("付款凭据金额异常")
	}
	net := paid
	if status == "PARTIALLY_REFUNDED" {
		amount, e := decimal.NewFromString(amountRaw)
		if e != nil || !amount.IsPositive() {
			return 0, "", invoiceBad("退款凭据的原到账额度异常")
		}
		refund, e := decimal.NewFromString(refundRaw)
		if e != nil || refund.IsNegative() || refund.GreaterThan(amount) {
			return 0, "", invoiceBad("退款凭据金额异常")
		}
		if amount.Sub(refund).Abs().LessThanOrEqual(decimal.RequireFromString("0.01")) {
			return 0, "", nil
		}
		net = paid.Sub(paid.Mul(refund).Div(amount).Round(2))
	}
	fen, err := invoiceParseFen(net.Mul(decimal.NewFromInt(100)).Floor().String())
	return fen, "", err
}
