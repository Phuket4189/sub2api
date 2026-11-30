package service

import (
	"context"
	"time"
)

// PublicAnnouncement deliberately excludes targeting, actors and read history.
type PublicAnnouncement struct {
	ID      int64  `json:"id"`
	Title   string `json:"title"`
	Content string `json:"content"`
}

func (s *AnnouncementService) ListPublicBanners(ctx context.Context) ([]PublicAnnouncement, error) {
	now := time.Now()
	items, err := s.announcementRepo.ListActive(ctx, now)
	if err != nil {
		return nil, err
	}
	result := make([]PublicAnnouncement, 0)
	for _, a := range items {
		if !a.Targeting.PublicBanner || len(a.Targeting.AnyOf) != 0 || a.Status != AnnouncementStatusActive || (a.Targeting.Advertisement != nil && a.Targeting.Advertisement.Enabled) {
			continue
		}
		if (a.StartsAt != nil && a.StartsAt.After(now)) || (a.EndsAt != nil && !a.EndsAt.After(now)) {
			continue
		}
		result = append(result, PublicAnnouncement{ID: a.ID, Title: a.Title, Content: a.Content})
		if len(result) == 10 {
			break
		}
	}
	return result, nil
}
