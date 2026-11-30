package native_modeltrace

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

type Server struct {
	mu             sync.Mutex
	historyMu      sync.Mutex
	config         Config
	generation     uint64
	host           Host
	worker         workerFunc
	wg             sync.WaitGroup
	lifecycle      sync.Mutex
	stop           context.CancelFunc
	started        bool
	running        bool
	next           time.Time
	cancel         context.CancelFunc
	recent         []Record
	historyLoaded  bool
	lastError      string
	cycleWindow    int64
	cycleAttempted int
	cycleDeferred  []int64
}

func New() *Server {
	c, _ := Parse([]byte(`{}`))
	return &Server{config: c, worker: runWorker, recent: []Record{}}
}

// Start binds in-process host services. It performs no immediate model requests.
func (s *Server) Start(host Host) {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return
	}
	s.started = true
	s.host = host
	ctx, cancel := context.WithCancel(context.Background())
	s.stop = cancel
	s.wg.Add(1)
	go s.loop(ctx)
}
func (s *Server) Stop() {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	s.mu.Lock()
	if s.stop != nil {
		s.stop()
	}
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
	s.wg.Wait()
	s.mu.Lock()
	s.started = false
	s.mu.Unlock()
}
func (s *Server) Health(context.Context, *HealthRequest) (*HealthResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	recent := s.recent
	if len(recent) > 20 {
		recent = recent[:20]
	}
	next := int64(0)
	if !s.next.IsZero() {
		next = s.next.Unix()
	}
	raw, _ := json.Marshal(map[string]any{"enabled": s.config.Enabled, "interval_seconds": 600, "running": s.running, "next_run": next, "recent": recent, "host_ready": s.host != nil, "last_error": s.lastError, "max_probes_per_account": 3, "configured_accounts": len(s.config.Accounts), "auto_discover": s.config.AutoDiscover, "default_model": s.config.DefaultModel, "action": s.config.Action, "algorithm_commit": AlgorithmCommit, "bank_sha256": BankSHA256, "cycle_window": s.cycleWindow, "cycle_attempted_accounts": s.cycleAttempted, "deferred_account_ids": s.cycleDeferred})
	return &HealthResponse{Healthy: true, Message: "ModelTrace调度进程就绪；被动状态不发起测试", StatusJson: string(raw)}, nil
}
func (s *Server) ValidateConfig(_ context.Context, r *ValidateConfigRequest) (*ValidateConfigResponse, error) {
	c, e := Parse(r.GetConfigJson())
	if e != nil {
		return &ValidateConfigResponse{Message: e.Error()}, nil
	}
	raw, _ := json.Marshal(c)
	return &ValidateConfigResponse{Valid: true, NormalizedConfigJson: raw}, nil
}
func (s *Server) ApplyConfig(_ context.Context, r *ApplyConfigRequest) (*ApplyConfigResponse, error) {
	c, e := Parse(r.GetConfigJson())
	if e != nil {
		return &ApplyConfigResponse{Message: e.Error()}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if sameConfig(s.config, c) {
		return &ApplyConfigResponse{Applied: true}, nil
	}
	if s.cancel != nil {
		s.cancel()
	}
	s.config = c
	s.generation++
	if c.Enabled {
		s.next = time.Now().Truncate(10 * time.Minute).Add(10 * time.Minute)
	} else {
		s.next = time.Time{}
	}
	return &ApplyConfigResponse{Applied: true}, nil
}
func (s *Server) TestConfig(ctx context.Context, r *TestConfigRequest) (*TestConfigResponse, error) {
	_, e := Parse(r.GetConfigJson())
	if e != nil {
		return &TestConfigResponse{Message: e.Error()}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	w, e := s.worker(ctx, map[string]any{"op": "models"})
	if e != nil || len(w.SupportedModels) != len(Models) || w.BankSHA256 != BankSHA256 || w.AlgorithmCommit != AlgorithmCommit {
		return &TestConfigResponse{Message: "离线评分依赖或指纹库不可用；未调用模型"}, nil
	}
	return &TestConfigResponse{Success: true, Message: "配置与离线评分依赖有效；未调用模型、未暂停账号"}, nil
}
