package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"

	"github.com/gin-gonic/gin"
)

func parseIntakeDelete(raw []byte) (int64, bool) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return 0, false
	}
	var id int64
	var action bool
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return 0, false
		}
		v, err := d.Token()
		if err != nil {
			return 0, false
		}
		switch key {
		case "intake_action":
			if action || v != "delete" {
				return 0, false
			}
			action = true
		case "intake_id":
			n, ok := v.(json.Number)
			if id != 0 || !ok {
				return 0, false
			}
			id, err = n.Int64()
			if err != nil || id <= 0 {
				return 0, false
			}
		default:
			return 0, false
		}
	}
	t, err = d.Token()
	if err != nil || t != json.Delim('}') {
		return 0, false
	}
	_, err = d.Token()
	return id, err == io.EOF && action && id > 0
}

const deleteGuardSQL = `SELECT EXISTS(SELECT 1 FROM public.accountdesk_platform_jobs WHERE owner_id=$1 AND intake_id=$2 AND expires_at>now() AND status IN ('logging_in','awaiting_verification','challenge_required','ready','creating_admin_key')) OR EXISTS(SELECT 1 FROM public.accountdesk_platform_issuance WHERE owner_id=$1 AND intake_id=$2)`

func deletePrivateIntake(ctx context.Context, db *sql.DB, owner, id int64) denial {
	failed := denial{503, "INTAKE_UNAVAILABLE"}
	busy := denial{409, "INTAKE_IN_USE"}
	if db == nil || owner < 1 {
		return failed
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return failed
	}
	defer tx.Rollback()
	var found int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM public.account_desk_intake WHERE owner_id=$1 AND id=$2 FOR UPDATE`, owner, id).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return denial{404, "INTAKE_NOT_FOUND"}
	}
	if err != nil {
		return failed
	}
	// Workers hold the matching session lock through asynchronous work. Never wait
	// for it while holding the intake row lock.
	var locked, inUse bool
	if err = tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock($1)`, platformLock).Scan(&locked); err != nil {
		return failed
	}
	if !locked {
		return busy
	}
	if err = tx.QueryRowContext(ctx, deleteGuardSQL, owner, id).Scan(&inUse); err != nil {
		return failed
	}
	if inUse {
		return busy
	}
	err = tx.QueryRowContext(ctx, `DELETE FROM public.account_desk_intake WHERE owner_id=$1 AND id=$2 RETURNING id`, owner, id).Scan(&found)
	if err != nil || found != id || tx.Commit() != nil {
		return failed
	}
	return denial{}
}

func (s *runtimeHTTP) deleteIntake(c *gin.Context, raw []byte) {
	id, ok := parseIntakeDelete(raw)
	if !ok {
		reject(c.Writer, denial{400, "INVALID_INTAKE"})
		return
	}
	if d := deletePrivateIntake(c.Request.Context(), s.auditDB, c.GetInt64("platform.owner"), id); d.status != 0 {
		reject(c.Writer, d)
		return
	}
	reply(c.Writer, 200, gin.H{"code": 0, "data": gin.H{"deleted_id": id}})
}
