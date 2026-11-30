package service

import "time"

// NewPelicanGroupMonitorService assembles only the source package's routing and
// runSample execution path. It deliberately leaves plan repository/showcase
// management nil; scheduled_test_runner owns candy RunDue wiring separately.
func NewPelicanGroupMonitorService(groups GroupRepository, gateway *GatewayService, openai *OpenAIGatewayService, concurrency *ConcurrencyService, tester *AccountTestService, billing *BillingService) *PelicanGroupTestService {
	return &PelicanGroupTestService{
		groups:     groups,
		router:     &gatewayPelicanGroupRouter{gateway: gateway, openai: openai, concurrency: concurrency, slotWait: pelicanGroupTestSlotWait},
		runAccount: tester.RunPelicanBackground,
		billing:    billing,
		now:        time.Now,
	}
}
