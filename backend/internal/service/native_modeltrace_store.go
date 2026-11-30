package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	mt "github.com/Wei-Shaw/sub2api/internal/service/native_modeltrace"
)

type nativeModelTraceSchedulerRepository interface {
	NativeModelTraceEnqueue(context.Context, *sql.Tx, int64) error
	NativeModelTraceSync(context.Context, int64)
}

var nativeAttributionRunID = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,160}$`)

func nativeDigest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
func nativeToolConfig(ctx context.Context, db *sql.DB, key string) ([]byte, int64, error) {
	var raw []byte
	var revision int64
	e := db.QueryRowContext(ctx, `SELECT config,revision FROM native_tool_settings WHERE tool_key=$1`, key).Scan(&raw, &revision)
	return raw, revision, e
}
func nativeSaveToolConfig(ctx context.Context, db *sql.DB, key string, raw []byte) error {
	result, e := db.ExecContext(ctx, `UPDATE native_tool_settings SET config=$2::jsonb,revision=revision+CASE WHEN config IS DISTINCT FROM $2::jsonb THEN 1 ELSE 0 END,updated_at=NOW() WHERE tool_key=$1`, key, string(raw))
	if e != nil {
		return e
	}
	n, e := result.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return errors.New("native tool settings are not initialized")
	}
	return nil
}
func nativeLockedConfig(ctx context.Context, tx *sql.Tx, hash string, account int64, model string, requirePause ...bool) (int64, error) {
	var raw []byte
	var revision int64
	e := tx.QueryRowContext(ctx, `SELECT config,revision FROM native_tool_settings WHERE tool_key='modeltrace' FOR UPDATE`).Scan(&raw, &revision)
	if e != nil {
		return 0, e
	}
	c, e := mt.Parse(raw)
	if e != nil || !c.Enabled || mt.ConfigHash(c) != hash || (len(requirePause) > 0 && requirePause[0] && c.Action != "pause") {
		return 0, errors.New("attribution configuration changed")
	}
	for _, a := range c.Accounts {
		if a.ID == account && (model == "" || a.Model == model) {
			return revision, nil
		}
	}
	return 0, errors.New("account is outside attribution scope")
}
func nativeLockedIdentity(ctx context.Context, tx *sql.Tx, id int64) (string, error) {
	var raw string
	e := tx.QueryRowContext(ctx, `SELECT jsonb_build_object('credentials',credentials,'extra',extra,'platform',platform,'type',type,'proxy',proxy_id,'schedulable',schedulable,'status',status,'revision',native_modeltrace_schedule_revision)::text FROM accounts WHERE id=$1 AND deleted_at IS NULL AND platform='openai' AND type='oauth' AND status='active' AND schedulable=TRUE AND parent_account_id IS NULL AND COALESCE(extra->'openai_excel_bps','false'::jsonb)!='true'::jsonb FOR UPDATE`, id).Scan(&raw)
	return nativeDigest(raw), e
}
func (s *NativeModelTraceService) claim(ctx context.Context, r *mt.ProbeAccountRequest) error {
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	revision, e := nativeLockedConfig(ctx, tx, r.ConfigHash, r.AccountId, r.Model)
	if e != nil {
		return e
	}
	identity, e := nativeLockedIdentity(ctx, tx, r.AccountId)
	if e != nil {
		return e
	}
	result, e := tx.ExecContext(ctx, `INSERT INTO native_modeltrace_runs(run_id,account_id,model,config_hash,config_revision,prompt_hash,identity_hash)VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(run_id)DO NOTHING`, r.RunId, r.AccountId, r.Model, r.ConfigHash, revision, nativeDigest(r.Prompt), identity)
	if e != nil {
		return e
	}
	n, e := result.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return errors.New("probe already claimed; request will not be replayed")
	}
	return tx.Commit()
}
func (s *NativeModelTraceService) PauseAccount(ctx context.Context, r *mt.PauseAccountRequest) (*mt.PauseAccountResponse, error) {
	if r == nil || r.AccountId <= 0 || !nativeAttributionRunID.MatchString(r.RunId) || !strings.HasSuffix(r.RunId, "-3") {
		return nil, errors.New("complete three-challenge run required")
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	revision, e := nativeLockedConfig(ctx, tx, r.ConfigHash, r.AccountId, "", true)
	if e != nil {
		return nil, e
	}
	identity, e := nativeLockedIdentity(ctx, tx, r.AccountId)
	if e != nil {
		return nil, e
	}
	batch := strings.TrimSuffix(r.RunId, "-3")
	for i := 1; i <= 3; i++ {
		var account, rev int64
		var hash, idHash string
		var complete bool
		e = tx.QueryRowContext(ctx, `SELECT account_id,config_revision,config_hash,identity_hash,complete FROM native_modeltrace_runs WHERE run_id=$1 AND completed_at IS NOT NULL AND paused_at IS NULL FOR UPDATE`, fmt.Sprintf("%s-%d", batch, i)).Scan(&account, &rev, &hash, &idHash, &complete)
		if e != nil || account != r.AccountId || rev != revision || hash != r.ConfigHash || idHash != identity || !complete {
			return nil, errors.New("stale or incomplete attribution evidence")
		}
	}
	var raw []byte
	if e = tx.QueryRowContext(ctx, `SELECT value FROM native_modeltrace_kv WHERE key='history' FOR UPDATE`).Scan(&raw); e != nil {
		return nil, e
	}
	var records []mt.Record
	if json.Unmarshal(raw, &records) != nil {
		return nil, errors.New("invalid attribution evidence")
	}
	var evidence *mt.Record
	for i := range records {
		v := &records[i]
		if v.RunID == batch && v.AccountID == r.AccountId && v.Status == "mismatch" && v.UsedOutputs == 3 && v.Action == "pause_pending" && v.AttributedModel != "" && v.AttributedModel != v.ExpectedModel && v.BankSHA256 == mt.BankSHA256 && v.AlgorithmCommit == mt.AlgorithmCommit {
			evidence = v
			break
		}
	}
	if evidence == nil {
		return nil, errors.New("persisted mismatch evidence required")
	}
	audit, _ := json.Marshal(map[string]any{"run_id": batch, "expected_model": evidence.ExpectedModel, "attributed_model": evidence.AttributedModel, "reason": "closed_set_modeltrace_mismatch"})
	res, e := tx.ExecContext(ctx, `UPDATE accounts SET schedulable=FALSE,extra=COALESCE(extra,'{}'::jsonb)||jsonb_build_object('modeltrace_attribution_pause',$2::jsonb),updated_at=NOW() WHERE id=$1 AND schedulable=TRUE`, r.AccountId, string(audit))
	if e != nil {
		return nil, e
	}
	n, _ := res.RowsAffected()
	if _, e = tx.ExecContext(ctx, `UPDATE native_modeltrace_runs SET paused_at=NOW(),pause_reason=$2 WHERE run_id=$1`, r.RunId, string(audit)); e != nil {
		return nil, e
	}
	scheduler, ok := s.accounts.(nativeModelTraceSchedulerRepository)
	if !ok {
		return nil, errors.New("scheduler cache synchronization unavailable")
	}
	if e = scheduler.NativeModelTraceEnqueue(ctx, tx, r.AccountId); e != nil {
		return nil, e
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	scheduler.NativeModelTraceSync(ctx, r.AccountId)
	return &mt.PauseAccountResponse{Paused: n == 1}, nil
}
