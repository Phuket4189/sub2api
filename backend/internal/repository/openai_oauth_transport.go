package repository

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

func validateLockedOAuthTransportUpdates(ctx context.Context, exec sqlExecutor, ids []int64, updates map[string]any) error {
	rows, err := exec.QueryContext(ctx, `SELECT platform,type,parent_account_id,credentials,extra FROM accounts WHERE id=ANY($1) AND deleted_at IS NULL ORDER BY id FOR NO KEY UPDATE`, pq.Array(ids))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var a service.Account
		var parentID sql.NullInt64
		var credentials, extra []byte
		if err := rows.Scan(&a.Platform, &a.Type, &parentID, &credentials, &extra); err != nil {
			return err
		}
		if parentID.Valid {
			a.ParentAccountID = &parentID.Int64
		}
		if len(credentials) > 0 {
			if err := json.Unmarshal(credentials, &a.Credentials); err != nil {
				return err
			}
		}
		if len(extra) > 0 {
			if err := json.Unmarshal(extra, &a.Extra); err != nil {
				return err
			}
		}
		if err := service.ValidateOpenAIOAuthTransportUpdates(&a, updates); err != nil {
			return err
		}
	}
	return rows.Err()
}
