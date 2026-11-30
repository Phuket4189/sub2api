package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

const BalanceGrantLimit = 10000

var grantNumber = regexp.MustCompile(`^-?[0-9]{1,12}(\.[0-9]{1,8})?$`)
var ErrBalanceGrantPreview = infraerrors.Conflict("BALANCE_GRANT_PREVIEW_INVALID", "预览不存在、已过期或筛选对象发生变化，请重新预览")
var ErrBalanceGrantConfirm = infraerrors.BadRequest("BALANCE_GRANT_CONFIRM_REQUIRED", "请核对并确认本次发放人数和总金额")

type BalanceGrantFilters struct {
	Search           string     `json:"search"`
	Status           string     `json:"status"`
	Role             string     `json:"role"`
	BalanceMin       string     `json:"balance_min"`
	BalanceMax       string     `json:"balance_max"`
	RegisteredAfter  *time.Time `json:"registered_after"`
	RegisteredBefore *time.Time `json:"registered_before"`
	ActiveAfter      *time.Time `json:"active_after"`
	ActiveBefore     *time.Time `json:"active_before"`
	GroupID          int64      `json:"group_id"`
	ExcludeIDs       []int64    `json:"exclude_ids"`
}
type BalanceGrantRequest struct {
	Filters BalanceGrantFilters `json:"filters"`
	Amount  string              `json:"amount"`
	Notes   string              `json:"notes"`
}
type BalanceGrantCandidate struct {
	ID        int64     `json:"id"`
	Email     string    `json:"email"`
	Username  string    `json:"username"`
	Role      string    `json:"role"`
	Status    string    `json:"status"`
	Balance   string    `json:"balance"`
	CreatedAt time.Time `json:"created_at"`
	ActiveAt  time.Time `json:"active_at"`
}
type BalanceGrantPreview struct {
	PreviewID  string                  `json:"preview_id"`
	Amount     string                  `json:"amount"`
	Total      string                  `json:"total"`
	Notes      string                  `json:"notes"`
	Count      int                     `json:"count"`
	Candidates []BalanceGrantCandidate `json:"candidates"`
	ExpiresAt  time.Time               `json:"expires_at"`
	ServerTime time.Time               `json:"server_time"`
}
type BalanceGrantResult struct {
	PreviewID   string    `json:"preview_id"`
	Count       int       `json:"count"`
	Amount      string    `json:"amount"`
	Total       string    `json:"total"`
	CompletedAt time.Time `json:"completed_at"`
	Replayed    bool      `json:"replayed"`
}
type BalanceGrantHistory struct {
	BalanceGrantResult
	ActorID int64  `json:"actor_id"`
	Notes   string `json:"notes"`
}
type AdminBalanceGrantService struct {
	db          *sql.DB
	invalidator APIKeyAuthCacheInvalidator
	billing     *BillingCacheService
}

