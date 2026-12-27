// Package personaltailscale detects and describes an OpenSSH entry in a user's tailnet.
package personaltailscale

import (
	"errors"
	"net/netip"
	"regexp"
	"strings"
)

var (
	tailIPv4 = netip.MustParsePrefix("100.64.0.0/10")
	tailIPv6 = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
	dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

type Config struct {
	IP       string `json:"ip"`
	MagicDNS string `json:"magicDns,omitempty"`
	Port     int    `json:"port"`
}

func tailIP(ip netip.Addr) bool {
	return ip.Zone() == "" && (tailIPv4.Contains(ip) || tailIPv6.Contains(ip))
}

func validDNS(name string) bool {
	labels := strings.Split(name, ".")
	if len(name) > 253 || len(labels) < 4 || !strings.HasSuffix(name, ".ts.net") {
		return false
	}
	for _, label := range labels {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func (c Config) Validate() error {
	ip, err := netip.ParseAddr(c.IP)
	if err != nil || !tailIP(ip) || c.Port < 1 || c.Port > 65535 || (c.MagicDNS != "" && !validDNS(c.MagicDNS)) {
		return errors.New("invalid personal Tailscale connection")
	}
	return nil
}
