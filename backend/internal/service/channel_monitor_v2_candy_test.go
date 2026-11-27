package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type candyHistoryStub struct {
	ChannelMonitorV2CandyRepository
	results []ChannelMonitorV2CandyResult
	scopes  []ChannelMonitorV2CandyScope
	since   time.Time
	limit   int
}

func (r *candyHistoryStub) CandyHistory(_ context.Context, scopes []ChannelMonitorV2CandyScope, since time.Time, limit int) ([]ChannelMonitorV2CandyResult, error) {
	r.scopes, r.since, r.limit = scopes, since, limit
	return r.results, nil
}

func TestChannelMonitorV2CandyHistoryUsesVisibleGroupsAndHidesModelAnswers(t *testing.T) {
	now := time.Now()
	groupID := int64(4)
	probe := ChannelMonitorV2CandyProbe{GroupID: groupID, Enabled: true, Model: "model-a", ReasoningEffort: "medium", IntervalMinutes: 1}
	other := probe
	other.GroupID = 8
	repo := &candyHistoryStub{results: []ChannelMonitorV2CandyResult{
		{GroupID: groupID, ConfigKey: probe.key(), Verdict: "correct", AnswerPreview: "答案是21颗", Reason: "detail"},
		{GroupID: other.GroupID, ConfigKey: other.key(), Verdict: "error", Reason: "unrelated"},
	}}
	service := &ChannelMonitorV2CandyService{repo: repo, now: func() time.Time { return now }}
	matrix := &ChannelMonitorV2Matrix{Items: []ChannelMonitorV2MatrixRow{{GroupID: &groupID}}}
	cfg := &ChannelMonitorV2Config{CandyProbes: []ChannelMonitorV2CandyProbe{probe, other}, CandyHistoryLimit: 40}
	require.NoError(t, service.attachHistory(context.Background(), matrix, cfg, false))
	require.Equal(t, []ChannelMonitorV2CandyScope{{GroupID: groupID, ConfigKey: probe.key()}}, repo.scopes)
	require.Equal(t, now.Add(-24*time.Hour), repo.since)
	require.Equal(t, 40, repo.limit)
	require.Len(t, matrix.Items[0].CandyChecks, 1)
	require.Len(t, matrix.Items[0].Candy.Results, 1)
	require.Equal(t, "correct", matrix.Items[0].Candy.Results[0].Verdict)
	require.Empty(t, matrix.Items[0].Candy.Results[0].AnswerPreview)
	require.Empty(t, matrix.Items[0].Candy.Results[0].Reason)
	require.NoError(t, service.attachHistory(context.Background(), matrix, cfg, true))
	require.Equal(t, "答案是21颗", matrix.Items[0].Candy.Results[0].AnswerPreview)
}