func NewAdminBalanceGrantService(db *sql.DB, invalidator APIKeyAuthCacheInvalidator, billing *BillingCacheService) *AdminBalanceGrantService {
	return &AdminBalanceGrantService{db: db, invalidator: invalidator, billing: billing}
}
func grantBad(message string) error { return infraerrors.BadRequest("INVALID_BALANCE_GRANT", message) }
func grantAmount(raw string) (decimal.Decimal, error) {
	if !grantNumber.MatchString(raw) {
		return decimal.Zero, grantBad("金额须为普通十进制数，最多保留 8 位小数")
	}
	d, err := decimal.NewFromString(raw)
	if err != nil || !d.IsPositive() || d.GreaterThan(decimal.NewFromInt(1000000)) {
		return decimal.Zero, grantBad("每人发放金额须大于 0 且不超过 1000000")
	}
	return d, nil
}
func grantPredicate(f BalanceGrantFilters, actor *UserCleanupActor) (string, []any, error) {
	if f.Role == "" {
		f.Role = "user"
	}
	if f.Status == "" {
		f.Status = "active"
	}
	if f.Role != "user" && f.Role != "admin" && f.Role != "all" {
		return "", nil, grantBad("无效的用户角色")
	}
	if f.Role != "user" && actor.Role != "super_admin" {
		return "", nil, ErrUserCleanupForbidden
	}
	if f.Status != "active" && f.Status != "disabled" && f.Status != "all" {
		return "", nil, grantBad("无效的账号状态")
	}
	if len(f.Search) > 200 || len(f.ExcludeIDs) > BalanceGrantLimit || f.GroupID < 0 {
		return "", nil, grantBad("筛选条件超出允许范围")
	}
	for _, id := range f.ExcludeIDs {
		if id <= 0 {
			return "", nil, grantBad("排除用户 ID 必须为正整数")
		}
	}
	for _, pair := range [][2]*time.Time{{f.RegisteredAfter, f.RegisteredBefore}, {f.ActiveAfter, f.ActiveBefore}} {
		if pair[0] != nil && pair[1] != nil && pair[0].After(*pair[1]) {
			return "", nil, grantBad("开始时间不能晚于结束时间")
		}
	}
	for _, v := range []string{f.BalanceMin, f.BalanceMax} {
		if v != "" && !grantNumber.MatchString(v) {
			return "", nil, grantBad("余额范围最多支持 8 位小数")
		}
	}
	if f.BalanceMin != "" && f.BalanceMax != "" {
		a, _ := decimal.NewFromString(f.BalanceMin)
		b, _ := decimal.NewFromString(f.BalanceMax)
		if a.GreaterThan(b) {
			return "", nil, grantBad("最低余额不能大于最高余额")
		}
	}
	q := " WHERE u.deleted_at IS NULL"
	args := []any{}
	add := func(fragment string, value any) {
		args = append(args, value)
		q += strings.ReplaceAll(fragment, "?", fmt.Sprintf("$%d", len(args)))
	}
	if f.Role == "user" {
		q += " AND u.role='user'"
	} else if f.Role == "admin" {
		q += " AND u.role IN ('admin','super_admin')"
	}
	if f.Status != "all" {
		add(" AND u.status=?", f.Status)
	}
	if strings.TrimSpace(f.Search) != "" {
		add(" AND (strpos(lower(u.email),lower(?))>0 OR strpos(lower(u.username),lower(?))>0 OR u.id::text=?)", strings.TrimSpace(f.Search))
	}
	if f.BalanceMin != "" {
		add(" AND u.balance>=?::numeric", f.BalanceMin)
	}
	if f.BalanceMax != "" {
		add(" AND u.balance<=?::numeric", f.BalanceMax)
	}
	if f.RegisteredAfter != nil {
		add(" AND u.created_at>=?", *f.RegisteredAfter)
	}
	if f.RegisteredBefore != nil {
		add(" AND u.created_at<=?", *f.RegisteredBefore)
	}
	if f.ActiveAfter != nil {
		add(" AND COALESCE(u.last_active_at,u.last_login_at,u.created_at)>=?", *f.ActiveAfter)
	}
	if f.ActiveBefore != nil {
		add(" AND COALESCE(u.last_active_at,u.last_login_at,u.created_at)<=?", *f.ActiveBefore)
	}
	if f.GroupID > 0 {
		add(" AND (EXISTS (SELECT 1 FROM api_keys k WHERE k.user_id=u.id AND k.group_id=? AND k.deleted_at IS NULL) OR EXISTS (SELECT 1 FROM user_subscriptions s WHERE s.user_id=u.id AND s.group_id=? AND s.deleted_at IS NULL AND s.status='active' AND s.expires_at>NOW()))", f.GroupID)
	}
	if len(f.ExcludeIDs) > 0 {
		add(" AND NOT(u.id=ANY(?))", pq.Array(f.ExcludeIDs))
	}
	return q, args, nil
}
func grantCandidates(ctx context.Context, q userCleanupQuerier, f BalanceGrantFilters, actor *UserCleanupActor, ids []int64) ([]BalanceGrantCandidate, error) {
	predicate, args, err := grantPredicate(f, actor)
	if err != nil {
		return nil, err
	}
	if ids != nil {
		args = append(args, pq.Array(ids))
		predicate += fmt.Sprintf(" AND u.id=ANY($%d)", len(args))
	}
	rows, err := q.QueryContext(ctx, `SELECT u.id,u.email,COALESCE(u.username,''),u.role,u.status,u.balance::text,u.created_at,COALESCE(u.last_active_at,u.last_login_at,u.created_at) FROM users u`+predicate+fmt.Sprintf(" ORDER BY u.id LIMIT %d", BalanceGrantLimit+1), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BalanceGrantCandidate, 0)
	for rows.Next() {
		var c BalanceGrantCandidate
		if err := rows.Scan(&c.ID, &c.Email, &c.Username, &c.Role, &c.Status, &c.Balance, &c.CreatedAt, &c.ActiveAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) > BalanceGrantLimit {
		return nil, grantBad("单次最多发放 10000 人，请缩小筛选范围")
	}
	return out, nil
}
func (s *AdminBalanceGrantService) Preview(ctx context.Context, actorID int64, req BalanceGrantRequest) (*BalanceGrantPreview, error) {
	amount, err := grantAmount(req.Amount)
	if err != nil {
		return nil, err
	}
	req.Notes = strings.TrimSpace(req.Notes)
	if req.Notes == "" || len([]rune(req.Notes)) > 300 {
		return nil, grantBad("请填写发放备注，最多 300 字")
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	actor, err := cleanupActor(ctx, tx, actorID)
	if err != nil {
		return nil, err
	}
	candidates, err := grantCandidates(ctx, tx, req.Filters, actor, nil)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(candidates))
	for i, c := range candidates {
		ids[i] = c.ID
	}
	out := &BalanceGrantPreview{PreviewID: uuid.NewString(), Amount: amount.StringFixed(8), Total: amount.Mul(decimal.NewFromInt(int64(len(ids)))).StringFixed(8), Notes: req.Notes, Count: len(ids), Candidates: candidates}
	filters, _ := json.Marshal(req.Filters)
	snapshot, _ := json.Marshal(candidates)
	err = tx.QueryRowContext(ctx, `INSERT INTO admin_balance_grants(id,actor_user_id,filters,amount,notes,candidate_ids,candidate_snapshot) VALUES($1,$2,$3::jsonb,$4,$5,$6,$7::jsonb) RETURNING expires_at,NOW()`, out.PreviewID, actorID, string(filters), out.Amount, req.Notes, pq.Array(ids), string(snapshot)).Scan(&out.ExpiresAt, &out.ServerTime)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}
func (s *AdminBalanceGrantService) Execute(ctx context.Context, actorID int64, id string, confirmed bool, count int, total string, audit UserCleanupAuditContext) (*BalanceGrantResult, error) {
	if _, err := uuid.Parse(id); err != nil {
		return nil, ErrBalanceGrantPreview
	}
	if !confirmed || count < 1 || count > BalanceGrantLimit {
		return nil, ErrBalanceGrantConfirm
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SET LOCAL lock_timeout='10s'`); err != nil {
		return nil, err
	}
	actor, err := cleanupActor(ctx, tx, actorID)
	if err != nil {
		return nil, err
	}
	var ids pq.Int64Array
	var filterJSON, cached []byte
	var amountRaw, notes string
	var valid bool
	err = tx.QueryRowContext(ctx, `SELECT candidate_ids,filters,amount::text,notes,result,expires_at>NOW() FROM admin_balance_grants WHERE id=$1 AND actor_user_id=$2 FOR UPDATE`, id, actorID).Scan(&ids, &filterJSON, &amountRaw, &notes, &cached, &valid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrBalanceGrantPreview
	}
	if err != nil {
		return nil, err
	}
	amount, err := grantAmount(amountRaw)
	if err != nil {
		return nil, err
	}
	expected := amount.Mul(decimal.NewFromInt(int64(len(ids)))).StringFixed(8)
	if count != len(ids) || total != expected {
		return nil, ErrBalanceGrantConfirm
	}
	if len(cached) > 0 {
		var out BalanceGrantResult
		if err = json.Unmarshal(cached, &out); err != nil {
			return nil, err
		}
		out.Replayed = true
		return &out, nil
	}
	if !valid {
		return nil, ErrBalanceGrantPreview
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM users WHERE id=ANY($1) ORDER BY id FOR UPDATE`, ids)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var uid int64
		if err = rows.Scan(&uid); err != nil {
			rows.Close()
			return nil, err
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	var filters BalanceGrantFilters
	if err = json.Unmarshal(filterJSON, &filters); err != nil {
		return nil, err
	}
	current, err := grantCandidates(ctx, tx, filters, actor, ids)
	if err != nil {
		return nil, err
	}
	if len(current) != len(ids) {
		return nil, ErrBalanceGrantPreview
	}
	// All writes are atomic, including user-visible adjustment history and the replay result.
	_, err = tx.ExecContext(ctx, `INSERT INTO admin_balance_grant_entries(grant_id,user_id,amount,balance_before,balance_after) SELECT $1,id,$2::numeric,balance,balance+$2::numeric FROM users WHERE id=ANY($3)`, id, amountRaw, ids)
	if err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE users SET balance=balance+$1::numeric,updated_at=NOW() WHERE id=ANY($2)`, amountRaw, ids)
	if err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO redeem_codes(code,type,value,status,used_by,used_at,notes,created_at,validity_days) SELECT md5($1||':'||id::text),'admin_balance',$2::numeric,'used',id,NOW(),$3,NOW(),30 FROM users WHERE id=ANY($4)`, id, amountRaw, "批量赠送 / "+id+" / "+notes, ids)
	if err != nil {
		return nil, err
	}
	// This is a promotional credit: no cash-recharge total or affiliate rebate is generated.
	_, err = tx.ExecContext(ctx, `INSERT INTO auth_cache_invalidation_outbox(cache_key) SELECT COALESCE(NULLIF(key_hash,''),encode(sha256(convert_to(key,'UTF8')),'hex')) FROM api_keys WHERE user_id=ANY($1) AND deleted_at IS NULL AND (COALESCE(key,'')<>'' OR COALESCE(key_hash,'')<>'')`, ids)
	if err != nil {
		return nil, err
	}
	out := &BalanceGrantResult{PreviewID: id, Count: len(ids), Amount: amountRaw, Total: expected}
	if err = tx.QueryRowContext(ctx, `SELECT NOW()`).Scan(&out.CompletedAt); err != nil {
		return nil, err
	}
	if err = cleanupWriteAudit(ctx, tx, actor, "admin.tools.balance_grant", audit, map[string]any{"grant_id": id, "count": len(ids), "amount": amountRaw, "total": expected, "user_ids": ids, "notes": notes}); err != nil {
		return nil, err
	}
	result, _ := json.Marshal(out)
	if _, err = tx.ExecContext(ctx, `UPDATE admin_balance_grants SET completed_at=NOW(),result=$2::jsonb WHERE id=$1`, id, string(result)); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	go s.invalidate(ids)
	return out, nil
}
func (s *AdminBalanceGrantService) invalidate(ids []int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, id := range ids {
		if s.invalidator != nil {
			s.invalidator.InvalidateAuthCacheByUserID(ctx, id)
		}
		if s.billing != nil {
			_ = s.billing.InvalidateUserBalance(ctx, id)
		}
	}
}
func (s *AdminBalanceGrantService) History(ctx context.Context, actorID int64) ([]BalanceGrantHistory, error) {
	actor, err := cleanupActor(ctx, s.db, actorID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT actor_user_id,notes,result FROM admin_balance_grants WHERE completed_at IS NOT NULL AND (actor_user_id=$1 OR $2='super_admin') ORDER BY completed_at DESC LIMIT 50`, actorID, actor.Role)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BalanceGrantHistory, 0)
	for rows.Next() {
		var h BalanceGrantHistory
		var data []byte
		if err = rows.Scan(&h.ActorID, &h.Notes, &data); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(data, &h.BalanceGrantResult); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
