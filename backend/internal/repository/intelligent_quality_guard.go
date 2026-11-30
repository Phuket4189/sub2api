package repository

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (r *intelligentTestRepository) QualityGuardView(ctx context.Context) (*service.QualityGuardView, error) {
	v := &service.QualityGuardView{States: []service.QualityGuardState{}}
	var raw []byte
	if e := r.db.QueryRowContext(ctx, `SELECT config FROM intelligent_quality_policy WHERE id=1`).Scan(&raw); e != nil {
		return nil, e
	}
	if e := json.Unmarshal(raw, &v.Config); e != nil {
		return nil, e
	}
	if v.Config.Action == "" {
		v.Config.Action = "pause"
	}
	rows, e := r.db.QueryContext(ctx, `SELECT s.state,a.name FROM intelligent_quality_states s JOIN accounts a ON a.id=s.account_id ORDER BY COALESCE((s.state->>'blocked')::boolean,false) DESC,s.account_id LIMIT 500`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		var name string
		var s service.QualityGuardState
		if e = rows.Scan(&raw, &name); e != nil {
			return nil, e
		}
		if e = json.Unmarshal(raw, &s); e != nil {
			return nil, e
		}
		s.Name = name
		v.States = append(v.States, s)
	}
	return v, rows.Err()
}
func (r *intelligentTestRepository) SaveQualityGuard(ctx context.Context, actor int64, c service.QualityGuardConfig) error {
	tx, e := r.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var old []byte
	if e = tx.QueryRowContext(ctx, `SELECT config FROM intelligent_quality_policy WHERE id=1 FOR UPDATE`).Scan(&old); e != nil {
		return e
	}
	if c.Action == "" {
		c.Action = "pause"
	}
	var previous service.QualityGuardConfig
	if e = json.Unmarshal(old, &previous); e != nil {
		return e
	}
	if previous.Action == "" {
		previous.Action = "pause"
	}
	if c.GroupID != previous.GroupID || c.Action != previous.Action || c.FallbackGroupID != previous.FallbackGroupID {
		var active bool
		if e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM intelligent_quality_states WHERE state->>'blocked'='true' AND state->>'excluded'!='true')`).Scan(&active); e != nil {
			return e
		}
		if active {
			return infraerrors.BadRequest("QUALITY_GUARD_INVALID", "请先处理仍在降级或暂停中的账号，再变更处置方式与分组")
		}
	}
	if c.Enabled && c.Action == "move" {
		var targetOK bool
		if e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM groups WHERE id=$1 AND platform='openai' AND status='active' AND deleted_at IS NULL)`, c.FallbackGroupID).Scan(&targetOK); e != nil {
			return e
		}
		if !targetOK {
			return infraerrors.BadRequest("QUALITY_GUARD_INVALID", "低保障目标必须是启用的 OpenAI 分组")
		}
	}
	if c.Enabled {
		var eligible bool
		if e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM groups WHERE id=$1 AND platform='openai' AND status='active' AND deleted_at IS NULL) AND EXISTS(SELECT 1 FROM test_settings WHERE test_type=$2 AND enabled AND ((config->>'evaluator'='exact_answer' AND length(trim(config->>'expected_answer'))>0) OR (config->>'evaluator'='svg_visual' AND COALESCE((config#>>'{visual_judge,account_id}')::bigint,0)>0 AND length(trim(config#>>'{visual_judge,model}'))>0)))`, c.GroupID, c.TestType).Scan(&eligible); e != nil {
			return e
		}
		if !eligible {
			return infraerrors.BadRequest("QUALITY_GUARD_INVALID", "请选择启用的 OpenAI 分组，以及标准答案题或已配置独立评分器的鹈鹕视觉测试；纯结构检查不可用于自动检测")
		}
	}
	raw, e := json.Marshal(c)
	if e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, `UPDATE intelligent_quality_policy SET config=$1,actor_id=$2,updated_at=now() WHERE id=1`, string(raw), actor); e != nil {
		return e
	}
	// Cancel only our queued work. An already running request is allowed to finish,
	// but will not cause a state change while disabled.
	if !c.Enabled {
		if _, e = tx.ExecContext(ctx, `UPDATE account_tests SET status='cancelled',finished_at=now(),error_message='自动检测已关闭' WHERE status='queued' AND id IN(SELECT pending_test_id FROM intelligent_quality_states)`); e != nil {
			return e
		}
	}
	if e = insertIntelligentAudit(ctx, tx, actor, "admin.quality_guard.settings", map[string]any{"before": json.RawMessage(old), "after": c}); e != nil {
		return e
	}
	return tx.Commit()
}
func qualityGuardGate(ctx context.Context, tx *sql.Tx, id int64, blocked bool) error {
	if _, e := tx.ExecContext(ctx, `UPDATE accounts SET extra=jsonb_set(COALESCE(extra,'{}'::jsonb),'{intelligent_quality_guard}',jsonb_build_object('blocked',$2::boolean)),updated_at=now() WHERE id=$1`, id, blocked); e != nil {
		return e
	}
	_, e := tx.ExecContext(ctx, `INSERT INTO scheduler_outbox(event_type,account_id) VALUES($1,$2)`, service.SchedulerOutboxEventAccountChanged, id)
	return e
}
func (r *intelligentTestRepository) ReleaseQualityGuard(ctx context.Context, actor, id int64) error {
	tx, e := r.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	// Same lock order as tick/settings. Manual release excludes future automation;
	// it never changes status, schedulable, credential health or native cooldowns.
	var policy []byte
	if e = tx.QueryRowContext(ctx, `SELECT config FROM intelligent_quality_policy WHERE id=1 FOR UPDATE`).Scan(&policy); e != nil {
		return e
	}
	var raw []byte
	if e = tx.QueryRowContext(ctx, `SELECT state FROM intelligent_quality_states WHERE account_id=$1 FOR UPDATE`, id).Scan(&raw); e != nil {
		return e
	}
	var s service.QualityGuardState
	if e = json.Unmarshal(raw, &s); e != nil {
		return e
	}
	if s.AppliedAction == "move" {
		if e = restoreQualityGuardGroups(ctx, tx, &s); e != nil {
			return e
		}
	}
	s.Blocked = false
	s.Excluded = true
	s.Phase = "excluded"
	s.Failures = 0
	s.Passes = 0
	s.Reason = "管理员结束自动处置并移出自动管理；人工修改的分组以及其他禁用和限流保持原状"
	data, _ := json.Marshal(s)
	if _, e = tx.ExecContext(ctx, `UPDATE account_tests SET status='cancelled',finished_at=now(),error_message='账号已移出自动管理' WHERE status='queued' AND id=(SELECT pending_test_id FROM intelligent_quality_states WHERE account_id=$1)`, id); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, `UPDATE intelligent_quality_states SET state=$2,pending_test_id=NULL,updated_at=now() WHERE account_id=$1`, id, string(data)); e != nil {
		return e
	}
	if e = qualityGuardGate(ctx, tx, id, false); e != nil {
		return e
	}
	if e = insertIntelligentAudit(ctx, tx, actor, "admin.quality_guard.release", map[string]any{"account_id": id}); e != nil {
		return e
	}
	return tx.Commit()
}
func (r *intelligentTestRepository) TickQualityGuard(ctx context.Context) error {
	tx, e := r.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var raw []byte
	var actor int64
	var policyUpdated time.Time
	// Serializes across replicas and manual policy edits; no network in this transaction.
	e = tx.QueryRowContext(ctx, `SELECT config,actor_id,updated_at FROM intelligent_quality_policy WHERE id=1 FOR UPDATE SKIP LOCKED`).Scan(&raw, &actor, &policyUpdated)
	if e == sql.ErrNoRows {
		return nil
	}
	if e != nil {
		return e
	}
	var c service.QualityGuardConfig
	if e = json.Unmarshal(raw, &c); e != nil {
		return e
	}
	if !c.Enabled {
		return nil
	}
	if e = c.Validate(); e != nil {
		return e
	}
	var authorized bool
	if e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND role IN('admin','super_admin') AND status='active' AND deleted_at IS NULL)`, actor).Scan(&authorized); e != nil {
		return e
	}
	if !authorized {
		return nil
	}
	var cfgraw []byte
	e = tx.QueryRowContext(ctx, `SELECT config FROM test_settings WHERE test_type=$1 AND enabled AND config->>'evaluator' IN ('exact_answer','svg_visual')`, c.TestType).Scan(&cfgraw)
	if e == sql.ErrNoRows {
		return nil
	}
	if e != nil {
		return e
	}
	var cfg service.IntelligentTestConfig
	if e = json.Unmarshal(cfgraw, &cfg); e != nil {
		return e
	}
	cfg.Model = c.Model
	cfg.Execution = nil
	cfgraw, _ = json.Marshal(cfg)
	digestInput := append(append(raw, cfgraw...), []byte(policyUpdated.UTC().Format(time.RFC3339Nano))...)
	if cfg.Evaluator == "svg_visual" {
		digestInput = append(digestInput, []byte(service.PelicanVisualRubricVersion)...)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(digestInput))
	// Cover every supported OpenAI upstream serving the selected group, including API keys.
	rows, e := tx.QueryContext(ctx, `SELECT a.id FROM accounts a LEFT JOIN intelligent_quality_states qs ON qs.account_id=a.id WHERE (EXISTS(SELECT 1 FROM account_groups ag JOIN groups g ON g.id=ag.group_id WHERE ag.account_id=a.id AND ag.group_id=$1 AND g.status='active' AND g.deleted_at IS NULL) OR (qs.state->>'blocked'='true' AND qs.state->>'applied_action'='move' AND (qs.state->>'source_group_id')::bigint=$1)) AND a.platform='openai' AND a.type IN('oauth','setup-token','apikey') AND a.status='active' AND a.schedulable AND a.deleted_at IS NULL ORDER BY COALESCE((qs.state->>'next_probe_at')::timestamptz,'epoch'::timestamptz),a.id`, c.GroupID)
	if e != nil {
		return e
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if e = rows.Scan(&id); e != nil {
			rows.Close()
			return e
		}
		ids = append(ids, id)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	var hourly, queued int
	if e = tx.QueryRowContext(ctx, `SELECT count(*) FROM intelligent_quality_events WHERE action='probe_enqueued' AND created_at>now()-interval '1 hour'`).Scan(&hourly); e != nil {
		return e
	}
	if e = tx.QueryRowContext(ctx, `SELECT count(*) FROM account_tests WHERE status IN('queued','running')`).Scan(&queued); e != nil {
		return e
	}
	now := time.Now().UTC()
	enqueued := 0
	for _, id := range ids {
		// Avoid resurrecting manual edits and ignore expired/limited accounts even for probes.
		var ready bool
		if e = tx.QueryRowContext(ctx, `SELECT status='active' AND schedulable AND deleted_at IS NULL AND (NOT auto_pause_on_expired OR expires_at IS NULL OR expires_at>now()) AND (rate_limit_reset_at IS NULL OR rate_limit_reset_at<=now()) AND (overload_until IS NULL OR overload_until<=now()) AND (temp_unschedulable_until IS NULL OR temp_unschedulable_until<=now()) FROM accounts WHERE id=$1 FOR UPDATE`, id).Scan(&ready); e != nil {
			return e
		}
		if !ready {
			continue
		}
		var otherOwner bool
		if e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM account_quality_states q JOIN scheduled_test_plans p ON p.id=q.plan_id WHERE p.account_id=$1)`, id).Scan(&otherOwner); e != nil {
			return e
		}
		if otherOwner {
			continue
		}
		s := service.QualityGuardState{AccountID: id, Phase: "unknown", NextProbeAt: now, Reason: "等待首次自动检测"}
		initial, _ := json.Marshal(s)
		if _, e = tx.ExecContext(ctx, `INSERT INTO intelligent_quality_states(account_id,state,config_digest) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, id, string(initial), digest); e != nil {
			return e
		}
		var stored []byte
		var pending sql.NullInt64
		var prevDigest string
		if e = tx.QueryRowContext(ctx, `SELECT state,pending_test_id,config_digest FROM intelligent_quality_states WHERE account_id=$1 FOR UPDATE`, id).Scan(&stored, &pending, &prevDigest); e != nil {
			return e
		}
		if e = json.Unmarshal(stored, &s); e != nil {
			return e
		}
		if s.Excluded {
			continue
		}
		changedConfig := prevDigest != digest
		if changedConfig {
			s.Failures = 0
			s.Passes = 0
			s.Reason = "题目或策略已变更，重新累计结果；已有暂停仍需复测通过"
			s.NextProbeAt = now
		}
		if pending.Valid {
			record, err := scanIntelligentRecord(tx.QueryRowContext(ctx, `SELECT `+intelligentRecordColumns+` FROM account_tests t WHERE id=$1`, pending.Int64))
			if err != nil {
				return err
			}
			if record.Status == "queued" || record.Status == "running" {
				continue
			}
			wasBlocked := s.Blocked
			if !changedConfig {
				s = service.AdvanceQualityGuard(s, c, service.QualityGuardVerdict(record, c.Model), now)
			}
			s.LastTestID = record.ID
			pending = sql.NullInt64{}
			if wasBlocked != s.Blocked {
				if e = applyQualityGuardAction(ctx, tx, &s, c); e != nil {
					return e
				}
			}
			detail, _ := json.Marshal(s)
			if _, e = tx.ExecContext(ctx, `INSERT INTO intelligent_quality_events(account_id,test_id,action,detail) VALUES($1,$2,$3,$4)`, id, record.ID, "assessment", string(detail)); e != nil {
				return e
			}
		}
		if !pending.Valid && !s.NextProbeAt.After(now) && hourly < c.MaxHourlyTests && queued < 100 && enqueued < 2 {
			var active bool
			if e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM account_tests WHERE account_id=$1 AND status IN('queued','running'))`, id).Scan(&active); e != nil {
				return e
			}
			if !active {
				var testID int64
				probeCfg := cfg
				if c.TestType == "quality_battery" {
					probeCfg = service.BuildQualityBattery(cfg, now.UnixNano()+id)
				}
				probeRaw, _ := json.Marshal(probeCfg)
				e = tx.QueryRowContext(ctx, `INSERT INTO account_tests(account_id,test_type,input,model,anti_degradation,config_snapshot,requested_by) SELECT a.id,$2,$3,$4,`+intelligentProtectionSQL+`,$5,$6 FROM accounts a WHERE a.id=$1 ON CONFLICT DO NOTHING RETURNING id`, id, c.TestType, probeCfg.Prompt, c.Model, string(probeRaw), actor).Scan(&testID)
				if e != nil && e != sql.ErrNoRows {
					return e
				}
				if e == nil {
					pending = sql.NullInt64{Int64: testID, Valid: true}
					hourly++
					queued++
					enqueued++
					if _, e = tx.ExecContext(ctx, `INSERT INTO intelligent_quality_events(account_id,test_id,action,detail) VALUES($1,$2,'probe_enqueued','{}')`, id, testID); e != nil {
						return e
					}
				}
			}
		}
		stored, _ = json.Marshal(s)
		if _, e = tx.ExecContext(ctx, `UPDATE intelligent_quality_states SET state=$2,pending_test_id=$3,config_digest=$4,updated_at=now() WHERE account_id=$1`, id, string(stored), pending, digest); e != nil {
			return e
		}
	}
	return tx.Commit()
}

