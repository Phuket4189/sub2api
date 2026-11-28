package service

import (
	"context"
	"errors"
	"strconv"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

func (s *SettingService) GetTicketHealthThreshold(ctx context.Context) (int, error) {
	raw, err := s.settingRepo.GetValue(ctx, SettingKeyTicketHealthThreshold)
	if errors.Is(err, ErrSettingNotFound) {
		return DefaultTicketHealthThreshold, nil
	}
	if err != nil {
		return 0, err
	}
	return ParseTicketHealthThreshold(raw)
}

func (s *SettingService) SetTicketHealthThreshold(ctx context.Context, threshold int) error {
	if threshold < 0 || threshold > MaxTicketHealthThreshold {
		return infraerrors.BadRequest("INVALID_TICKET_HEALTH_THRESHOLD", "threshold must be an integer between 0 and 20")
	}
	return s.settingRepo.Set(ctx, SettingKeyTicketHealthThreshold, strconv.Itoa(threshold))
}
