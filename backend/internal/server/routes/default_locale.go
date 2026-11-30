package routes

import (
	"net/http"
	"net/netip"
	"strings"

	iputil "github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ipcountry"
	"github.com/gin-gonic/gin"
)

type localeCountryLookup func(netip.Addr) (string, bool)

func defaultLocaleHandler(lookup localeCountryLookup) gin.HandlerFunc {
	return func(c *gin.Context) {
		// This response depends on the trusted request address and must never be
		// shared through a CDN/HTML settings cache. Do not return or retain the IP.
		c.Header("Cache-Control", "private, no-store")
		c.Header("Pragma", "no-cache")
		locale := ""
		address, err := netip.ParseAddr(iputil.GetTrustedClientIP(c))
		if err == nil {
			address = address.Unmap()
			if address.IsGlobalUnicast() && !address.IsPrivate() && !address.IsLoopback() && !address.IsLinkLocalUnicast() {
				if country, ok := lookup(address); ok {
					locale = "en"
					switch strings.ToUpper(country) {
					case "CN", "HK", "MO", "TW":
						locale = "zh"
					}
				}
			}
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": gin.H{"locale": locale}})
	}
}

func registerDefaultLocaleRoute(r *gin.Engine) {
	r.GET("/api/v1/locale/default", defaultLocaleHandler(ipcountry.LookupCountry))
}
