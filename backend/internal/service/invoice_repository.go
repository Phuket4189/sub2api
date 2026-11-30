package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

type invoiceQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type invoicePaymentSnapshot struct {
	ID                                                      int64
	CreatedAt                                               time.Time
	Status, Amount, Paid, Refund, Currency, Provider, Trade string
	PaidAt                                                  bool
}

// Match refund finalization's payment-order -> user lock order. Capture the
// values while acquiring these share locks, before any user/source lock. Never
// re-scan payment rows later in the transaction: a newly inserted order could
// otherwise restore the user -> order inversion. Such new orders conservatively
// do not contribute to this application's cap until the next reconciliation.
func invoiceLockPayments(ctx context.Context, tx *sql.Tx, userID int64) ([]invoicePaymentSnapshot, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id,created_at,status,amount::text,pay_amount::text,refund_amount::text,COALESCE(provider_snapshot->>'currency',''),COALESCE(NULLIF(provider_key,''),payment_type,''),paid_at IS NOT NULL,COALESCE(payment_trade_no,'') FROM payment_orders WHERE user_id=$1 AND order_type='balance' ORDER BY id FOR SHARE`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	payments := []invoicePaymentSnapshot{}
	for rows.Next() {
		var p invoicePaymentSnapshot
		if err = rows.Scan(&p.ID, &p.CreatedAt, &p.Status, &p.Amount, &p.Paid, &p.Refund, &p.Currency, &p.Provider, &p.PaidAt, &p.Trade); err != nil {
			return nil, err
		}
		payments = append(payments, p)
	}
	return payments, rows.Err()
}

var errInvoiceNotFound = infraerrors.NotFound("INVOICE_NOT_FOUND", "记录不存在")

// All mutations for an owner lock the same existing user row BEFORE invoice
// rows. Apply/Reconcile MUST acquire payment locks first via invoiceLockPayments.
// The user lock serializes entitlement changes, cancellation and concurrent
// applies across replicas. Monetary checks additionally use guarded SQL updates.
func invoiceLockOwner(ctx context.Context, tx *sql.Tx, userID int64) error {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE id=$1 AND deleted_at IS NULL AND status='active' FOR UPDATE`, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return errInvoiceNotFound
	}
	return err
}

func invoiceRequireAdmin(ctx context.Context, q invoiceQueryer, actorID int64) error {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT id FROM users WHERE id=$1 AND deleted_at IS NULL AND status='active' AND role='super_admin'`, actorID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return infraerrors.Forbidden("INVOICE_ADMIN_REQUIRED", "开票管理仅对超级管理员开放")
	}
	return err
}

func invoiceAudit(ctx context.Context, tx *sql.Tx, owner, actor int64, action string, object int64, detail any) error {
	raw, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO invoice_audit_events(user_id,actor_id,action,object_id,detail) VALUES (NULLIF($1,0),$2,$3,NULLIF($4,0),$5::jsonb)`, owner, actor, action, object, string(raw))
	return err
}

func invoiceReadSettings(ctx context.Context, q invoiceQueryer, lock bool) (*InvoiceSettings, error) {
	s := &InvoiceSettings{ConnectionStatus: "unconfigured", CanIssue: false}
	query := `SELECT enabled,planned_provider,seller_name,seller_tax_id,notice FROM invoice_settings WHERE id=1`
	if lock {
		query += ` FOR SHARE`
	}
	err := q.QueryRowContext(ctx, query).Scan(&s.Enabled, &s.PlannedProvider, &s.SellerName, &s.SellerTaxID, &s.Notice)
	return s, err
}

const invoiceSourceColumns = `id,user_id,reference,description,evidence_ref,amount_fen,reserved_fen,issued_fen,status,created_at`

func invoiceScanSource(scan func(...any) error) (*InvoiceSource, error) {
	s := &InvoiceSource{}
	if err := scan(&s.ID, &s.UserID, &s.Reference, &s.Description, &s.EvidenceRef, &s.AmountFen, &s.ReservedFen, &s.IssuedFen, &s.Status, &s.CreatedAt); err != nil {
		return nil, err
	}
	if s.Status == "active" {
		s.AvailableFen = s.AmountFen - s.ReservedFen - s.IssuedFen
	}
	return s, nil
}

const invoiceRequestColumns = `id,user_id,request_no,title_snapshot,seller_snapshot,amount_fen,status,review_note,created_at,updated_at,invoice_number,invoice_date,issued_at,issued_by,orders_snapshot,pdf_filename`

func invoiceScanRequest(scan func(...any) error) (*InvoiceRequest, error) {
	r := &InvoiceRequest{}
	var title, seller, orders []byte
	if err := scan(&r.ID, &r.UserID, &r.RequestNo, &title, &seller, &r.AmountFen, &r.Status, &r.ReviewNote, &r.CreatedAt, &r.UpdatedAt, &r.InvoiceNumber, &r.InvoiceDate, &r.IssuedAt, &r.IssuedBy, &orders, &r.PDFFilename); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(title, &r.Title); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(orders, &r.Orders); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(seller, &r.Seller); err != nil {
		return nil, err
	}
	return r, nil
}

func invoiceGetRequest(ctx context.Context, q invoiceQueryer, id, owner int64, lock bool) (*InvoiceRequest, error) {
	query := `SELECT ` + invoiceRequestColumns + ` FROM invoice_requests WHERE id=$1 AND user_id=$2`
	if lock {
		query += ` FOR UPDATE`
	}
	r, err := invoiceScanRequest(q.QueryRowContext(ctx, query, id, owner).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errInvoiceNotFound
	}
	return r, err
}

func invoicePage(limit, offset int) (int, int) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	if offset > 1000000 {
		offset = 1000000
	}
	return limit, offset
}
