package service

import (
	"context"
	"errors"
	"time"
)

func (s *adminServiceImpl) TicketHealthSummaries(ctx context.Context, ids []int64, now time.Time) (map[int64]AccountTicketHealth, error) {
	reader, ok := s.accountRepo.(TicketHealthSummaryReader)
	if !ok {
		return nil, errors.New("account ticket health reader unavailable")
	}
	return reader.TicketHealthSummaries(ctx, ids, now)
}
