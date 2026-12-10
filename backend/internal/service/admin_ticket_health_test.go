package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type ticketHealthAdminRepoStub struct {
	AccountRepository
	ids []int64
	now time.Time
	err error
}

func (r *ticketHealthAdminRepoStub) TicketHealthSummaries(_ context.Context, ids []int64, now time.Time) (map[int64]AccountTicketHealth, error) {
	r.ids, r.now = ids, now
	if r.err != nil {
		return nil, r.err
	}
	return map[int64]AccountTicketHealth{ids[0]: EmptyAccountTicketHealth(now)}, nil
}

func TestAdminTicketHealthServiceDelegatesBatch(t *testing.T) {
	ctx := context.Background()
	r := &ticketHealthAdminRepoStub{}
	s := &adminServiceImpl{accountRepo: r}
	now := time.Unix(36000, 0)
	ids := []int64{10, 20}
	data, err := s.TicketHealthSummaries(ctx, ids, now)
	require.NoError(t, err)
	require.Equal(t, ids, r.ids)
	require.Equal(t, now, r.now)
	require.Equal(t, EmptyAccountTicketHealth(now), data[10])
	r.err = errors.New("read error")
	_, err = s.TicketHealthSummaries(ctx, ids, now)
	require.ErrorIs(t, err, r.err)
	s.accountRepo = nil
	_, err = s.TicketHealthSummaries(ctx, ids, now)
	require.Error(t, err)
}
