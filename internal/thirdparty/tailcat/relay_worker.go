package tailcat

import (
	"context"
	"errors"
	"hash/maphash"
	"net/netip"
	"sync"
	"time"

	"go4.org/mem"
	"golang.org/x/crypto/curve25519"
	"golang.org/x/time/rate"
	"tailscale.com/derp"
	"tailscale.com/disco"
	"tailscale.com/types/key"
	"tailscale.com/types/logger"
)

// RelayPacketConn is the upstream authenticated DERP signaling transport.
type RelayPacketConn interface {
	Recv() (derp.ReceivedMessage, error)
	Send(key.NodePublic, []byte) error
	Close() error
}
type workerLease struct {
	host      key.DiscoPublic
	requester key.DiscoPublic
	until     time.Time
	timer     *time.Timer
}

// RelayWorker owns one independent UDP listener and its authorized pairs.
type RelayWorker struct{ pool *pairRelay }

func NewRelayWorker(addrs []netip.AddrPort, logf logger.Logf) (*RelayWorker, error) {
	pool, err := newPairRelay(addrs, logf)
	if err != nil {
		return nil, err
	}
	return &RelayWorker{pool: pool}, nil
}

func (w *RelayWorker) Traffic(peer key.NodePublic) [2]uint64 { return w.pool.traffic(peer) }

// Serve handles upstream disco messages until cancellation. An authority outage
// preserves an existing pair only until its authenticated deadline.
func (w *RelayWorker) Serve(ctx context.Context, conn RelayPacketConn, identity key.NodePrivate, authorize func(context.Context, key.NodePublic, key.DiscoPublic) (time.Duration, error)) error {
	pool := w.pool
	defer pool.close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { <-ctx.Done(); conn.Close() }()
	priv := discoPrivateForNode(identity)
	var mu sync.Mutex
	leases := map[key.NodePublic]*workerLease{}
	pending := map[key.NodePublic]bool{}
	remove := func(node key.NodePublic) {
		if l := leases[node]; l != nil {
			l.timer.Stop()
			delete(leases, node)
			pool.remove(node)
		}
	}
	defer func() {
		mu.Lock()
		defer mu.Unlock()
		for node := range leases {
			remove(node)
		}
	}()
	apply := func(node key.NodePublic, from, host key.DiscoPublic, until time.Time) *workerLease {
		if !until.After(time.Now()) {
			remove(node)
			return nil
		}
		if l := leases[node]; l != nil {
			l.timer.Stop()
		}
		l := &workerLease{host: host, requester: from, until: until}
		leases[node] = l
		l.timer = time.AfterFunc(time.Until(until), func() {
			mu.Lock()
			defer mu.Unlock()
			if leases[node] == l {
				remove(node)
			}
		})
		return l
	}
	check := func(node key.NodePublic, host key.DiscoPublic) (time.Time, error) {
		start := time.Now()
		req, stop := context.WithTimeout(ctx, 1500*time.Millisecond)
		defer stop()
		duration, err := authorize(req, node, host)
		if duration < 0 || duration > 90*time.Second {
			return time.Time{}, errors.New("invalid pair lease")
		}
		return start.Add(duration), err
	}
	shardSeed := maphash.MakeSeed()
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(500 * time.Millisecond)
		var shard uint64
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			mu.Lock()
			snapshot := make(map[key.NodePublic]*workerLease, len(leases))
			for k, l := range leases {
				if maphash.Comparable(shardSeed, k)%8 == shard {
					snapshot[k] = l
				}
			}
			mu.Unlock()
			shard = (shard + 1) % 8
			var refresh sync.WaitGroup
			parallel := make(chan struct{}, 4)
			for node, l := range snapshot {
				parallel <- struct{}{}
				refresh.Add(1)
				go func() {
					defer refresh.Done()
					defer func() { <-parallel }()
					until, err := check(node, l.host)
					mu.Lock()
					defer mu.Unlock()
					if leases[node] != l {
						return
					}
					// Timer delivery can lag behind the authenticated deadline.
					if !l.until.After(time.Now()) {
						remove(node)
					} else if err == nil {
						apply(node, l.requester, l.host, until)
					}
				}()
			}
			refresh.Wait()
		}
	}()
	ingress := rate.NewLimiter(64, 64)
	var buckets [64]*rate.Limiter
	for i := range buckets {
		buckets[i] = rate.NewLimiter(2, 4)
	}
	slots := make(chan struct{}, 8)
	for ctx.Err() == nil {
		message, err := conn.Recv()
		if err != nil {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(time.Second):
				continue
			}
		}
		p, ok := message.(derp.ReceivedPacket)
		if !ok || p.Source.IsZero() || len(p.Data) > 512 || !ingress.Allow() {
			continue
		}
		if !buckets[maphash.Comparable(shardSeed, p.Source)%64].Allow() {
			continue
		}
		allocation := openAllocation(priv, p.Data)
		if allocation == nil {
			continue
		}
		from, host, shared, req := allocation.from, allocation.host, allocation.shared, allocation.request
		select {
		case slots <- struct{}{}:
		default:
			continue
		}
		wg.Add(1)
		go func(node key.NodePublic) {
			defer wg.Done()
			defer func() { <-slots }()
			mu.Lock()
			l := leases[node]
			if l != nil && (l.host != host || l.requester != from) {
				mu.Unlock()
				return
			}
			if l == nil {
				if pending[node] {
					mu.Unlock()
					return
				}
				pending[node] = true
			}
			mu.Unlock()
			if l == nil {
				until, err := check(node, host)
				mu.Lock()
				delete(pending, node)
				// Recheck capacity and expiration after the authority responds.
				if err != nil || leases[node] != nil || len(leases) >= 32 || !until.After(time.Now()) {
					mu.Unlock()
					return
				}
				l = apply(node, from, host, until)
				mu.Unlock()
			}
			mu.Lock()
			if l == nil || leases[node] != l || !l.until.After(time.Now()) {
				mu.Unlock()
				return
			}
			resp := pool.allocate(node, req)
			mu.Unlock()
			if resp != nil {
				pkt := append([]byte(disco.Magic), priv.Public().AppendTo(nil)...)
				_ = conn.Send(node, append(pkt, shared.Seal(resp.AppendMarshal(nil))...))
			}
		}(p.Source)
	}
	return nil
}

