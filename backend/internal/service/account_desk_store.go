package service

import (
	"context"
	"database/sql"
	"errors"

	dbent "github.com/Wei-Shaw/sub2api/ent"
)

type entAccountDeskStore struct{ client *dbent.Client }

func NewEntAccountDeskStore(client *dbent.Client) AccountDeskStore {
	if client == nil {
		return nil
	}
	return &entAccountDeskStore{client}
}

const deskPublicColumns = `id,name,status,published_account_id,checked_at,error_code`

func (d *AccountDeskRow) scanArgs() []any {
	return []any{&d.ID, &d.Name, &d.Status, &d.PublishedAccountID, &d.CheckedAt, &d.ErrorCode}
}

func (s *entAccountDeskStore) list(ctx context.Context, owner int64) ([]AccountDeskRow, error) {
	rows, e := s.client.QueryContext(ctx, `SELECT `+deskPublicColumns+` FROM account_desk_entries WHERE owner_id=$1 ORDER BY id DESC`, owner)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []AccountDeskRow{}
	for rows.Next() {
		var d AccountDeskRow
		if e = rows.Scan(d.scanArgs()...); e != nil {
			return nil, e
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func deskScanOne(rows *sql.Rows, args ...any) error {
	defer rows.Close()
	if !rows.Next() {
		if e := rows.Err(); e != nil {
			return e
		}
		return sql.ErrNoRows
	}
	if e := rows.Scan(args...); e != nil {
		return e
	}
	return rows.Close()
}

func (s *entAccountDeskStore) stage(ctx context.Context, d deskEntry) (*AccountDeskRow, error) {
	var rows *sql.Rows
	var e error
	if d.ID == 0 {
		rows, e = s.client.QueryContext(ctx, `INSERT INTO account_desk_entries(owner_id,name,identity_hash,status,ciphertext) VALUES($1,$2,$3,'staged',$4) ON CONFLICT (identity_hash) DO NOTHING RETURNING `+deskPublicColumns, d.owner, d.Name, d.identity, d.ciphertext)
	} else {
		rows, e = s.client.QueryContext(ctx, `UPDATE account_desk_entries SET name=$2,status='staged',error_code='',checked_at=NULL,ciphertext=$4,revision=revision+1 WHERE owner_id=$1 AND identity_hash=$3 AND id=$5 AND published_account_id IS NULL RETURNING `+deskPublicColumns, d.owner, d.Name, d.identity, d.ciphertext, d.ID)
	}
	if e != nil {
		return nil, e
	}
	e = deskScanOne(rows, d.scanArgs()...)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, deskConflict
	}
	if e != nil {
		return nil, e
	}
	return &d.AccountDeskRow, nil
}

func (s *entAccountDeskStore) mutate(ctx context.Context, owner, id int64, fn func(context.Context, *deskEntry) error) (*AccountDeskRow, error) {
	tx, e := s.client.Tx(ctx)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	c := tx.Client()
	ctx = dbent.NewTxContext(ctx, tx)
	rows, e := c.QueryContext(ctx, `SELECT `+deskPublicColumns+`,identity_hash,ciphertext,revision FROM account_desk_entries WHERE owner_id=$1 AND id=$2 FOR UPDATE`, owner, id)
	if e != nil {
		return nil, e
	}
	d := deskEntry{owner: owner}
	e = deskScanOne(rows, append(d.scanArgs(), &d.identity, &d.ciphertext, &d.revision)...)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, deskNotFound
	}
	if e != nil {
		return nil, e
	}
	receipt := d.PublishedAccountID != nil
	if e = fn(ctx, &d); e != nil {
		return nil, e
	}
	if !receipt {
		result, e := c.ExecContext(ctx, `UPDATE account_desk_entries SET status=$3,error_code=$4,ciphertext=$5,published_account_id=$6,checked_at=$7,revision=revision+1 WHERE owner_id=$1 AND id=$2`, owner, id, d.Status, d.ErrorCode, d.ciphertext, d.PublishedAccountID, d.CheckedAt)
		if e != nil {
			return nil, e
		}
		n, e := result.RowsAffected()
		if e != nil || n != 1 {
			return nil, deskUnavailable
		}
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	return &d.AccountDeskRow, nil
}

func (s *entAccountDeskStore) guardCreation(ctx context.Context, t *OpenAITokenInfo) error {
	tx := dbent.TxFromContext(ctx)
	if tx == nil {
		return deskUnavailable
	}
	c := tx.Client()
	// Legacy account writers do not take identity locks. Serialize the existence check with
	// all account mutations for the short local create transaction; fail on contention.
	if _, e := c.ExecContext(ctx, `LOCK TABLE accounts IN SHARE ROW EXCLUSIVE MODE NOWAIT`); e != nil {
		return deskConflict
	}
	rows, e := c.QueryContext(ctx, `SELECT EXISTS(SELECT 1 FROM accounts WHERE deleted_at IS NULL AND platform='openai' AND type='oauth' AND parent_account_id IS NULL AND (
   credentials->>'chatgpt_account_id'=$1 OR credentials->>'chatgpt_user_id'=$2 OR ($3<>'' AND lower(credentials->>'email')=lower($3))
 ))`, t.ChatGPTAccountID, t.ChatGPTUserID, t.Email)
	if e != nil {
		return e
	}
	var exists bool
	if e = deskScanOne(rows, &exists); e != nil {
		return e
	}
	if exists {
		return deskConflict
	}
	return nil
}
