package service

import (
	"context"
	"errors"
	"strconv"
	"time"
)

type TicketHealthOutcome string

const (
	TicketHealthIssued  TicketHealthOutcome = "issued"
	TicketHealthStable  TicketHealthOutcome = "stable"
	TicketHealthAnomaly TicketHealthOutcome = "anomaly"
	TicketHealthUnknown TicketHealthOutcome = "unknown"

	SettingKeyTicketHealthThreshold = "ticket_health_pause_threshold"
	DefaultTicketHealthThreshold    = 3
	MaxTicketHealthThreshold        = 20
)

// Only the classification crosses the observation boundary; no ticket or header is persisted.
type TicketHealthRecorder interface {
	RecordTicketObservation(ctx context.Context, accountID int64, startedAt time.Time, outcome TicketHealthOutcome) error
}

type TicketHealthSummaryReader interface {
	TicketHealthSummaries(ctx context.Context, ids []int64, now time.Time) (map[int64]AccountTicketHealth, error)
}

type TicketHealthBucket struct {
	Start   time.Time `json:"start"`
	Issued  int64     `json:"issued"`
	Stable  int64     `json:"stable"`
	Anomaly int64     `json:"anomaly"`
	Unknown int64     `json:"unknown"`
}

type AccountTicketHealth struct {
	Streak     int                  `json:"streak"`
	AutoPaused bool                 `json:"auto_paused"`
	Buckets    []TicketHealthBucket `json:"buckets"`
}

func EmptyAccountTicketHealth(now time.Time) AccountTicketHealth {
	buckets := make([]TicketHealthBucket, 6)
	first := now.UTC().Truncate(time.Hour).Add(-5 * time.Hour)
	for i := range buckets {
		buckets[i].Start = first.Add(time.Duration(i) * time.Hour)
	}
	return AccountTicketHealth{Buckets: buckets}
}

func SupportsPassiveTicketHealth(a *Account) bool {
	return a != nil && a.IsOpenAIOAuth() && !a.IsShadow() && !a.IsOpenAIAgentIdentity() && !a.IsSyntheticUITest()
}

func ParseTicketHealthThreshold(raw string) (int, error) {
	// Only unsigned decimal digits are valid; missing keys are handled by the caller.
	for _, c := range raw {
		if c < '0' || c > '9' {
			return 0, errors.New("ticket health threshold must be a decimal integer between 0 and 20")
		}
	}
	n, err := strconv.ParseUint(raw, 10, 8)
	if err != nil || n > MaxTicketHealthThreshold {
		return 0, errors.New("ticket health threshold must be a decimal integer between 0 and 20")
	}
	return int(n), nil
}
