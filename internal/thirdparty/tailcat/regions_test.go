package tailcat

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"tailscale.com/derp/derpserver"
	"tailscale.com/net/packet"
	"tailscale.com/net/tstun"
	"tailscale.com/tailcfg"
	"tailscale.com/tstest"
	"tailscale.com/types/ipproto"
	"tailscale.com/types/key"
	"tailscale.com/types/logger"
	"tailscale.com/wgengine/filter"
)

// Both independent TLS relays have no mesh and no STUN. The client joins
// the server's rendezvous while advertising a different reachable home.
func TestDifferentHomesCarryWireGuardStream(t *testing.T) {
	exerciseCrossRegionStream(t)
}

// Prime process-wide library workers, then measure complete engine lifecycles.
func TestRepeatedRelayTeardown(t *testing.T) {
	if !t.Run("warmup", exerciseCrossRegionStream) {
		return
	}
	tstest.ResourceCheck(t)
	for i := range 16 {
		if !t.Run(fmt.Sprintf("cycle-%02d", i), exerciseCrossRegionStream) {
			return
		}
	}
}

func exerciseCrossRegionStream(t *testing.T) {
	dm := independentRelays(t, 1234, 3012)
	private := key.NewNode()
	s := &Server{Region: dm.Regions[1234], AllowedClients: []key.NodePublic{private.Public()}, Logf: logger.Discard}
	s.OnTCP = func(port uint16) func(net.Conn) {
		if port != 22 {
			return nil
		}
		return func(c net.Conn) { defer c.Close(); io.Copy(c, c) }
	}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	s.SetRelayMap(dm, 1234)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := s.CheckRelay(ctx); err != nil {
		t.Fatal(err)
	}
	c := NewClient(s.ConnBlob())
	c.Key = private
	c.Logf = logger.Discard
	t.Cleanup(func() { c.Close() })
	if err := c.ensureStarted(ctx); err != nil {
		t.Fatal(err)
	}
	mc := c.lb.sys.MagicSock.Get()
	if mc.ForceSetNearestDERP(3012) != 3012 {
		t.Fatal("client home unavailable")
	}
	if _, err := c.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	conn, err := c.DialTCPPort(ctx, 22)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(6 * time.Second)); err != nil {
		t.Fatal(err)
	}
	packet := binary.BigEndian.AppendUint16(EncodeMeowPing(c.lb.pub, mc.DiscoPublicKey()), 3012)
	if _, err := mc.SendDERPPacketTo(s.lb.pub, 1234, packet); err != nil {
		t.Fatal(err)
	}
	for {
		s.lb.mu.Lock()
		peer := s.lb.clients[c.lb.pub]
		known := peer != nil && peer.HomeDERP == 3012
		s.lb.mu.Unlock()
		if known {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("host did not learn client home")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if c.lb.Status().Self.Relay != "3012" || s.Status().Self.Relay != "1234" {
		t.Fatal("fixture did not establish independent homes")
	}
	expanded := dm.Clone()
	expanded.Regions[7805] = independentRelays(t, 7805).Regions[7805]
	for index, config := range []*tailcfg.DERPMap{dm, expanded, dm} {
		if index != 0 {
			s.SetRelayMap(config, 1234)
		}
		s.lb.mu.Lock()
		peer := s.lb.clients[c.lb.pub]
		keptHome := peer != nil && peer.HomeDERP == 3012
		s.lb.mu.Unlock()
		if !keptHome {
			t.Fatal("map update lost the authenticated client home")
		}
		payload := []byte(fmt.Sprintf("cross-region authenticated stream %d", index))
		if _, err := conn.Write(payload); err != nil {
			t.Fatal(err)
		}
		received := make([]byte, len(payload))
		if _, err := io.ReadFull(conn, received); err != nil || !bytes.Equal(payload, received) {
			t.Fatalf("stream failed after map update %d: %v", index, err)
		}
	}
}

func independentRelays(t *testing.T, ids ...tailcfg.DERPRegionID) *tailcfg.DERPMap {
	t.Helper()
	dm := &tailcfg.DERPMap{Regions: map[tailcfg.DERPRegionID]*tailcfg.DERPRegion{}}
	for _, id := range ids {
		d := derpserver.New(key.NewNode(), logger.Discard)
		h := httptest.NewTLSServer(derpserver.Handler(d))
		t.Cleanup(func() { d.Close(); h.Close() })
		name := id.String()
		dm.Regions[id] = &tailcfg.DERPRegion{RegionID: id, RegionCode: name, Nodes: []*tailcfg.DERPNode{{Name: name, RegionID: id, HostName: "127.0.0.1", IPv4: "127.0.0.1", IPv6: "none", DERPPort: h.Listener.Addr().(*net.TCPAddr).Port, STUNPort: -1, CertName: fmt.Sprintf("sha256-raw:%x", sha256.Sum256(h.Certificate().Raw))}}}
	}
	return dm
}

// Impair authenticated TCP packets entering the client netstack. The real
// WireGuard path and TCP retransmissions remain active throughout the test.
func TestWireGuardStreamUnderLoss(t *testing.T) {
	dm := independentRelays(t, 1234)
	identity := key.NewNode()
	server := &Server{
		Region: dm.Regions[1234], AllowedClients: []key.NodePublic{identity.Public()},
		Logf: logger.Discard, ServedTCPPorts: []filter.PortRange{{First: 22, Last: 22}},
		OnTCP: func(uint16) func(net.Conn) {
			return func(conn net.Conn) { defer conn.Close(); io.Copy(conn, conn) }
		},
	}
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := server.CheckRelay(ctx); err != nil {
		t.Fatal(err)
	}
	client := NewClient(server.ConnBlob())
	client.Key, client.Logf = identity, logger.Discard
	t.Cleanup(func() { client.Close() })
	// Install the test hook before advertising the client or starting any flow.
	client.startMu.Lock()
	err := client.initLocked()
	client.startMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	tun := client.lb.sys.Tun.Get()
	previous := tun.PreFilterPacketInboundFromWireGuard
	var observed, dropped atomic.Uint64
	tun.PreFilterPacketInboundFromWireGuard = func(p *packet.Parsed, w *tstun.Wrapper) filter.Response {
		if p.IPProto == ipproto.TCP {
			if observed.Add(1)%7 == 0 {
				dropped.Add(1)
				return filter.DropSilently
			}
			time.Sleep(90 * time.Millisecond)
		}
		if previous != nil {
			return previous(p, w)
		}
		return filter.Accept
	}
	conn, err := client.DialTCPPort(ctx, 22)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	for n := 0; n < 32; n++ {
		payload := make([]byte, 1024)
		rand.Read(payload)
		if _, err := conn.Write(payload); err != nil {
			t.Fatal(err)
		}
		reply := make([]byte, len(payload))
		if _, err := io.ReadFull(conn, reply); err != nil || !bytes.Equal(payload, reply) {
			t.Fatalf("echo %d failed: %v", n, err)
		}
	}
	if dropped.Load() < 4 {
		t.Fatalf("insufficient impaired packets: %d", dropped.Load())
	}
	t.Logf("inbound TCP packets=%d dropped=%d delay=90ms", observed.Load(), dropped.Load())
}

func BenchmarkUnchangedRelayCatalog(b *testing.B) {
	backend := newLocoBackend(key.NewNode())
	backend.bootstrap.Store(1)
	backend.dm = &tailcfg.DERPMap{Regions: map[tailcfg.DERPRegionID]*tailcfg.DERPRegion{}}
	for id := tailcfg.DERPRegionID(1); id <= 3; id++ {
		backend.dm.Regions[id] = &tailcfg.DERPRegion{RegionID: id, Nodes: []*tailcfg.DERPNode{{Name: "relay", HostName: "localhost", RegionID: id}}}
	}
	worker := key.NewNode()
	nodes := []RelayNode{{Node: NodePublic{worker.Public()}, Disco: DiscoPublicForNode(worker), RegionID: 1}}
	backend.relayNodes = nodes
	s := Server{lb: backend}
	b.Run("roundtrip", func(b *testing.B) {
		for b.Loop() {
			ci, err := ParseConnBlob(s.ConnBlob())
			if err != nil || !slices.Equal(ci.RelayNodes, nodes) {
				b.Fatal(err)
			}
		}
	})
	b.Run("snapshot", func(b *testing.B) {
		for b.Loop() {
			if _, blob := s.RelayCatalogPublication(nodes, false); blob != "" {
				b.Fatal("redundant publication")
			}
		}
	})
}
