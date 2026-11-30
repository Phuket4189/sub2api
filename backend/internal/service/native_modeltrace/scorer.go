package native_modeltrace

import (
	"context"
	"errors"
	"math"
	"time"
)

// Provenance identifies the unchanged native reference bank used for this run.
type Provenance struct {
	BankSHA256      string `json:"bank_sha256"`
	AlgorithmCommit string `json:"algorithm_commit"`
	ClosedSet       bool   `json:"closed_set"`
}

// ReferenceModels returns a copy. Channel consumers never mutate native settings.
func ReferenceModels() []string { return append([]string(nil), Models...) }

// GenerateChallenges performs offline work only. It does not bind a Host, probe
// an account, change native schedules, persist history or call PauseAccount.
func GenerateChallenges(ctx context.Context) ([]Challenge, Provenance, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	r, err := runWorker(ctx, map[string]any{"op": "challenges"})
	provenance := Provenance{r.BankSHA256, r.AlgorithmCommit, r.ClosedSet}
	if err != nil {
		return nil, provenance, err
	}
	if !validProvenance(r.Score) || len(r.Challenges) != 3 || len(r.SupportedModels) != len(Models) {
		return nil, provenance, errors.New("offline scorer provenance unavailable")
	}
	models := make(map[string]bool, len(Models))
	for _, model := range Models {
		models[model] = true
	}
	for _, model := range r.SupportedModels {
		if !models[model] {
			return nil, provenance, errors.New("offline scorer models mismatch")
		}
		delete(models, model)
	}
	if len(models) != 0 {
		return nil, provenance, errors.New("offline scorer models mismatch")
	}
	seen := map[string]bool{}
	for _, c := range r.Challenges {
		if c.ID == "" || seen[c.ID] || c.ExpectedCount < 292 || c.ExpectedCount > 332 || len(c.Prompt) == 0 || len(c.Prompt) > 64000 {
			return nil, provenance, errors.New("invalid offline challenges")
		}
		seen[c.ID] = true
	}
	return r.Challenges, provenance, nil
}

// ScoreOutputs shares the native 17-model scorer, with no native action policy.
// The caller compares expected_probability to its own display threshold. An
// inconclusive result remains inconclusive even when reference rankings exist.
func ScoreOutputs(ctx context.Context, expected string, outputs []Output) (Score, error) {
	known := false
	for _, model := range Models {
		if model == expected {
			known = true
			break
		}
	}
	if !known || len(outputs) != 3 {
		return Score{}, errors.New("three outputs and exact reference model required")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	r, err := runWorker(ctx, map[string]any{"op": "score", "expected_model": expected, "outputs": outputs, "min_probability": 0, "min_margin": 0})
	if err != nil {
		return Score{}, err
	}
	if err := validateSharedScore(r.Score); err != nil {
		return Score{}, err
	}
	return r.Score, nil
}

func validProvenance(s Score) bool {
	return s.ClosedSet && s.BankSHA256 == BankSHA256 && s.AlgorithmCommit == AlgorithmCommit
}
func validateSharedScore(s Score) error {
	if !validProvenance(s) {
		return errors.New("offline scorer provenance mismatch")
	}
	if s.Status != "consistent" && s.Status != "mismatch" && s.Status != "inconclusive" {
		return errors.New("invalid offline scorer status")
	}
	validProbability := func(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= 1 }
	if !validProbability(s.Probability) || !validProbability(s.Margin) || s.UsedOutputs < 0 || s.UsedOutputs > 3 {
		return errors.New("invalid offline score values")
	}
	if s.ExpectedProbability != nil && !validProbability(*s.ExpectedProbability) {
		return errors.New("invalid expected-model probability")
	}
	if s.Status != "inconclusive" {
		if s.ExpectedProbability == nil || s.UsedOutputs != 3 || s.Reason != "closed_set_top1_comparison" {
			return errors.New("incomplete offline scoring evidence")
		}
		known := false
		for _, model := range Models {
			if model == s.AttributedModel {
				known = true
				break
			}
		}
		if !known {
			return errors.New("unknown attributed model")
		}
	}
	return nil
}
