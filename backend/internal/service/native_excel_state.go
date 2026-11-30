package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"sync"
)

type nativeExcelConfigStore interface {
	Load(context.Context) (NativeExcelConfig, error)
	Save(context.Context, NativeExcelConfig, int64) (NativeExcelConfig, error)
}
type nativeExcelSQLStore struct{ db *sql.DB }

func (s nativeExcelSQLStore) Load(ctx context.Context) (NativeExcelConfig, error) {
	raw, rev, e := nativeToolConfig(ctx, s.db, "excel")
	if e != nil {
		return NativeExcelConfig{}, errors.New("Excel配置不可用")
	}
	c, e := ParseNativeExcelConfig(raw)
	c.revision = rev
	return c, e
}
func (s nativeExcelSQLStore) Save(ctx context.Context, c NativeExcelConfig, expected int64) (NativeExcelConfig, error) {
	raw, e := json.Marshal(c)
	if e != nil {
		return c, errors.New("Excel配置无效")
	}
	result, e := s.db.ExecContext(ctx, `UPDATE native_tool_settings SET config=$1::jsonb,revision=revision+1,updated_at=NOW() WHERE tool_key='excel' AND revision=$2`, string(raw), expected)
	if e != nil {
		return c, errors.New("Excel配置保存失败")
	}
	n, e := result.RowsAffected()
	if e != nil || n != 1 {
		return c, errors.New("Excel配置已被其他操作更新，请刷新后重试")
	}
	c.revision = expected + 1
	return c, nil
}
func (s *NativeExcelService) persist(ctx context.Context, c NativeExcelConfig, expected int64) (NativeExcelConfig, error) {
	var out NativeExcelConfig
	var e error
	raw, e := json.Marshal(c)
	if e != nil {
		return c, errors.New("Excel配置无效")
	}
	if _, e = ParseNativeExcelConfig(raw); e != nil {
		return c, e
	}
	if s.store != nil {
		out, e = s.store.Save(ctx, c, expected)
	} else {
		out, e = (nativeExcelSQLStore{s.db}).Save(ctx, c, expected)
	}
	if e == nil {
		copy := out
		s.config.Store(&copy)
	}
	return out, e
}

// A route change blocks admission before waiting for the last response body to
// close. It never holds a save/config mutex needed by an admitted request.
type nativeExcelGate struct {
	mu      sync.Mutex
	blocked bool
	active  int
	drained chan struct{}
}

func (g *nativeExcelGate) acquire() (func(), error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.blocked {
		return nil, errors.New("Excel正在切换或断开，请稍后重试")
	}
	g.active++
	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			defer g.mu.Unlock()
			g.active--
			if g.active == 0 && g.drained != nil {
				close(g.drained)
				g.drained = nil
			}
		})
	}, nil
}
func (g *nativeExcelGate) block() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.blocked = true
	if g.drained == nil {
		g.drained = make(chan struct{})
		if g.active == 0 {
			close(g.drained)
			done := g.drained
			g.drained = nil
			return done
		}
	}
	return g.drained
}
func (g *nativeExcelGate) unblock() { g.mu.Lock(); g.blocked = false; g.mu.Unlock() }
func (g *nativeExcelGate) status() (bool, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.blocked, g.active
}

type nativeExcelLeasedBody struct {
	io.ReadCloser
	release func()
}

func (b *nativeExcelLeasedBody) Close() error { defer b.release(); return b.ReadCloser.Close() }
