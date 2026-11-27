//go:build unit

package service

import (
	"context"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestAccountCandyPlanGradesAndSavesActualAnswer(t *testing.T) {
	for _, tc := range []struct{ answer, status, detail string }{
		{"21", "success", ""}, {"121", "failed", "answer_mismatch"}, {"", "failed", "empty_response"},
	} {
		upstream := &httpUpstreamRecorder{resp: newJSONResponse(http.StatusOK,
			"data: {\"type\":\"content_block_delta\",\"delta\":{\"text\":\""+tc.answer+"\"}}\n\ndata: {\"type\":\"message_stop\"}\n\n")}
		svc := &AccountTestService{cfg: &config.Config{}, accountRepo: &numericProbeTestRepo{account: &Account{ID: 17, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "test"}}}, httpUpstream: upstream}
		row, err := svc.RunPlanTest(context.Background(), 17, "model-a", "candy")
		require.NoError(t, err)
		require.Equal(t, tc.answer, row.ResponseText)
		require.Equal(t, tc.status, row.Status)
		require.Equal(t, tc.detail, row.ErrorMessage)
		require.Equal(t, "model-a", row.ExecutedModel)
		require.Len(t, upstream.requests, 1)
	}
	plan := &ScheduledTestPlan{TestKind: "candy", ModelID: "model-a", AutoRecover: true}
	require.NoError(t, validatePlanKind(plan))
	require.False(t, plan.AutoRecover)
	require.Error(t, validatePlanKind(&ScheduledTestPlan{TestKind: "candy_manual"}))
}