type relayAllocation struct {
	from, host key.DiscoPublic
	shared     key.DiscoShared
	request    *disco.AllocateUDPRelayEndpointRequest
}

func openAllocation(priv key.DiscoPrivate, packet []byte) *relayAllocation {
	src, ok := disco.Source(packet)
	if !ok {
		return nil
	}
	// Reject low-order Curve25519 inputs before NaCl precomputation.
	var scalar [32]byte
	scalar[0] = 8
	if _, err := curve25519.X25519(scalar[:], src); err != nil {
		return nil
	}
	from := key.DiscoPublicFromRaw32(mem.B(src))
	shared := priv.Shared(from)
	clear, ok := shared.Open(packet[len(disco.Magic)+32:])
	if !ok {
		return nil
	}
	msg, err := disco.Parse(clear)
	req, ok := msg.(*disco.AllocateUDPRelayEndpointRequest)
	if err != nil || !ok || req.Generation == 0 {
		return nil
	}
	a, b := req.ClientDisco[0], req.ClientDisco[1]
	if a.IsZero() || b.IsZero() || a.Compare(b) >= 0 || (from != a && from != b) {
		return nil
	}
	host := a
	if from == a {
		host = b
	}
	if _, err := curve25519.X25519(scalar[:], host.AppendTo(nil)); err != nil {
		return nil
	}

	return &relayAllocation{from: from, host: host, shared: shared, request: req}
}
