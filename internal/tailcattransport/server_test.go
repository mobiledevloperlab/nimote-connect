package tailcattransport

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"sort"
	"strconv"
	"testing"
	"time"

	localtailcat "github.com/mobiledevloperlab/nimote-connect/internal/thirdparty/tailcat"
	"github.com/tailscale/tailcat"
	"tailscale.com/feature/buildfeatures"
	"tailscale.com/net/portmapper/portmappertype"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

func TestGatewayPortMapperIsLinked(t *testing.T) {
	if !buildfeatures.HasPortMapper {
		t.Skip("port mapping disabled by build tags")
	}
	if _, ok := portmappertype.HookNewPortMapper.GetOk(); !ok {
		t.Fatal("Connect must link the upstream UDP port mapper")
	}
}

func TestAuthorizedServerOnlyForwardsLoopbackSSH(t *testing.T) {
	server, err := StartAuthorizedSSHServer(key.NewNode(), localVerifiedRelay(t).Regions[1])
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	if server.target != "127.0.0.1:22" || server.tailcat.OnTCP(22) == nil {
		t.Fatal("server must forward virtual TCP 22 to loopback OpenSSH")
	}
	if server.tailcat.OnTCP(47831) != nil || server.tailcat.OnTCPForward != nil {
		t.Fatal("server must not provide a Host API or subnet forward")
	}
}

