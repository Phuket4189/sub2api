//go:build !localpreview

package service

func (s *SettingService) localPreviewEnabled() bool { return false }
