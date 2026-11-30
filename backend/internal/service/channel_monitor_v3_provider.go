package service

func ProvideChannelMonitorV3Service(repo ChannelMonitorV3Repository, groups GroupRepository) *ChannelMonitorV3Service {
	return NewChannelMonitorV3Service(repo, groups)
}
func ProvideChannelMonitorV3Prober(repo ChannelMonitorV3Repository, groups *PelicanGroupTestService, settings *SettingService) *ChannelMonitorV3Prober {
	p := NewChannelMonitorV3Prober(repo, groups, settings)
	p.Start()
	return p
}
