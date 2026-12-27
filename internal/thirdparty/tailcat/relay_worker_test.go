package tailcat

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tailscale.com/derp"
	"tailscale.com/disco"
	"tailscale.com/types/key"
)

type fixtureRelayDERP struct {
	inbox chan derp.ReceivedMessage
	out   chan []byte
	done  chan struct{}
	once  sync.Once
}

func (f *fixtureRelayDERP) Recv() (derp.ReceivedMessage, error) {
	select {
	case m := <-f.inbox:
		return m, nil
	case <-f.done:
		return nil, net.ErrClosed
	}
}
func (f *fixtureRelayDERP) Send(_ key.NodePublic, b []byte) error {
	select {
	case f.out <- b:
		return nil
	case <-f.done:
		return net.ErrClosed
	}
}
func (f *fixtureRelayDERP) Close() error { f.once.Do(func() { close(f.done) }); return nil }

func TestWorkerAuthorityOutageAndRevocation(t *testing.T) {
	socket, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	addr := socket.LocalAddr().(*net.UDPAddr).AddrPort()
	socket.Close()
	w, err := NewRelayWorker([]netip.AddrPort{addr}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	f := &fixtureRelayDERP{inbox: make(chan derp.ReceivedMessage), out: make(chan []byte, 2), done: make(chan struct{})}
	done := make(chan error, 1)
	host, relay := key.NewDisco(), key.NewNode()
	expiring, revoked, stable := key.NewNode(), key.NewNode(), key.NewNode()
	var outage atomic.Bool
	go func() {
		done <- w.Serve(ctx, f, relay, func(_ context.Context, node key.NodePublic, disco key.DiscoPublic) (time.Duration, error) {
			if disco != host.Public() {
				return 0, nil
			}
			switch node {
			case stable.Public():
				return 60 * time.Second, nil
			case revoked.Public():
				if outage.Load() {
					return 0, nil
				}
				return 60 * time.Second, nil
			case expiring.Public():
				if outage.Load() {
					return 0, errors.New("offline")
				}
				return 1200 * time.Millisecond, nil
			}
			return 0, nil
		})
	}()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	submit := func(k key.NodePrivate) {
		from := discoPrivateForNode(k)
		m := disco.AllocateUDPRelayEndpointRequest{Generation: 1, ClientDisco: key.NewSortedPairOfDiscoPublic(from.Public(), host.Public()).Get()}
		b := append([]byte(disco.Magic), from.Public().AppendTo(nil)...)
		shared := from.Shared(DiscoPublicForNode(relay).DiscoPublic)
		f.inbox <- derp.ReceivedPacket{Source: k.Public(), Data: append(b, shared.Seal(m.AppendMarshal(nil))...)}
		select {
		case out := <-f.out:
			body, ok := shared.Open(out[len(disco.Magic)+32:])
			if !ok {
				t.Fatal("response authentication failed")
			}
			parsed, err := disco.Parse(body)
			r, ok := parsed.(*disco.AllocateUDPRelayEndpointResponse)
			if err != nil || !ok || r.ClientDisco != m.ClientDisco || r.VNI == 0 {
				t.Fatal("unexpected allocation")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("missing allocation")
		}
	}
	submit(expiring)
	submit(revoked)
	submit(stable)
	outage.Store(true)
	active := func(k key.NodePrivate) bool {
		w.pool.mu.Lock()
		defer w.pool.mu.Unlock()
		_, ok := w.pool.slots[k.Public()]
		return ok
	}
	if !active(expiring) {
		t.Fatal("existing lease cut short")
	}
	deadline := time.Now().Add(6 * time.Second)
	for active(expiring) || active(revoked) {
		if time.Now().After(deadline) {
			t.Fatal("expired or revoked allocation still present")
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !active(stable) {
		t.Fatal("unrelated lease removed")
	}
}

func TestRelayCountersBeforeServerStarts(t *testing.T) {
	var server Server
	if counts := server.PeerRelayTraffic(key.NewNode().Public()); counts != ([2]uint64{}) {
		t.Fatalf("unexpected pre-start traffic: %v", counts)
	}
}
