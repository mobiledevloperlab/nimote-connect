package udprelay

import (
	"net/netip"
	"testing"
	"time"

	"golang.org/x/time/rate"
	"tailscale.com/types/key"
	"tailscale.com/types/views"
	"tailscale.com/util/usermetric"
)

func TestRevokeOneBoundPair(t *testing.T) {
	server, err := NewServer(t.Logf, 0, true, new(usermetric.Registry), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	addr := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), server.uc4Port)
	server.SetStaticAddrPorts(views.SliceOf([]netip.AddrPort{addr}))
	type pair struct {
		a, b *testClient
		keys key.SortedPairOfDiscoPublic
	}
	open := func() pair {
		x, y := key.NewDisco(), key.NewDisco()
		e, err := server.AllocateEndpoint(x.Public(), y.Public())
		if err != nil {
			t.Fatal(err)
		}
		a := newTestClient(t, e.VNI, addr, x, y.Public(), e.ServerDisco)
		b := newTestClient(t, e.VNI, addr, y, x.Public(), e.ServerDisco)
		t.Cleanup(a.close)
		t.Cleanup(b.close)
		a.handshake(t)
		b.handshake(t)
		return pair{a, b, key.NewSortedPairOfDiscoPublic(x.Public(), y.Public())}
	}
	first, second := open(), open()
	echo := func(p pair) {
		p.a.writeDataPkt(t, []byte("accepted"))
		if got := string(p.b.readDataPkt(t)); got != "accepted" {
			t.Fatal(got)
		}
	}
	echo(first)
	echo(second)
	server.RevokeEndpoint(first.keys)
	first.a.writeDataPkt(t, []byte("removed"))
	first.b.uc.SetReadDeadline(time.Now().Add(120 * time.Millisecond))
	if _, err := first.b.uc.Read(make([]byte, 256)); err == nil {
		t.Fatal("removed pair forwarded data")
	}
	echo(second)
	// Exercise the actual token bucket at the data dispatcher.
	server.mu.Lock()
	e := server.serverEndpointByDisco[second.keys]
	e.mu.Lock()
	e.bandwidth = rate.NewLimiter(1, 1)
	e.mu.Unlock()
	server.mu.Unlock()
	second.a.writeDataPkt(t, []byte("larger than configured burst"))
	second.b.uc.SetReadDeadline(time.Now().Add(120 * time.Millisecond))
	if _, err := second.b.uc.Read(make([]byte, 256)); err == nil {
		t.Fatal("over-budget datagram forwarded")
	}
}
