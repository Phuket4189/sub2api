package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"reflect"
)

func qualityGuardGroups(ctx context.Context, tx *sql.Tx, id int64) ([]service.QualityGuardGroup, error) {
	rows, e := tx.QueryContext(ctx, `SELECT group_id,priority,allowed_models FROM account_groups WHERE account_id=$1 ORDER BY group_id FOR UPDATE`, id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []service.QualityGuardGroup{}
	for rows.Next() {
		var g service.QualityGuardGroup
		var allowed []byte
		if e = rows.Scan(&g.ID, &g.Priority, &allowed); e != nil {
			return nil, e
		}
		if len(allowed) > 0 {
			if e = json.Unmarshal(allowed, &g.AllowedModels); e != nil {
				return nil, e
			}
		}
		out = append(out, g)
	}
	return out, rows.Err()
}
func qualityGuardGroupsEvent(ctx context.Context, tx *sql.Tx, s *service.QualityGuardState) error {
	ids := []int64{}
	for _, g := range s.OriginalGroups {
		ids = append(ids, g.ID)
	}
	ids = append(ids, s.TargetGroupID)
	data, _ := json.Marshal(map[string]any{"group_ids": ids})
	_, e := tx.ExecContext(ctx, `INSERT INTO scheduler_outbox(event_type,account_id,payload) VALUES($1,$2,$3)`, service.SchedulerOutboxEventAccountGroupsChanged, s.AccountID, string(data))
	return e
}
func applyQualityGuardAction(ctx context.Context, tx *sql.Tx, s *service.QualityGuardState, c service.QualityGuardConfig) error {
	if !s.Blocked {
		if s.AppliedAction == "move" {
			return restoreQualityGuardGroups(ctx, tx, s)
		}
		s.AppliedAction = ""
		return qualityGuardGate(ctx, tx, s.AccountID, false)
	}
	if c.Action != "move" {
		s.AppliedAction = "pause"
		return qualityGuardGate(ctx, tx, s.AccountID, true)
	}
	// Lock both groups before changing memberships. Other account groups survive.
	rows, e := tx.QueryContext(ctx, `SELECT id FROM groups WHERE id IN($1,$2) AND platform='openai' AND status='active' AND deleted_at IS NULL ORDER BY id FOR SHARE`, c.GroupID, c.FallbackGroupID)
	if e != nil {
		return e
	}
	n := 0
	for rows.Next() {
		n++
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	if n != 2 {
		return fmt.Errorf("自动转组的来源或目标分组不可用")
	}
	original, e := qualityGuardGroups(ctx, tx, s.AccountID)
	if e != nil {
		return e
	}
	found, priority := false, 1
	var models []string
	for _, g := range original {
		if g.ID == c.GroupID {
			found = true
			priority = g.Priority
			models = g.AllowedModels
		}
	}
	if !found {
		return fmt.Errorf("账号分组已改变，本轮不执行自动转组")
	}
	s.OriginalGroups = original
	s.SourceGroupID = c.GroupID
	s.TargetGroupID = c.FallbackGroupID
	s.AppliedAction = "move"
	if _, e = tx.ExecContext(ctx, `DELETE FROM account_groups WHERE account_id=$1 AND group_id=$2`, s.AccountID, c.GroupID); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO account_groups(account_id,group_id,priority,allowed_models) SELECT $1,$2,$3,$4::jsonb WHERE NOT EXISTS(SELECT 1 FROM account_groups WHERE account_id=$1 AND group_id=$2)`, s.AccountID, c.FallbackGroupID, priority, qualityGuardModelValue(models)); e != nil {
		return e
	}
	s.ExpectedGroups, e = qualityGuardGroups(ctx, tx, s.AccountID)
	if e != nil {
		return e
	}
	s.Reason = "连续答错，已从 pro 管理分组转入低保障分组继续使用，等待复测"
	return qualityGuardGroupsEvent(ctx, tx, s)
}
func restoreQualityGuardGroups(ctx context.Context, tx *sql.Tx, s *service.QualityGuardState) error {
	current, e := qualityGuardGroups(ctx, tx, s.AccountID)
	if e != nil {
		return e
	}
	if !reflect.DeepEqual(current, s.ExpectedGroups) {
		s.Excluded = true
		s.Blocked = false
		s.Phase = "manual_review"
		s.Reason = "分组或优先级已被人工修改，自动恢复已停止；保留当前分组并退出自动管理"
		return nil
	}
	var live bool
	if e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM groups WHERE id=$1 AND status='active' AND platform='openai' AND deleted_at IS NULL)`, s.SourceGroupID).Scan(&live); e != nil {
		return e
	}
	if !live {
		s.Excluded = true
		s.Blocked = false
		s.Phase = "manual_review"
		s.Reason = "原分组已停用或删除，保留低保障分组并退出自动管理"
		return nil
	}
	priority := 1
	var models []string
	hadTarget := false
	for _, g := range s.OriginalGroups {
		if g.ID == s.SourceGroupID {
			priority = g.Priority
			models = g.AllowedModels
		}
		if g.ID == s.TargetGroupID {
			hadTarget = true
		}
	}
	if !hadTarget {
		if _, e = tx.ExecContext(ctx, `DELETE FROM account_groups WHERE account_id=$1 AND group_id=$2`, s.AccountID, s.TargetGroupID); e != nil {
			return e
		}
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO account_groups(account_id,group_id,priority,allowed_models) SELECT $1,$2,$3,$4::jsonb WHERE NOT EXISTS(SELECT 1 FROM account_groups WHERE account_id=$1 AND group_id=$2)`, s.AccountID, s.SourceGroupID, priority, qualityGuardModelValue(models)); e != nil {
		return e
	}
	if e = qualityGuardGroupsEvent(ctx, tx, s); e != nil {
		return e
	}
	s.AppliedAction = ""
	s.Reason = "复测连续通过，已恢复原分组及原分组优先级"
	return nil
}

func qualityGuardModelValue(models []string) any {
	if models == nil {
		return nil
	}
	raw, _ := json.Marshal(models)
	return string(raw)
}
