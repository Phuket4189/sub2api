package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/lib/pq"
	"io"
	"net/http"
)

// Additive extension: the old desk can keep serving from the same private DB.
const ledgerDDL = `ALTER TABLE public.account_desk_intake ADD COLUMN IF NOT EXISTS oauth_row_id BIGINT CHECK(oauth_row_id > 0);
CREATE UNIQUE INDEX IF NOT EXISTS accountdesk_intake_receipt_uq ON public.account_desk_intake(owner_id,oauth_row_id) WHERE oauth_row_id IS NOT NULL;
ALTER TABLE public.account_desk_intake
  ADD COLUMN IF NOT EXISTS recharge_cards INTEGER CHECK (recharge_cards IS NULL OR recharge_cards >= 0),
  ADD COLUMN IF NOT EXISTS stock_status TEXT NOT NULL DEFAULT 'in_stock',
  ADD COLUMN IF NOT EXISTS cost_cents BIGINT,
  ADD COLUMN IF NOT EXISTS revenue_cents BIGINT,
  ADD COLUMN IF NOT EXISTS admin_note TEXT NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS quota_5h_percent DOUBLE PRECISION,
  ADD COLUMN IF NOT EXISTS quota_7d_percent DOUBLE PRECISION,
  ADD COLUMN IF NOT EXISTS quota_checked_at TIMESTAMPTZ,
  ADD COLUMN IF NOT EXISTS admin_key_count INTEGER NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS project_key_count INTEGER NOT NULL DEFAULT 0;`

// ledgerReady checks every column the current binary needs. A missing v2
// column makes the process fail readiness instead of serving half a schema.
const ledgerReady = `SELECT
  (SELECT count(*) FROM pg_attribute WHERE attrelid='public.account_desk_intake'::regclass AND NOT attisdropped
     AND attname IN ('oauth_row_id','recharge_cards','stock_status','cost_cents','revenue_cents',
                     'admin_note','quota_5h_percent','quota_7d_percent','quota_checked_at',
                     'admin_key_count','project_key_count')) = 11
  AND to_regclass('public.accountdesk_intake_receipt_uq') IS NOT NULL`

func ensureLedger(ctx context.Context, tx *sql.Tx) error {
	var ok bool
	if err := tx.QueryRowContext(ctx, ledgerReady).Scan(&ok); err != nil {
		return errors.New("private ledger preflight failed")
	}
	if ok {
		return nil
	}
	if _, err := tx.ExecContext(ctx, ledgerDDL); err != nil {
		return errors.New("private ledger extension failed")
	}
	return nil
}

var errLinkConflict = errors.New("unavailable receipt link")

func persistLink(db *sql.DB) func(context.Context, int64, int64, int64) error {
	return func(ctx context.Context, owner, intake, oauth int64) error {
		// Both references are owner-scoped. Replaying a link cannot replace an existing receipt.
		res, err := db.ExecContext(ctx, `UPDATE public.account_desk_intake SET oauth_row_id=$3 WHERE owner_id=$1 AND id=$2 AND (oauth_row_id IS NULL OR oauth_row_id=$3)`, owner, intake, oauth)
		if err != nil {
			var pg *pq.Error
			if errors.As(err, &pg) && pg.Code == "23505" {
				return errLinkConflict
			}
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return errLinkConflict
		}
		return nil
	}
}

func (s *runtimeHTTP) linkReceipt(c *gin.Context) {
	var in struct {
		Intake int64 `json:"intake_id"`
		OAuth  int64 `json:"oauth_row_id"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 512))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(&struct{}{}) != io.EOF || in.Intake < 1 || in.OAuth < 1 {
		reject(c.Writer, denial{400, "INVALID_LINK"})
		return
	}
	v, _ := c.Get("desk.receipts")
	receipts, _ := v.(map[int64]bool)
	actor, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || !receipts[in.OAuth] {
		reject(c.Writer, forbidden)
		return
	}
	if s.link == nil {
		reject(c.Writer, unavailable)
		return
	}
	err := s.link(c.Request.Context(), actor.UserID, in.Intake, in.OAuth)
	if errors.Is(err, errLinkConflict) {
		reject(c.Writer, denial{409, "LINK_CONFLICT"})
		return
	}
	if err != nil {
		reject(c.Writer, unavailable)
		return
	}
	reply(c.Writer, 200, gin.H{"code": 0, "data": gin.H{"linked": true}})
}
