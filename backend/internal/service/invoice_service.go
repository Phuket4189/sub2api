package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/mail"
	"regexp"
	"sort"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

type InvoiceService struct{ db *sql.DB }

func NewInvoiceService(db *sql.DB) *InvoiceService { return &InvoiceService{db: db} }
func invoiceBad(message string) error              { return infraerrors.BadRequest("INVALID_INVOICE", message) }
func invoiceConflict(message string) error         { return infraerrors.Conflict("INVOICE_CONFLICT", message) }
func (s *InvoiceService) ready() error {
	if s == nil || s.db == nil {
		return errors.New("invoice service unavailable")
	}
	return nil
}

var invoiceTaxPattern = regexp.MustCompile(`^[A-Z0-9]{15,20}$`)
var invoiceKeyPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{16,80}$`)

func validateInvoiceTitle(t InvoiceTitle) (InvoiceTitle, error) {
	t.Name = strings.TrimSpace(t.Name)
	t.TaxID = strings.ToUpper(strings.TrimSpace(t.TaxID))
	t.Email = strings.TrimSpace(t.Email)
	if t.ID < 0 || t.Name == "" || len([]rune(t.Name)) > 200 {
		return t, invoiceBad("请填写有效的发票抬头")
	}
	if t.Kind != "enterprise" && t.Kind != "personal" {
		return t, invoiceBad("请选择企业或个人抬头")
	}
	if t.Kind == "enterprise" && !invoiceTaxPattern.MatchString(t.TaxID) {
		return t, invoiceBad("请填写 15–20 位字母或数字组成的企业税号")
	}
	if t.Kind == "personal" {
		t.TaxID = ""
	}
	if t.Email != "" {
		address, err := mail.ParseAddress(t.Email)
		if err != nil || address.Address != t.Email || len(t.Email) > 254 {
			return t, invoiceBad("请填写有效的接收邮箱")
		}
	}
	return t, nil
}

func validateInvoiceApply(in InvoiceApplyInput) (InvoiceApplyInput, int64, string, error) {
	if in.TitleID <= 0 || !invoiceKeyPattern.MatchString(in.IdempotencyKey) || len(in.Sources) == 0 || len(in.Sources) > 50 {
		return in, 0, "", invoiceBad("请选择抬头及 1–50 条可开票单据，并提供有效的幂等键")
	}
	in.Sources = append([]InvoiceAllocation(nil), in.Sources...)
	sort.Slice(in.Sources, func(i, j int) bool { return in.Sources[i].SourceID < in.Sources[j].SourceID })
	var total int64
	for i, a := range in.Sources {
		if a.SourceID <= 0 || a.AmountFen <= 0 || a.AmountFen > invoiceMaxFen || (i > 0 && in.Sources[i-1].SourceID == a.SourceID) || total > invoiceMaxFen-a.AmountFen {
			return in, 0, "", invoiceBad("单据不能重复，金额必须为正整数分且总额不超限")
		}
		total += a.AmountFen
	}
	in.OrderIDs = append([]int64(nil), in.OrderIDs...)
	sort.Slice(in.OrderIDs, func(i, j int) bool { return in.OrderIDs[i] < in.OrderIDs[j] })
	if len(in.OrderIDs) > 100 {
		return in, 0, "", invoiceBad("一次最多选择100笔充值订单")
	}
	for i, id := range in.OrderIDs {
		if id <= 0 || (i > 0 && in.OrderIDs[i-1] == id) {
			return in, 0, "", invoiceBad("充值订单不能重复")
		}
	}
	// Fingerprint semantic request values, never timestamps or generated IDs.
	raw, _ := json.Marshal(struct {
		TitleID  int64
		Sources  []InvoiceAllocation
		OrderIDs []int64 `json:",omitempty"`
	}{in.TitleID, in.Sources, in.OrderIDs})
	hash := sha256.Sum256(raw)
	return in, total, hex.EncodeToString(hash[:]), nil
}

func (s *InvoiceService) Settings(ctx context.Context) (*InvoiceSettings, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	return invoiceReadSettings(ctx, s.db, false)
}

func (s *InvoiceService) AdminSettings(ctx context.Context, actor int64) (*InvoiceSettings, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := invoiceRequireAdmin(ctx, s.db, actor); err != nil {
		return nil, err
	}
	return invoiceReadSettings(ctx, s.db, false)
}

func (s *InvoiceService) SaveSettings(ctx context.Context, actor int64, in InvoiceSettings) (*InvoiceSettings, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	in.SellerName = strings.TrimSpace(in.SellerName)
	in.SellerTaxID = strings.ToUpper(strings.TrimSpace(in.SellerTaxID))
	in.Notice = strings.TrimSpace(in.Notice)
	if in.PlannedProvider != "baiwang" || len([]rune(in.SellerName)) > 200 || len([]rune(in.Notice)) > 1000 || (in.SellerTaxID != "" && !invoiceTaxPattern.MatchString(in.SellerTaxID)) {
		return nil, invoiceBad("请检查销方名称、税号和说明；当前仅预留百望接入")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = invoiceRequireAdmin(ctx, tx, actor); err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE invoice_settings SET enabled=$1,planned_provider='baiwang',seller_name=$2,seller_tax_id=$3,notice=$4,updated_at=NOW() WHERE id=1`, in.Enabled, in.SellerName, in.SellerTaxID, in.Notice)
	if err != nil {
		return nil, err
	}
	if err = invoiceAudit(ctx, tx, 0, actor, "settings_updated", 0, map[string]any{"enabled": in.Enabled, "planned_provider": "baiwang"}); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return s.Settings(ctx)
}

