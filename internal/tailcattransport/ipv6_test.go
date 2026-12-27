package tailcattransport

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"syscall"
	"testing"
	"time"

	localtailcat "github.com/mobiledevloperlab/nimote-connect/internal/thirdparty/tailcat"
	"github.com/tailscale/tailcat"
	"tailscale.com/envknob"
	"tailscale.com/types/key"
)

type boundPacketListener struct{ net.PacketConn }

func (l boundPacketListener) ListenPacket(context.Context, string, string) (net.PacketConn, error) {
	return l.PacketConn, nil
}

func TestNativeIPv6DirectForward(t *testing.T) {
	if os.Getenv("TS_DEBUG_ALWAYS_USE_DERP") == "true" {
		t.Skip("UDP transport disabled by the DERP diagnostic setting")
	}
	udp6, err := net.ListenPacket("udp6", "[::1]:0")
	if errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EADDRNOTAVAIL) {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	envknob.SetenvForTest(t, "TS_DEBUG_OMIT_LOCAL_ADDRS", "true")
	region := localVerifiedRelayWithSTUN(t, boundPacketListener{udp6}).Regions[1]

	backend, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = backend.Close() })
	go echoConnections(backend)

	clientKey := key.NewNode()
	const virtualPort = 22
	server, err := startServer(backend.Addr().String(), virtualPort, func(tc *localtailcat.Server) {
		tc.Region = region
		tc.AllowedClients = []key.NodePublic{clientKey.Public()}
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	client := tailcat.NewClient(tailcat.ConnBlob(server.Address()))
	client.Key = clientKey
	client.Logf = discardLogf
	t.Cleanup(func() { _ = client.Close() })

	deadline := time.Now().Add(25 * time.Second)
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	if err := pingUntilReady(ctx, client); err != nil {
		t.Fatal(err)
	}
	for {
		attempt, stop := context.WithTimeout(ctx, 2*time.Second)
		route, err := client.DiscoPing(attempt)
		stop()
		if err == nil && route.Endpoint != "" {
			endpoint, err := netip.ParseAddrPort(route.Endpoint)
			if err != nil || endpoint.Addr() != netip.IPv6Loopback() {
				t.Fatalf("expected IPv6 loopback route, got %q (%v)", route.Endpoint, err)
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("no IPv6 direct route: %v", ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}

	conn, err := client.DialTCPPort(ctx, virtualPort)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	const message = "ipv6"
	if _, err := io.WriteString(conn, message); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, len(message))
	if _, err := io.ReadFull(conn, reply); err != nil || string(reply) != message {
		t.Fatalf("forward reply %q: %v", reply, err)
	}
	peer := server.tailcat.Status().Peer[clientKey.Public()]
	if peer == nil {
		t.Fatal("authorized peer missing from Host transport status")
	}
	endpoint, err := netip.ParseAddrPort(peer.CurAddr)
	if err != nil || endpoint.Addr() != netip.IPv6Loopback() {
		t.Fatalf("Host route after forwarding = %q, want IPv6 loopback", peer.CurAddr)
	}
}
