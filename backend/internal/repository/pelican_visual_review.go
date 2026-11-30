package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Review is a new durable job, never a rewrite of historical evidence. Network
// calls run in the worker after committing this short transaction.
func (r *intelligentTestRepository) EnqueueVisualReview(ctx context.Context, actor, id int64, judge service.PelicanVisualJudgeConfig) (*service.IntelligentTestRecord, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(247001)`); err != nil {
		return nil, err
	}
	original, err := scanIntelligentRecord(tx.QueryRowContext(ctx, `SELECT `+intelligentRecordColumns+` FROM account_tests t WHERE id=$1 FOR UPDATE`, id))
	if err != nil {
		return nil, err
	}
	if original.TestType != "pelican" || original.Status != "completed" || original.RawTruncated || strings.TrimSpace(original.Result) == "" || original.ConfigSnapshot == nil {
		return nil, fmt.Errorf("只能视觉复评已完整生成的鹈鹕测试")
	}
	if original.AccountID == judge.AccountID {
		return nil, fmt.Errorf("受测账号不能为自身作品评分")
	}
	var active, enabled bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM account_tests WHERE account_id=$1 AND test_type='pelican' AND status IN ('queued','running')),EXISTS(SELECT 1 FROM test_settings WHERE test_type='pelican' AND enabled)`, original.AccountID).Scan(&active, &enabled); err != nil {
		return nil, err
	}
	if active {
		return nil, fmt.Errorf("该账号已有鹈鹕任务，请等待完成")
	}
	if !enabled {
		return nil, fmt.Errorf("请先启用鹈鹕测试")
	}
	cfg := *original.ConfigSnapshot
	cfg.Evaluator = "svg_visual"
	cfg.VisualJudge = &judge
	cfg.VisualReviewOf = id
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	var newID int64
	err = tx.QueryRowContext(ctx, `INSERT INTO account_tests(account_id,test_type,status,input,result,result_image,raw_response,raw_truncated,error_message,model,anti_degradation,config_snapshot,evaluation,requested_by)
 VALUES($1,'pelican','queued',$2,$3,$4,'',FALSE,'',$5,$6,$7::jsonb,'{}'::jsonb,$8) RETURNING id`, original.AccountID, original.Input, original.Result, original.ResultImage, original.Model, original.AntiDegradation, string(raw), actor).Scan(&newID)
	if err != nil {
		return nil, err
	}
	if err = insertIntelligentAudit(ctx, tx, actor, "admin.intelligent_tests.visual_review", map[string]any{"source_record_id": id, "new_record_id": newID, "judge_account_id": judge.AccountID, "judge_model": judge.Model}); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return r.Get(ctx, newID)
}