func (s *InvoiceService) Titles(ctx context.Context, user int64) ([]InvoiceTitle, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,kind,name,tax_id,email FROM invoice_titles WHERE user_id=$1 AND NOT archived ORDER BY id DESC`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []InvoiceTitle{}
	for rows.Next() {
		var t InvoiceTitle
		if err = rows.Scan(&t.ID, &t.Kind, &t.Name, &t.TaxID, &t.Email); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *InvoiceService) SaveTitle(ctx context.Context, user int64, in InvoiceTitle) (*InvoiceTitle, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	in, err := validateInvoiceTitle(in)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = invoiceLockOwner(ctx, tx, user); err != nil {
		return nil, err
	}
	if in.ID == 0 {
		var count int
		err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM invoice_titles WHERE user_id=$1 AND NOT archived`, user).Scan(&count)
		if err != nil {
			return nil, err
		}
		if count >= 20 {
			return nil, invoiceBad("最多保存 20 个抬头，请先删除不使用的抬头")
		}
		err = tx.QueryRowContext(ctx, `INSERT INTO invoice_titles(user_id,kind,name,tax_id,email) VALUES ($1,$2,$3,$4,$5) RETURNING id`, user, in.Kind, in.Name, in.TaxID, in.Email).Scan(&in.ID)
	} else {
		err = tx.QueryRowContext(ctx, `UPDATE invoice_titles SET kind=$1,name=$2,tax_id=$3,email=$4,updated_at=NOW() WHERE id=$5 AND user_id=$6 AND NOT archived RETURNING id`, in.Kind, in.Name, in.TaxID, in.Email, in.ID, user).Scan(&in.ID)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errInvoiceNotFound
	}
	if err != nil {
		return nil, err
	}
	if err = invoiceAudit(ctx, tx, user, user, "title_saved", in.ID, map[string]any{}); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return &in, nil
}