func TestServerExposesOnlyConfiguredSSHPort(t *testing.T) {
	derpMap := localVerifiedRelay(t)
	region := derpMap.Regions[1]
	if region == nil {
		t.Fatal("local DERP region is missing")
	}

	backend, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	go echoConnections(backend)

	_, portString, err := net.SplitHostPort(backend.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	portNumber, err := strconv.ParseUint(portString, 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(portNumber)

	server, err := startServer(backend.Addr().String(), port, func(tc *localtailcat.Server) {
		configuredRegion := *region
		configuredRegion.RegionID = 302
		configuredRegion.Nodes = make([]*tailcfg.DERPNode, len(region.Nodes))
		for index, node := range region.Nodes {
			nodeCopy := *node
			nodeCopy.RegionID = 302
			configuredRegion.Nodes[index] = &nodeCopy
		}
		tc.Region = &configuredRegion
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if got := server.tailcat.Region.RegionID; got != 302 {
		t.Fatalf("running server region ID = %d; want ID 302", got)
	}
	probeCtx, cancelProbe := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelProbe()
	if err := server.CheckRelay(probeCtx); err != nil {
		t.Fatal(err)
	}
	parsedAddress, err := tailcat.ParseConnBlob(tailcat.ConnBlob(server.Address()))
	if err != nil {
		t.Fatal(err)
	}
	if len(parsedAddress.Region) != 1 || parsedAddress.Region[0].Nodes[0].Name != region.Nodes[0].Name {
		t.Fatal("embedded region or node identity changed")
	}
	if got := parsedAddress.Region[0].RegionID; got != server.tailcat.Region.RegionID {
		t.Fatalf("connection metadata region ID = %d; running server uses %d", got, server.tailcat.Region.RegionID)
	}
	if got := server.tailcat.ServedTCPPorts; len(got) != 1 || got[0].First != port || got[0].Last != port {
		t.Fatalf("served ports = %+v; want only %d", got, port)
	}
	otherPort := uint16(1)
	if port == otherPort {
		otherPort = 2
	}
	if handler := server.tailcat.OnTCP(otherPort); handler != nil {
		t.Fatal("server accepted a TCP port outside the SSH allow-list")
	}

	started := time.Now()
	client := tailcat.NewClient(tailcat.ConnBlob(server.Address()))
	client.Logf = discardLogf
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := pingUntilReady(ctx, client); err != nil {
		t.Fatalf("Tailcat handshake: %v", err)
	}
	registered := time.Since(started)
	connection, err := client.DialTCPPort(ctx, port)
	if err != nil {
		t.Fatal(err)
	}
	setup := time.Since(started)
	defer connection.Close()
	const message = "phase-two-tailcat"
	if _, err := io.WriteString(connection, message); err != nil {
		t.Fatal(err)
	}
	response := make([]byte, len(message))
	if _, err := io.ReadFull(connection, response); err != nil {
		t.Fatal(err)
	}
	if got := string(response); got != message {
		t.Fatalf("response = %q; want %q", got, message)
	}
	route, err := client.DiscoPing(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("TS_DEBUG_ALWAYS_USE_DERP") == "true" {
		if route.Endpoint != "" || route.DERPRegionID != 302 {
			t.Fatal("forced relay was not observed")
		}
		t.Log("observed route: DERP Relay")
	} else if route.Endpoint != "" {
		t.Log("observed route: Direct P2P")
	} else {
		t.Log("observed route: DERP Relay")
	}
	if os.Getenv("NIMOTE_TRANSPORT_PROFILE") == "1" {
		if err := connection.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
			t.Fatal(err)
		}
		samples := make([]time.Duration, 100)
		for i := range samples {
			sent := []byte{byte(i)}
			t0 := time.Now()
			if _, err := connection.Write(sent); err != nil {
				t.Fatal(err)
			}
			if _, err := io.ReadFull(connection, response[:1]); err != nil {
				t.Fatal(err)
			}
			samples[i] = time.Since(t0)
			if response[0] != sent[0] {
				t.Fatal("unexpected echo")
			}
		}
		sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
		t.Logf("setup_us=%d register_us=%d dial_us=%d disco_rtt_us=%.0f echo_us p50=%d p95=%d p99=%d", setup.Microseconds(), registered.Microseconds(), (setup - registered).Microseconds(), route.LatencySeconds*1e6, samples[49].Microseconds(), samples[94].Microseconds(), samples[98].Microseconds())
		payload := bytes.Repeat([]byte(message), (10<<20)/len(message)+1)[:10<<20]
		received := make([]byte, len(payload))
		done := make(chan error, 1)
		t0 := time.Now()
		go func() { _, err := io.Copy(connection, bytes.NewReader(payload)); done <- err }()
		if _, err := io.ReadFull(connection, received); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		elapsed := time.Since(t0)
		if !bytes.Equal(payload, received) {
			t.Fatal("bulk echo mismatch")
		}
		routeCtx, cancelRoute := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelRoute()
		endRoute, err := client.DiscoPing(routeCtx)
		if err != nil {
			t.Fatal(err)
		}
		if endRoute.Endpoint != route.Endpoint || endRoute.DERPRegionID != route.DERPRegionID {
			t.Fatal("route changed during sample")
		}
		t.Logf("bulk_echo_MiB_s=%.2f", 10/elapsed.Seconds())
	}
}

func pingUntilReady(ctx context.Context, client *tailcat.Client) error {
	var lastErr error
	for ctx.Err() == nil {
		attemptCtx, cancel := context.WithTimeout(ctx, time.Second)
		_, lastErr = client.Ping(attemptCtx)
		cancel()
		if lastErr == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return lastErr
		case <-time.After(25 * time.Millisecond):
		}
	}
	return lastErr
}

func echoConnections(listener net.Listener) {
	for {
		connection, err := listener.Accept()
		if err != nil {
			return
		}
		go func() {
			defer connection.Close()
			_, _ = io.Copy(connection, connection)
		}()
	}
}

func TestWireGuardPeerRevocationLeavesOtherClientsConnected(t *testing.T) {
	region := localVerifiedRelay(t).Regions[1]
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go echoConnections(listener)
	port := uint16(listener.Addr().(*net.TCPAddr).Port)
	allowed := key.NewNode()
	server, err := startServer(listener.Addr().String(), port, func(tc *localtailcat.Server) {
		tc.Region = region
		tc.AllowedClients = []key.NodePublic{key.NewNode().Public()}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	unknown := tailcat.NewClient(tailcat.ConnBlob(server.Address()))
	unknown.Logf = discardLogf
	defer unknown.Close()
	deniedCtx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	_, err = unknown.Ping(deniedCtx)
	cancel()
	if err == nil {
		t.Fatal("unlisted WireGuard peer accepted")
	}
	server.AllowClient(allowed.Public())
	authorized := tailcat.NewClient(tailcat.ConnBlob(server.Address()))
	authorized.Key = allowed
	authorized.Logf = discardLogf
	defer authorized.Close()
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	if err := pingUntilReady(ctx, authorized); err != nil {
		t.Fatal("authorized peer did not connect:", err)
	}
	connection, err := authorized.DialTCPPort(ctx, port)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	connection.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := connection.Write([]byte("a")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(connection, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	deniedCtx, cancel = context.WithTimeout(context.Background(), 300*time.Millisecond)
	_, err = unknown.Ping(deniedCtx)
	cancel()
	if err == nil {
		t.Fatal("unknown key accepted alongside authorized peer")
	}
	second := tailcat.NewClient(tailcat.ConnBlob(server.Address()))
	second.Key = key.NewNode()
	second.Logf = discardLogf
	defer second.Close()
	server.AllowClient(second.Key.Public())
	if err := pingUntilReady(ctx, second); err != nil {
		t.Fatal("second authorized peer did not connect:", err)
	}
	remaining, err := second.DialTCPPort(ctx, port)
	if err != nil {
		t.Fatal(err)
	}
	defer remaining.Close()
	checkEcho := func() {
		t.Helper()
		if err := remaining.SetDeadline(time.Now().Add(6 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := remaining.Write([]byte("b")); err != nil {
			t.Fatal(err)
		}
		var response [1]byte
		if _, err := io.ReadFull(remaining, response[:]); err != nil || response[0] != 'b' {
			t.Fatalf("other peer lost its connection: %q, %v", response[:], err)
		}
	}
	checkEcho()
	addressBefore := server.Address()
	server.RemoveClient(allowed.Public())
	if server.Address() != addressBefore {
		t.Fatal("peer removal changed the host identity or relay metadata")
	}
	server.mu.Lock()
	remainingSockets := len(server.active)
	server.mu.Unlock()
	if remainingSockets != 2 {
		t.Fatalf("expected only the other peer's two proxy sockets, got %d", remainingSockets)
	}
	checkEcho()
	connection.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := connection.Read(make([]byte, 1)); err == nil {
		t.Fatal("revoked peer retained its TCP session")
	}
	retry := tailcat.NewClient(tailcat.ConnBlob(addressBefore))
	retry.Key = allowed
	retry.Logf = discardLogf
	defer retry.Close()
	deniedCtx, cancel = context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	if _, err := retry.Ping(deniedCtx); err == nil {
		t.Fatal("revoked peer could reconnect")
	}

}
