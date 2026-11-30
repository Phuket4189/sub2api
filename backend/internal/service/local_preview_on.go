//go:build localpreview

package service

import (
	"net"
	"os"
	"strings"
)

// localPreviewEnabled is available only in a dedicated local developer build.
// It never writes an operator acknowledgement; normal builds retain that flow.
func (s *SettingService) localPreviewEnabled() bool {
	if s == nil || s.cfg == nil || os.Getenv("SUB2API_LOCAL_PREVIEW") != "1" {
		return false
	}
	for _, host := range []string{s.cfg.Server.Host, s.cfg.Database.Host, s.cfg.Redis.Host} {
		ip := net.ParseIP(strings.Trim(host, "[]"))
		if ip == nil || !ip.IsLoopback() {
			return false
		}
	}
	return true
}
