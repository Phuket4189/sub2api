package admin

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"github.com/Wei-Shaw/sub2api/internal/pkg/inframetrics"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Metrics are private to the provisioned collector. No API keys or request
// payloads are exposed. An absent monitoring token always fails closed.
func InfrastructureMetrics(c *gin.Context) {
	token := os.Getenv("INFRA_MONITOR_TOKEN")
	given := strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
	if len(token) < 32 || subtle.ConstantTimeCompare([]byte(token), []byte(given)) != 1 {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	c.Header("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	c.Header("Cache-Control", "no-store")
	inframetrics.Default.Write(c.Writer)
}

type infraQuery struct {
	name, expression string
	instant          bool
}
type infraSeries struct {
	Labels map[string]string    `json:"labels"`
	Values [][2]json.RawMessage `json:"values"`
}
type infraPanel struct {
	Name   string        `json:"name"`
	Series []infraSeries `json:"series"`
	Error  string        `json:"error,omitempty"`
}

var infraClient = &http.Client{Timeout: 12 * time.Second, Transport: &http.Transport{Proxy: nil, MaxIdleConns: 16, MaxIdleConnsPerHost: 4, IdleConnTimeout: 60 * time.Second}}

func InfrastructureOverview(c *gin.Context) {
	if !nativeToolAdmin(c) {
		return
	}
	endpoint := strings.TrimRight(os.Getenv("INFRA_PROMETHEUS_URL"), "/")
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || u.Host == "" {
		response.Error(c, 503, "服务器监控尚未配置")
		return
	}
	ranges := map[string]int64{"1h": 3600, "6h": 21600, "24h": 86400, "7d": 604800, "30d": 2592000}
	rangeKey := c.DefaultQuery("range", "1h")
	seconds, ok := ranges[rangeKey]
	if !ok {
		response.BadRequest(c, "Invalid monitoring range")
		return
	}
	node := c.DefaultQuery("node", "all")
	if node != "all" && node != "origin" && node != "seoul" {
		response.BadRequest(c, "Invalid monitored server")
		return
	}
	nodeRE := "origin|seoul"
	if node != "all" {
		nodeRE = node
	}
	step := int64(60)
	if seconds > 86400 {
		step = 900
	}
	if seconds > 604800 {
		step = 3600
	}
	network := `device!~"lo|docker.*|br-.*|veth.*|tun.*|tap.*"`
	n := `node=~"` + nodeRE + `"`
	fs := n + `,fstype!~"tmpfs|overlay|squashfs|proc|sysfs|cgroup.*",mountpoint=~"/|/data"`
	disk := n + `,device=~"vd[a-z]+|sd[a-z]+|nvme[0-9]+n[0-9]+"`
	queries := []infraQuery{
		{"online", `up{job="hosts",` + n + `}`, true},
		{"cpu", `100*(1-avg by(node)(rate(node_cpu_seconds_total{mode="idle",` + n + `}[2m])))`, false},
		{"memory", `100*(1-node_memory_MemAvailable_bytes{` + n + `}/node_memory_MemTotal_bytes{` + n + `})`, false},
		{"load", `node_load1{` + n + `}`, false},
		{"network_rx", `sum by(node)(rate(node_network_receive_bytes_total{` + n + `,` + network + `}[2m]))`, false},
		{"network_tx", `sum by(node)(rate(node_network_transmit_bytes_total{` + n + `,` + network + `}[2m]))`, false},
		{"traffic_rx", `sum by(node)(increase(node_network_receive_bytes_total{` + n + `,` + network + `}[` + rangeKey + `]))`, true},
		{"traffic_tx", `sum by(node)(increase(node_network_transmit_bytes_total{` + n + `,` + network + `}[` + rangeKey + `]))`, true},
		{"disk_read", `sum by(node)(rate(node_disk_read_bytes_total{` + disk + `}[2m]))`, false},
		{"disk_write", `sum by(node)(rate(node_disk_written_bytes_total{` + disk + `}[2m]))`, false},
		{"disk_iops", `sum by(node)(rate(node_disk_reads_completed_total{` + disk + `}[2m])+rate(node_disk_writes_completed_total{` + disk + `}[2m]))`, false},
		{"disk_utilization", `100*max by(node)(rate(node_disk_io_time_seconds_total{` + disk + `}[2m]))`, false},
		{"tcp", `node_sockstat_TCP_inuse{` + n + `}`, false},
		{"disk_available", `node_filesystem_avail_bytes{` + fs + `}`, true},
		{"disk_size", `node_filesystem_size_bytes{` + fs + `}`, true},
		{"memory_total", `node_memory_MemTotal_bytes{` + n + `}`, true},
		{"cpu_cores", `count by(node)(node_cpu_seconds_total{mode="idle",` + n + `})`, true},
		{"uptime", `time()-node_boot_time_seconds{` + n + `}`, true},
		{"request_inflight", `phuket_model_inflight`, false},
		{"kind_inflight", `phuket_kind_inflight`, false},
		{"kind_peak", `max_over_time(phuket_kind_minute_peak[` + strconv.FormatInt(step, 10) + `s])`, false},
		{"concurrency_peak", `max_over_time(phuket_model_minute_peak[` + strconv.FormatInt(step, 10) + `s])`, false},
		{"period_model_peak", `max_over_time(phuket_model_minute_peak[` + rangeKey + `])`, true},
		{"current_model_concurrency", `phuket_model_inflight`, true},
		{"platform_concurrency", `phuket_platform_inflight`, true},
		{"platform_peak", `max_over_time(phuket_platform_minute_peak[` + rangeKey + `])`, true},
		{"model_requests", `increase(phuket_model_requests_total[` + rangeKey + `])`, true},
		{"edge_requests", `sum by(node,domain,kind)(increase(phuket_edge_requests_total{` + n + `}[` + rangeKey + `]))`, true},
		{"edge_egress", `sum by(node,domain,kind)(increase(phuket_edge_sent_bytes_total{` + n + `}[` + rangeKey + `]))`, true},
		{"edge_ingress", `sum by(node,domain,kind)(increase(phuket_edge_received_bytes_total{` + n + `}[` + rangeKey + `]))`, true},
		{"collecting_since", `phuket_model_metrics_started_seconds`, true},
	}
	end := time.Now().Unix()
	start := end - seconds
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	panels := make([]infraPanel, len(queries))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, q := range queries {
		wg.Add(1)
		go func(i int, q infraQuery) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				panels[i] = infraPanel{Name: q.name, Error: "监控查询超时"}
				return
			}
			defer func() { <-sem }()
			panels[i] = infraFetch(ctx, endpoint, q, start, end, step)
		}(i, q)
	}
	wg.Wait()
	c.Header("Cache-Control", "no-store")
	response.Success(c, gin.H{"range": rangeKey, "start": start, "end": end, "step_seconds": step, "panels": panels, "retention_days": 30, "peak_interval_seconds": 60, "concurrency_scope": "request includes queue/stream lifetimes; task counts local asynchronous image generation; websocket counts each response turn"})
}
func infraFetch(ctx context.Context, endpoint string, q infraQuery, start, end, step int64) infraPanel {
	panel := infraPanel{Name: q.name, Series: []infraSeries{}}
	params := url.Values{"query": {q.expression}}
	path := "/api/v1/query"
	if q.instant {
		params.Set("time", strconv.FormatInt(end, 10))
	} else {
		path += "_range"
		params.Set("start", strconv.FormatInt(start, 10))
		params.Set("end", strconv.FormatInt(end, 10))
		params.Set("step", strconv.FormatInt(step, 10))
	}
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint+path+"?"+params.Encode(), nil)
	if err != nil {
		panel.Error = "监控服务配置错误"
		return panel
	}
	resp, err := infraClient.Do(req)
	if err != nil {
		panel.Error = "监控采集服务暂不可用"
		return panel
	}
	defer resp.Body.Close()
	var result struct {
		Status string `json:"status"`
		Data   struct {
			Result []struct {
				Metric map[string]string    `json:"metric"`
				Value  [2]json.RawMessage   `json:"value"`
				Values [][2]json.RawMessage `json:"values"`
			} `json:"result"`
		} `json:"data"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&result) != nil || result.Status != "success" {
		panel.Error = "监控查询失败"
		return panel
	}
	for _, s := range result.Data.Result {
		values := s.Values
		if q.instant {
			values = [][2]json.RawMessage{s.Value}
		}
		panel.Series = append(panel.Series, infraSeries{Labels: s.Metric, Values: values})
	}
	return panel
}