func (s *InvoiceService) ArchiveTitle(ctx context.Context, user, id int64) error {
	if err := s.ready(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = invoiceLockOwner(ctx, tx, user); err != nil {
		return err
	}
	var found int64
	err = tx.QueryRowContext(ctx, `UPDATE invoice_titles SET archived=TRUE,updated_at=NOW() WHERE id=$1 AND user_id=$2 RETURNING id`, id, user).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return errInvoiceNotFound
	}
	if err != nil {
		return err
	}
	if err = invoiceAudit(ctx, tx, user, user, "title_archived", id, map[string]any{}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *InvoiceService) Sources(ctx context.Context, owner int64, limit, offset int) (*InvoiceList[InvoiceSource], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	limit, offset = invoicePage(limit, offset)
	rows, err := s.db.QueryContext(ctx, `SELECT `+invoiceSourceColumns+` FROM invoice_sources WHERE user_id=$1 ORDER BY id DESC LIMIT $2 OFFSET $3`, owner, limit+1, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &InvoiceList[InvoiceSource]{Items: []InvoiceSource{}}
	for rows.Next() {
		v, e := invoiceScanSource(rows.Scan)
		if e != nil {
			return nil, e
		}
		out.Items = append(out.Items, *v)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(out.Items) > limit {
		out.HasMore = true
		out.Items = out.Items[:limit]
	}
	return out, nil
}

func (s *InvoiceService) AdminSources(ctx context.Context, actor, owner int64, limit, offset int) (*InvoiceList[InvoiceSource], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := invoiceRequireAdmin(ctx, s.db, actor); err != nil {
		return nil, err
	}
	return s.Sources(ctx, owner, limit, offset)
}

func (s *InvoiceService) OrderMarks(ctx context.Context, owner int64, limit, offset int) (*InvoiceList[InvoiceOrderMark], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	limit, offset = invoicePage(limit, offset)
	rows, err := s.db.QueryContext(ctx, `SELECT order_id,user_id,amount_fen,invoice_number,invoice_date,note,marked_at FROM invoice_order_marks WHERE user_id=$1 ORDER BY order_id DESC LIMIT $2 OFFSET $3`, owner, limit+1, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &InvoiceList[InvoiceOrderMark]{Items: []InvoiceOrderMark{}}
	for rows.Next() {
		var m InvoiceOrderMark
		if err := rows.Scan(&m.OrderID, &m.UserID, &m.AmountFen, &m.InvoiceNumber, &m.InvoiceDate, &m.Note, &m.MarkedAt); err != nil {
			return nil, err
		}
		out.Items = append(out.Items, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out.Items) > limit {
		out.HasMore = true
		out.Items = out.Items[:limit]
	}
	return out, nil
}

func (s *InvoiceService) BulkMarkOrders(ctx context.Context, actor int64, in InvoiceOrderMarkInput) (map[string]any, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if in.UserID <= 0 || len(in.OrderIDs) == 0 || len(in.OrderIDs) > 100 || len(in.InvoiceNumber) > 100 || len(in.InvoiceDate) > 10 || len(in.Note) > 1000 {
		return nil, invoiceBad("请选择用户及1–100笔充值订单，并检查发票信息")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = invoiceRequireAdmin(ctx, tx, actor); err != nil {
		return nil, err
	}
	payments, err := invoiceLockPayments(ctx, tx, in.UserID)
	if err != nil {
		return nil, err
	}
	if err = invoiceLockOwner(ctx, tx, in.UserID); err != nil {
		return nil, err
	}
	if _, err = s.reconcileTx(ctx, tx, in.UserID, payments); err != nil {
		return nil, err
	}
	selected := make(map[int64]bool, len(in.OrderIDs))
	for _, id := range in.OrderIDs {
		if id <= 0 || selected[id] {
			return nil, invoiceBad("订单选择不能重复")
		}
		selected[id] = true
	}
	orders, err := invoiceSelectOrders(ctx, tx, in.UserID, payments, in.OrderIDs)
	if err != nil {
		return nil, err
	}
	marked, total := 0, int64(0)
	for _, order := range orders {
		if _, err = tx.ExecContext(ctx, `INSERT INTO invoice_order_marks(order_id,user_id,amount_fen,invoice_number,invoice_date,note,marked_by) VALUES ($1,$2,$3,$4,$5,$6,$7)`, order.OrderID, in.UserID, order.AmountFen, in.InvoiceNumber, in.InvoiceDate, in.Note, actor); err != nil {
			return nil, err
		}
		marked++
		total += order.AmountFen
	}
	if total > 0 {
		result, e := tx.ExecContext(ctx, `UPDATE invoice_sources SET issued_fen=issued_fen+$1,updated_at=NOW() WHERE user_id=$2 AND reference='recharge:balance' AND amount_fen-reserved_fen-issued_fen >= $1`, total, in.UserID)
		if e != nil {
			return nil, e
		}
		n, e := result.RowsAffected()
		if e != nil {
			return nil, e
		}
		if n != 1 {
			return nil, invoiceConflict("可开票额度不足，不能重复标记已申请或已开票金额")
		}
	}
	if err = invoiceAudit(ctx, tx, in.UserID, actor, "orders_marked_invoiced", 0, map[string]any{"order_ids": in.OrderIDs, "marked": marked, "amount_fen": total}); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return map[string]any{"marked": marked, "amount_fen": total}, nil
}

func (s *InvoiceService) Apply(ctx context.Context, user int64, in InvoiceApplyInput) (*InvoiceRequest, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	in, total, hash, err := validateInvoiceApply(in)
	if err != nil {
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
	var existingID int64
	var existingHash string
	err = tx.QueryRowContext(ctx, `SELECT id,payload_hash FROM invoice_requests WHERE user_id=$1 AND idempotency_key=$2`, user, in.IdempotencyKey).Scan(&existingID, &existingHash)
	if err == nil {
		if existingHash != hash {
			return nil, invoiceConflict("该幂等键已用于不同申请，请刷新后重试")
		}
		return invoiceGetRequest(ctx, tx, existingID, user, false)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	settings, err := invoiceReadSettings(ctx, tx, true)
	if err != nil {
		return nil, err
	}
	if !settings.Enabled {
		return nil, infraerrors.Forbidden("INVOICE_DISABLED", "开票申请尚未开放")
	}
	eligibility, err := s.reconcileTx(ctx, tx, user, payments)
	if err != nil {
		return nil, err
	}
	if eligibility.BlockedReason != "" {
		return nil, invoiceConflict(eligibility.BlockedReason)
	}
	if total > eligibility.AvailableFen {
		return nil, invoiceConflict("申请金额超过充值净实付的剩余可开票额度，请刷新后重试")
	}
	orders := []InvoiceOrder{}
	if len(in.OrderIDs) > 0 {
		orders, err = invoiceSelectOrders(ctx, tx, user, payments, in.OrderIDs)
		if err != nil {
			return nil, err
		}
		var selectedTotal int64
		for _, order := range orders {
			selectedTotal += order.AmountFen
		}
		if selectedTotal != total {
			return nil, invoiceConflict("订单净实付已变化，请刷新后重新选择")
		}
	}
	var title InvoiceTitle
	err = tx.QueryRowContext(ctx, `SELECT id,kind,name,tax_id,email FROM invoice_titles WHERE id=$1 AND user_id=$2 AND NOT archived`, in.TitleID, user).Scan(&title.ID, &title.Kind, &title.Name, &title.TaxID, &title.Email)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errInvoiceNotFound
	}
	if err != nil {
		return nil, err
	}
	if title.Email == "" {
		return nil, invoiceBad("请先为发票抬头填写接收邮箱")
	}
	for _, a := range in.Sources {
		var id int64
		err = tx.QueryRowContext(ctx, `UPDATE invoice_sources SET reserved_fen=reserved_fen+$1,updated_at=NOW() WHERE id=$2 AND user_id=$3 AND status='active' AND reference='recharge:balance' AND amount_fen-reserved_fen-issued_fen >= $1 RETURNING id`, a.AmountFen, a.SourceID, user).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, invoiceConflict("单据不可用、额度不足或不属于当前用户，请刷新后重新选择")
		}
		if err != nil {
			return nil, err
		}
	}
	titleJSON, _ := json.Marshal(title)
	sellerJSON, _ := json.Marshal(InvoiceSellerSnapshot{Name: settings.SellerName, TaxID: settings.SellerTaxID, PlannedProvider: settings.PlannedProvider})
	random := make([]byte, 16)
	if _, err = rand.Read(random); err != nil {
		return nil, err
	}
	requestNo := "INV-" + hex.EncodeToString(random)
	ordersJSON, _ := json.Marshal(orders)
	r, err := invoiceScanRequest(tx.QueryRowContext(ctx, `INSERT INTO invoice_requests(user_id,request_no,idempotency_key,payload_hash,title_snapshot,seller_snapshot,amount_fen,status,orders_snapshot) VALUES ($1,$2,$3,$4,$5::jsonb,$6::jsonb,$7,'pending_review',$8::jsonb) RETURNING `+invoiceRequestColumns, user, requestNo, in.IdempotencyKey, hash, string(titleJSON), string(sellerJSON), total, string(ordersJSON)).Scan)
	if err != nil {
		return nil, err
	}
	for _, a := range in.Sources {
		if _, err = tx.ExecContext(ctx, `INSERT INTO invoice_allocations(request_id,source_id,amount_fen) VALUES ($1,$2,$3)`, r.ID, a.SourceID, a.AmountFen); err != nil {
			return nil, err
		}
	}
	if err = invoiceAudit(ctx, tx, user, user, "request_created", r.ID, map[string]any{"amount_fen": total}); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return r, nil
}

func (s *InvoiceService) Requests(ctx context.Context, owner int64, limit, offset int) (*InvoiceList[InvoiceRequest], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if owner <= 0 {
		return nil, errInvoiceNotFound
	}
	return s.listRequests(ctx, owner, "", limit, offset)
}

func (s *InvoiceService) AdminRequests(ctx context.Context, actor, owner int64, status string, limit, offset int) (*InvoiceList[InvoiceRequest], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := invoiceRequireAdmin(ctx, s.db, actor); err != nil {
		return nil, err
	}
	return s.listRequests(ctx, owner, status, limit, offset)
}

func (s *InvoiceService) listRequests(ctx context.Context, owner int64, status string, limit, offset int) (*InvoiceList[InvoiceRequest], error) {
	limit, offset = invoicePage(limit, offset)
	rows, err := s.db.QueryContext(ctx, `SELECT `+invoiceRequestColumns+` FROM invoice_requests WHERE ($1::bigint=0 OR user_id=$1) AND ($2::text='' OR status=$2) ORDER BY id DESC LIMIT $3 OFFSET $4`, owner, status, limit+1, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &InvoiceList[InvoiceRequest]{Items: []InvoiceRequest{}}
	for rows.Next() {
		v, e := invoiceScanRequest(rows.Scan)
		if e != nil {
			return nil, e
		}
		out.Items = append(out.Items, *v)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(out.Items) > limit {
		out.HasMore = true
		out.Items = out.Items[:limit]
	}
	return out, nil
}

func (s *InvoiceService) Cancel(ctx context.Context, user, id int64) (*InvoiceRequest, error) {
	return s.changeRequest(ctx, user, id, false, "cancel", "")
}
func (s *InvoiceService) AdminCancel(ctx context.Context, actor, id int64, note string) (*InvoiceRequest, error) {
	return s.changeRequest(ctx, actor, id, true, "reject", note)
}

func (s *InvoiceService) changeRequest(ctx context.Context, actor, id int64, admin bool, decision, note string) (*InvoiceRequest, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	note = strings.TrimSpace(note)
	if len([]rune(note)) > 1000 || (admin && decision != "approve" && decision != "reject") || (admin && decision == "reject" && note == "") {
		return nil, invoiceBad("请填写有效审核意见，拒绝申请时必须说明原因")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	owner := actor
	if admin {
		if err = invoiceRequireAdmin(ctx, tx, actor); err != nil {
			return nil, err
		}
		err = tx.QueryRowContext(ctx, `SELECT user_id FROM invoice_requests WHERE id=$1`, id).Scan(&owner)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errInvoiceNotFound
		}
		if err != nil {
			return nil, err
		}
	}
	if err = invoiceLockOwner(ctx, tx, owner); err != nil {
		return nil, err
	}
	r, err := invoiceGetRequest(ctx, tx, id, owner, true)
	if err != nil {
		return nil, err
	}
	next := InvoiceCancelled
	if decision == "approve" {
		next = InvoiceApproved
	}
	if decision == "reject" {
		next = InvoiceRejected
	}
	if r.Status == next {
		return r, nil
	}
	if r.Status != InvoicePending && r.Status != InvoiceApproved {
		return nil, invoiceConflict("该申请已进入不可直接变更的状态；开具中或结果待确认的申请不能释放额度或自动重开")
	}
	if next == InvoiceApproved && r.Status != InvoicePending {
		return nil, invoiceConflict("仅待审核申请可以通过审核")
	}
	if next == InvoiceCancelled || next == InvoiceRejected {
		// Owner lock is held; release exactly the persisted allocations, never an
		// amount sent by the browser. Replays above do not release twice.
		rows, e := tx.QueryContext(ctx, `SELECT source_id,amount_fen FROM invoice_allocations WHERE request_id=$1 ORDER BY source_id`, id)
		if e != nil {
			return nil, e
		}
		allocations := []InvoiceAllocation{}
		for rows.Next() {
			var a InvoiceAllocation
			if e = rows.Scan(&a.SourceID, &a.AmountFen); e != nil {
				rows.Close()
				return nil, e
			}
			allocations = append(allocations, a)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return nil, e
		}
		for _, a := range allocations {
			var found int64
			e = tx.QueryRowContext(ctx, `UPDATE invoice_sources SET reserved_fen=reserved_fen-$1,updated_at=NOW() WHERE id=$2 AND user_id=$3 AND reserved_fen >= $1 RETURNING id`, a.AmountFen, a.SourceID, owner).Scan(&found)
			if e != nil {
				return nil, e
			}
		}
	}
	if admin {
		_, err = tx.ExecContext(ctx, `UPDATE invoice_requests SET status=$1,review_note=$2,reviewed_by=$3,reviewed_at=NOW(),updated_at=NOW() WHERE id=$4`, next, note, actor, id)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE invoice_requests SET status=$1,updated_at=NOW() WHERE id=$2`, next, id)
	}
	if err != nil {
		return nil, err
	}
	if err = invoiceAudit(ctx, tx, owner, actor, "request_"+next, id, map[string]any{"note": note}); err != nil {
		return nil, err
	}
	r, err = invoiceGetRequest(ctx, tx, id, owner, false)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return r, nil
}

// Manual records confirm an invoice already issued outside this application.
// This never calls a fiscal provider. Payment -> owner -> request -> source is
// the same lock order as Apply, so refunds and parallel clicks cannot overbook.
func (s *InvoiceService) Manual(ctx context.Context, actor, id int64, in InvoiceManualInput) (*InvoiceRequest, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	in.Note = strings.TrimSpace(in.Note)
	in.InvoiceNumber = strings.TrimSpace(in.InvoiceNumber)
	if len([]rune(in.Note)) > 1000 {
		return nil, invoiceBad("备注不能超过 1000 字")
	}
	if in.Decision == "reject" {
		return s.AdminCancel(ctx, actor, id, in.Note)
	}
	if in.Decision != "approve" && in.Decision != "issued" {
		return nil, invoiceBad("无效处理操作")
	}
	if in.Decision == "issued" {
		date, err := time.Parse("2006-01-02", in.InvoiceDate)
		today := time.Now().UTC().Add(8 * time.Hour).Format("2006-01-02")
		if err != nil || date.Year() < 2000 || in.InvoiceDate > today || in.InvoiceNumber == "" || len([]rune(in.InvoiceNumber)) > 100 || in.AmountFen <= 0 || in.AmountFen > invoiceMaxFen {
			return nil, invoiceBad("请填写真实发票号码、开票日期和已开票金额，日期不能晚于今天")
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = invoiceRequireAdmin(ctx, tx, actor); err != nil {
		return nil, err
	}
	var owner int64
	err = tx.QueryRowContext(ctx, `SELECT user_id FROM invoice_requests WHERE id=$1`, id).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errInvoiceNotFound
	}
	if err != nil {
		return nil, err
	}
	payments, err := invoiceLockPayments(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	if err = invoiceLockOwner(ctx, tx, owner); err != nil {
		return nil, err
	}
	r, err := invoiceGetRequest(ctx, tx, id, owner, true)
	if err != nil {
		return nil, err
	}
	if in.Decision == "issued" && r.Status == "issued" {
		if r.InvoiceNumber != in.InvoiceNumber || r.InvoiceDate != in.InvoiceDate || r.AmountFen != in.AmountFen {
			return nil, invoiceConflict("此申请已经登记开票，不能重复或覆盖")
		}
		if len(in.PDF) > 0 {
			if err = invoiceStorePDF(ctx, tx, actor, r, in.PDF); err != nil {
				return nil, err
			}
			if err = tx.Commit(); err != nil {
				return nil, err
			}
		}
		return r, nil
	}
	if in.Decision == "approve" && r.Status == "processing" {
		return r, nil
	}
	if in.Decision == "approve" && r.Status != InvoicePending && r.Status != InvoiceApproved {
		return nil, invoiceConflict("仅待审核申请可以审核通过")
	}
	if in.Decision == "issued" && r.Status != "processing" {
		return nil, invoiceConflict("请先审核通过，再登记已开票信息")
	}
	// Recording an actually issued invoice must remain possible after a later
	// refund. Recheck at approval (before offline issuance), never discard truth.
	if in.Decision == "approve" {
		settings, e := invoiceReadSettings(ctx, tx, true)
		if e != nil {
			return nil, e
		}
		if settings.SellerName == "" || settings.SellerTaxID == "" {
			return nil, invoiceBad("请先在开票设置填写真实销方名称和税号，再审核开票")
		}
		if err = invoiceVerifyOrderAmounts(r.Orders, payments); err != nil {
			return nil, err
		}
		seller, _ := json.Marshal(InvoiceSellerSnapshot{Name: settings.SellerName, TaxID: settings.SellerTaxID, PlannedProvider: settings.PlannedProvider})
		if _, err = tx.ExecContext(ctx, `UPDATE invoice_requests SET seller_snapshot=$1::jsonb WHERE id=$2`, string(seller), id); err != nil {
			return nil, err
		}
		eligibility, e := s.reconcileTx(ctx, tx, owner, payments)
		if e != nil {
			return nil, e
		}
		if eligibility.BlockedReason != "" {
			return nil, invoiceConflict(eligibility.BlockedReason)
		}
		_, err = tx.ExecContext(ctx, `UPDATE invoice_requests SET status='processing',review_note=$1,reviewed_by=$2,reviewed_at=NOW(),updated_at=NOW() WHERE id=$3`, in.Note, actor, id)
	} else {
		if err = invoiceValidatePDF(in.PDF); err != nil {
			return nil, err
		}
		if in.AmountFen != r.AmountFen {
			return nil, invoiceBad("登记金额必须与申请金额一致，请核对实际发票")
		}
		var duplicate bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM invoice_requests WHERE invoice_number=$1 AND seller_snapshot->>'tax_id'=$2 AND id<>$3 AND invoice_number<>'')`, in.InvoiceNumber, r.Seller.TaxID, id).Scan(&duplicate)
		if err != nil {
			return nil, err
		}
		if duplicate {
			return nil, invoiceConflict("此销方的发票号码已登记")
		}
		var allocated int64
		err = tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(amount_fen),0)::bigint FROM invoice_allocations WHERE request_id=$1`, id).Scan(&allocated)
		if err != nil {
			return nil, err
		}
		if allocated != r.AmountFen {
			return nil, invoiceConflict("申请分配台账不一致")
		}
		result, e := tx.ExecContext(ctx, `UPDATE invoice_sources s SET reserved_fen=s.reserved_fen-a.amount_fen,issued_fen=s.issued_fen+a.amount_fen,updated_at=NOW() FROM invoice_allocations a WHERE a.request_id=$1 AND a.source_id=s.id AND s.user_id=$2 AND s.reserved_fen>=a.amount_fen`, id, owner)
		if e != nil {
			return nil, e
		}
		affected, e := result.RowsAffected()
		if e != nil {
			return nil, e
		}
		var expected int64
		if e = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM invoice_allocations WHERE request_id=$1`, id).Scan(&expected); e != nil {
			return nil, e
		}
		if affected != expected || expected == 0 {
			return nil, invoiceConflict("开票占用台账不一致")
		}
		_, err = tx.ExecContext(ctx, `UPDATE invoice_requests SET status='issued',invoice_number=$1,invoice_date=$2,issued_by=$3,issued_at=NOW(),review_note=$4,updated_at=NOW() WHERE id=$5`, in.InvoiceNumber, in.InvoiceDate, actor, in.Note, id)
	}
	if err != nil {
		return nil, err
	}
	if in.Decision == "issued" {
		if err = invoiceStorePDF(ctx, tx, actor, r, in.PDF); err != nil {
			return nil, err
		}
		for _, order := range r.Orders {
			if _, err = tx.ExecContext(ctx, `INSERT INTO invoice_order_marks(order_id,user_id,amount_fen,invoice_number,invoice_date,note,marked_by) VALUES ($1,$2,$3,$4,$5,$6,$7)`, order.OrderID, owner, order.AmountFen, in.InvoiceNumber, in.InvoiceDate, "申请 "+r.RequestNo, actor); err != nil {
				return nil, err
			}
		}
	}
	if err = invoiceAudit(ctx, tx, owner, actor, "manual_"+in.Decision, id, in); err != nil {
		return nil, err
	}
	r, err = invoiceGetRequest(ctx, tx, id, owner, false)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return r, nil
}

// RegisterHistorical records only the invoice ledger, never wallet balance.
// It is one transaction so a failed insert cannot leave a reserved amount or a
// half-created application behind. Owner locking serializes it with Apply.
func (s *InvoiceService) RegisterHistorical(ctx context.Context, actor int64, in InvoiceHistoricalInput) (*InvoiceRequest, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if in.UserID <= 0 || !invoiceKeyPattern.MatchString(in.IdempotencyKey) {
		return nil, invoiceBad("请指定用户和有效的幂等键")
	}
	in.Title.ID = 0
	title, err := validateInvoiceTitle(in.Title)
	if err != nil {
		return nil, err
	}
	in.Title = title
	in.InvoiceNumber = strings.TrimSpace(in.InvoiceNumber)
	in.Note = strings.TrimSpace(in.Note)
	date, err := time.Parse("2006-01-02", in.InvoiceDate)
	if err != nil || date.Year() < 2000 || in.InvoiceDate > time.Now().UTC().Add(8*time.Hour).Format("2006-01-02") || in.InvoiceNumber == "" || len([]rune(in.InvoiceNumber)) > 100 || in.AmountFen <= 0 || in.AmountFen > invoiceMaxFen || in.Note == "" || len([]rune(in.Note)) > 980 {
		return nil, invoiceBad("请填写真实发票号码、日期、正数金额及充值核对备注")
	}
	raw, _ := json.Marshal(in)
	digest := sha256.Sum256(raw)
	hash := hex.EncodeToString(digest[:])
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = invoiceRequireAdmin(ctx, tx, actor); err != nil {
		return nil, err
	}
	payments, err := invoiceLockPayments(ctx, tx, in.UserID)
	if err != nil {
		return nil, err
	}
	if err = invoiceLockOwner(ctx, tx, in.UserID); err != nil {
		return nil, err
	}
	var existingID int64
	var existingHash string
	err = tx.QueryRowContext(ctx, `SELECT id,payload_hash FROM invoice_requests WHERE user_id=$1 AND idempotency_key=$2`, in.UserID, in.IdempotencyKey).Scan(&existingID, &existingHash)
	if err == nil {
		if existingHash != hash {
			return nil, invoiceConflict("该幂等键已用于不同登记")
		}
		return invoiceGetRequest(ctx, tx, existingID, in.UserID, false)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	settings, err := invoiceReadSettings(ctx, tx, true)
	if err != nil {
		return nil, err
	}
	if settings.SellerName == "" || !invoiceTaxPattern.MatchString(settings.SellerTaxID) {
		return nil, invoiceBad("请先填写真实销方名称和税号")
	}
	var duplicate bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM invoice_requests WHERE invoice_number=$1 AND seller_snapshot->>'tax_id'=$2)`, in.InvoiceNumber, settings.SellerTaxID).Scan(&duplicate)
	if err != nil {
		return nil, err
	}
	if duplicate {
		return nil, invoiceConflict("此销方的发票号码已登记，请勿重复标记")
	}
	eligibility, err := s.reconcileTx(ctx, tx, in.UserID, payments)
	if err != nil {
		return nil, err
	}
	if eligibility.BlockedReason != "" {
		return nil, invoiceConflict(eligibility.BlockedReason)
	}
	if in.AmountFen > eligibility.AvailableFen {
		return nil, invoiceConflict("已开票登记金额超过未占用的充值净实付，请先核对已有申请和退款")
	}
	var sourceID int64
	err = tx.QueryRowContext(ctx, `UPDATE invoice_sources SET issued_fen=issued_fen+$1,updated_at=NOW() WHERE user_id=$2 AND reference='recharge:balance' AND status='active' AND amount_fen-reserved_fen-issued_fen >= $1 RETURNING id`, in.AmountFen, in.UserID).Scan(&sourceID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, invoiceConflict("充值可开票额度不足")
	}
	if err != nil {
		return nil, err
	}
	titleJSON, _ := json.Marshal(in.Title)
	sellerJSON, _ := json.Marshal(InvoiceSellerSnapshot{Name: settings.SellerName, TaxID: settings.SellerTaxID, PlannedProvider: settings.PlannedProvider})
	random := make([]byte, 16)
	if _, err = rand.Read(random); err != nil {
		return nil, err
	}
	result, err := invoiceScanRequest(tx.QueryRowContext(ctx, `INSERT INTO invoice_requests(user_id,request_no,idempotency_key,payload_hash,title_snapshot,seller_snapshot,amount_fen,status,review_note,reviewed_by,reviewed_at,invoice_number,invoice_date,issued_by,issued_at) VALUES ($1,$2,$3,$4,$5::jsonb,$6::jsonb,$7,'issued',$8,$9,NOW(),$10,$11,$9,NOW()) RETURNING `+invoiceRequestColumns, in.UserID, "INV-H-"+hex.EncodeToString(random), in.IdempotencyKey, hash, string(titleJSON), string(sellerJSON), in.AmountFen, "历史已开票登记："+in.Note, actor, in.InvoiceNumber, in.InvoiceDate).Scan)
	if err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO invoice_allocations(request_id,source_id,amount_fen) VALUES ($1,$2,$3)`, result.ID, sourceID, in.AmountFen)
	if err != nil {
		return nil, err
	}
	if err = invoiceAudit(ctx, tx, in.UserID, actor, "historical_invoice_registered", result.ID, in); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return result, nil
}
