package native_modeltrace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

type Challenge struct {
	ID            string `json:"id"`
	ExpectedCount int    `json:"expected_count"`
	Prompt        string `json:"prompt"`
}
type Output struct {
	ChallengeID   string `json:"challenge_id"`
	ExpectedCount int    `json:"expected_count"`
	Text          string `json:"text"`
	Complete      bool   `json:"complete"`
	Error         string `json:"error"`
}
type Candidate struct {
	Model       string  `json:"model"`
	Probability float64 `json:"probability"`
}
type Score struct {
	ClosedSet           bool            `json:"closed_set,omitempty"`
	ExpectedProbability *float64        `json:"expected_probability,omitempty"`
	Results             []Candidate     `json:"results,omitempty"`
	Diagnostics         json.RawMessage `json:"diagnostics,omitempty"`
	Calibration         json.RawMessage `json:"calibration,omitempty"`
	Status              string          `json:"status"`
	Reason              string          `json:"reason"`
	AttributedModel     string          `json:"attributed_model"`
	Probability         float64         `json:"probability"`
	Margin              float64         `json:"margin"`
	UsedOutputs         int             `json:"used_outputs"`
	BankSHA256          string          `json:"bank_sha256"`
	AlgorithmCommit     string          `json:"algorithm_commit"`
}
type workerReply struct {
	Score
	Challenges      []Challenge `json:"challenges"`
	SupportedModels []string    `json:"supported_models"`
}
type workerFunc func(context.Context, any) (workerReply, error)

func runWorker(ctx context.Context, input any) (workerReply, error) {
	var result workerReply
	root := os.Getenv("MODELTRACE_ASSETS_DIR")
	if root == "" {
		root = "resources/native-modeltrace"
	}
	script := filepath.Join(root, "worker", "score.py")
	raw, e := json.Marshal(input)
	if e != nil || len(raw) > 1<<20 {
		return result, errors.New("offline scorer input too large or invalid")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, nativePython(), script)
	cmd.Env = []string{"PYTHONDONTWRITEBYTECODE=1", "OPENBLAS_NUM_THREADS=1", "OMP_NUM_THREADS=1"}
	// Windows Python needs the OS root, not the application's secret environment.
	for _, key := range []string{"SYSTEMROOT", "WINDIR"} {
		if value := os.Getenv(key); value != "" {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	cmd.Stdin = bytes.NewReader(raw)
	out := &limitedWorkerOutput{cancel: cancel}
	cmd.Stdout = out
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	e = cmd.Run()
	if e != nil || out.overflow {
		return result, errors.New("offline scorer unavailable")
	}
	if json.Unmarshal(out.Bytes(), &result) != nil {
		return result, errors.New("invalid scorer response")
	}
	return result, nil
}

type limitedWorkerOutput struct {
	bytes.Buffer
	overflow bool
	cancel   context.CancelFunc
}

func (w *limitedWorkerOutput) Write(p []byte) (int, error) {
	if w.Len()+len(p) > 256<<10 {
		w.overflow = true
		if w.cancel != nil {
			w.cancel()
		}
		return 0, errors.New("offline scorer output exceeds limit")
	}
	return w.Buffer.Write(p)
}

func nativePython() string {
	if p := os.Getenv("MODELTRACE_PYTHON"); p != "" {
		return p
	}
	return "/usr/bin/python3"
}