func (r *intelligentTestRepository) RejoinQualityGuard(ctx context.Context, actor, id int64) error {
	tx, e := r.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var policy []byte
	if e = tx.QueryRowContext(ctx, `SELECT config FROM intelligent_quality_policy WHERE id=1 FOR UPDATE`).Scan(&policy); e != nil {
		return e
	}
	var raw []byte
	if e = tx.QueryRowContext(ctx, `SELECT state FROM intelligent_quality_states WHERE account_id=$1 FOR UPDATE`, id).Scan(&raw); e != nil {
		return e
	}
	var s service.QualityGuardState
	if e = json.Unmarshal(raw, &s); e != nil {
		return e
	}
	if !s.Excluded {
		return infraerrors.BadRequest("QUALITY_GUARD_INVALID", "该账号已在自动管理中")
	}
	var config service.QualityGuardConfig
	if e = json.Unmarshal(policy, &config); e != nil {
		return e
	}
	var belongs bool
	if e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM account_groups WHERE account_id=$1 AND group_id=$2)`, id, config.GroupID).Scan(&belongs); e != nil {
		return e
	}
	if !belongs {
		return infraerrors.BadRequest("QUALITY_GUARD_GROUP_REQUIRED", "请先把账号加入当前管理分组，再重新加入自动管理")
	}
	s.Excluded = false
	s.AppliedAction = ""
	s.OriginalGroups = nil
	s.ExpectedGroups = nil
	s.Failures = 0
	s.Passes = 0
	s.Phase = "unknown"
	s.NextProbeAt = time.Now().UTC()
	s.Reason = "重新加入自动管理，等待首次检测"
	data, _ := json.Marshal(s)
	if _, e = tx.ExecContext(ctx, `UPDATE intelligent_quality_states SET state=$2,updated_at=now() WHERE account_id=$1`, id, string(data)); e != nil {
		return e
	}
	if e = insertIntelligentAudit(ctx, tx, actor, "admin.quality_guard.rejoin", map[string]any{"account_id": id}); e != nil {
		return e
	}
	return tx.Commit()
}
