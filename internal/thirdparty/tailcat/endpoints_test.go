package tailcat

import (
	"net/netip"
	"slices"
	"testing"

	"tailscale.com/tailcfg"
	"tailscale.com/wgengine"
	"tailscale.com/wgengine/router"
)

func TestIPv6LocalEndpointFollowsUDPListener(t *testing.T) {
	var backend locoBackend
	v4 := netip.MustParseAddrPort("192.0.2.1:53000")
	v6 := netip.MustParseAddr("2001:db8::1")
	stun := netip.MustParseAddrPort("[2001:db8::2]:53002")
	backend.onEngineStatus(&wgengine.Status{LocalAddrs: []tailcfg.Endpoint{
		{Addr: v4, Type: tailcfg.EndpointLocal},
		{Addr: netip.AddrPortFrom(v6, v4.Port()), Type: tailcfg.EndpointLocal},
		{Addr: stun, Type: tailcfg.EndpointSTUN},
	}}, nil)
	if want := []netip.AddrPort{v4, stun}; !slices.Equal(backend.eps, want) {
		t.Fatalf("endpoints before IPv6 bind = %v, want %v", backend.eps, want)
	}
	for _, port := range []uint16{53001, 53003} {
		backend.onUDPPortUpdate(router.PortUpdate{UDPPort: port, EndpointNetwork: "udp6"})
		want := []netip.AddrPort{v4, netip.AddrPortFrom(v6, port), stun}
		if !slices.Equal(backend.eps, want) {
			t.Fatalf("endpoints after IPv6 bind = %v, want %v", backend.eps, want)
		}
	}
}

func BenchmarkUnchangedEndpointStatus(b *testing.B) {
	var backend locoBackend
	status := &wgengine.Status{LocalAddrs: []tailcfg.Endpoint{
		{Addr: netip.MustParseAddrPort("192.0.2.1:53000"), Type: tailcfg.EndpointLocal},
		{Addr: netip.MustParseAddrPort("192.0.2.2:53001"), Type: tailcfg.EndpointSTUN},
	}}
	backend.onEngineStatus(status, nil)
	b.ReportAllocs()
	for b.Loop() {
		backend.onEngineStatus(status, nil)
	}
}
