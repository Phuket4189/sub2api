package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"

	appErrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const accountDisplayOrderKey = "account_display_order"

// AccountDisplayOrderSQL is only for trusted SQL column identifiers, never request input.
// Display order lives separately from account priority and credentials.
func AccountDisplayOrderSQL(idColumn string) string {
	return "((SELECT value::jsonb FROM settings WHERE key = '" + accountDisplayOrderKey + "') ->> " + idColumn + "::text)::bigint"
}

type AccountDisplayOrderItem struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
}
type AccountDisplayOrder struct {
	Items    []AccountDisplayOrderItem `json:"items"`
	Revision string                    `json:"revision"`
}
type AccountDisplayOrderService struct{ db *sql.DB }

func NewAccountDisplayOrderService(db *sql.DB) *AccountDisplayOrderService {
	return &AccountDisplayOrderService{db: db}
}

type accountOrderQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func readAccountDisplayOrder(ctx context.Context, db accountOrderQuerier) (*AccountDisplayOrder, error) {
	rows, err := db.QueryContext(ctx, `SELECT id, name, platform FROM accounts WHERE deleted_at IS NULL ORDER BY `+AccountDisplayOrderSQL("accounts.id")+` ASC NULLS LAST, name ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &AccountDisplayOrder{Items: []AccountDisplayOrderItem{}}
	ids := []int64{}
	for rows.Next() {
		var item AccountDisplayOrderItem
		if err := rows.Scan(&item.ID, &item.Name, &item.Platform); err != nil {
			return nil, err
		}
		out.Items = append(out.Items, item)
		ids = append(ids, item.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(ids)
	out.Revision = fmt.Sprintf("%x", sha256.Sum256(raw))
	return out, nil
}
func (s *AccountDisplayOrderService) Get(ctx context.Context) (*AccountDisplayOrder, error) {
	return readAccountDisplayOrder(ctx, s.db)
}
func (s *AccountDisplayOrderService) Save(ctx context.Context, ids []int64, revision string) error {
	if len(ids) > 50000 || revision == "" {
		return appErrors.BadRequest("INVALID_ACCOUNT_ORDER", "Invalid account order")
	}
	positions := make(map[string]int, len(ids))
	for i, id := range ids {
		key := strconv.FormatInt(id, 10)
		if _, exists := positions[key]; exists || id <= 0 {
			return appErrors.BadRequest("INVALID_ACCOUNT_ORDER", "Account IDs must be unique positive numbers")
		}
		positions[key] = i
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Serialize reorder operations without touching account rows or scheduler caches.
	if _, err = tx.ExecContext(ctx, `INSERT INTO settings(key,value,updated_at) VALUES ($1,'{}',NOW()) ON CONFLICT (key) DO NOTHING`, accountDisplayOrderKey); err != nil {
		return err
	}
	var previous string
	if err = tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=$1 FOR UPDATE`, accountDisplayOrderKey).Scan(&previous); err != nil {
		return err
	}
	current, err := readAccountDisplayOrder(ctx, tx)
	if err != nil {
		return err
	}
	if current.Revision != revision {
		return appErrors.Conflict("ACCOUNT_ORDER_CHANGED", "Account list changed. Reload before saving.")
	}
	if len(ids) != len(current.Items) {
		return appErrors.BadRequest("INVALID_ACCOUNT_ORDER", "Include every account exactly once")
	}
	for _, item := range current.Items {
		if _, ok := positions[strconv.FormatInt(item.ID, 10)]; !ok {
			return appErrors.BadRequest("INVALID_ACCOUNT_ORDER", "Include every account exactly once")
		}
	}
	raw, err := json.Marshal(positions)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE settings SET value=$1, updated_at=NOW() WHERE key=$2`, string(raw), accountDisplayOrderKey); err != nil {
		return err
	}
	return tx.Commit()
}
