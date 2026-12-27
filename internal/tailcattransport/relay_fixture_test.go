package tailcattransport

import (
	"crypto/sha256"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"sync"
	"testing"

	"tailscale.com/derp/derpserver"
	"tailscale.com/envknob"
	"tailscale.com/net/stun/stuntest"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
	"tailscale.com/types/nettype"
)

func TestMain(m *testing.M) {
	// Magicsock may still be starting a port-mapper worker during shutdown.
	// Fix the process-wide setting before starting any sockets.
	envknob.Setenv("TS_DISABLE_PORTMAPPER", "true")
	os.Exit(m.Run())
}

func localVerifiedRelay(t *testing.T) *tailcfg.DERPMap {
	t.Helper()
	return localVerifiedRelayWithSTUN(t, nettype.Std{})
}

func localVerifiedRelayWithSTUN(t *testing.T, packets nettype.PacketListener) *tailcfg.DERPMap {
	t.Helper()
	dm, _ := localRelayWithStop(t, packets)
	return dm
}

func localRelayWithStop(t *testing.T, packets nettype.PacketListener) (*tailcfg.DERPMap, func()) {
	t.Helper()
	server := derpserver.New(key.NewNode(), discardLogf)
	relay := httptest.NewTLSServer(derpserver.Handler(server))
	stun, cleanup := stuntest.ServeWithPacketListener(t, packets)
	stop := sync.OnceFunc(func() { server.Close(); relay.Close(); cleanup() })
	t.Cleanup(stop)
	// Verify the exact test certificate via the upstream certificate-pin API.
	pin := fmt.Sprintf("sha256-raw:%x", sha256.Sum256(relay.Certificate().Raw))
	ipv6 := "none"
	if stun.IP.To4() == nil {
		ipv6 = stun.IP.String()
	}
	return &tailcfg.DERPMap{Regions: map[tailcfg.DERPRegionID]*tailcfg.DERPRegion{1: {RegionID: 1, RegionCode: "local", Nodes: []*tailcfg.DERPNode{{Name: "local1", RegionID: 1, HostName: "127.0.0.1", IPv4: "127.0.0.1", IPv6: ipv6, CertName: pin, DERPPort: relay.Listener.Addr().(*net.TCPAddr).Port, STUNPort: stun.Port}}}}}, stop
}
