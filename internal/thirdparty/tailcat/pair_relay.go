package tailcat

import (
	"errors"
	"net/netip"
	"sync"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/thirdparty/udprelay"
	"golang.org/x/time/rate"
	"tailscale.com/control/controlknobs"
	"tailscale.com/disco"
	"tailscale.com/types/key"
	"tailscale.com/types/logger"
	"tailscale.com/types/views"
	"tailscale.com/util/eventbus"
	"tailscale.com/util/usermetric"
	"tailscale.com/wgengine/magicsock"
)

type pairSlot struct {
	vni     uint32
	keys    key.SortedPairOfDiscoPublic
	limiter *rate.Limiter
}
type pairRelay struct {
	mu        sync.Mutex
	closed    bool
	addresses []netip.AddrPort
	slots     map[key.NodePublic]pairSlot
	server    *udprelay.Server
	limiter   *rate.Limiter
	logf      logger.Logf
}

func newPairRelay(addresses []netip.AddrPort, logf logger.Logf) (*pairRelay, error) {
	if len(addresses) == 0 || len(addresses) > 8 {
		return nil, errors.New("UDP relay requires 1 to 8 addresses on the same port")
	}
	seen := map[netip.AddrPort]bool{}
	for _, a := range addresses {
		if !a.IsValid() || a.Addr().IsUnspecified() || a.Addr().IsMulticast() || a.Addr().Zone() != "" || a.Port() == 0 || a.Port() != addresses[0].Port() || seen[a] {
			return nil, errors.New("invalid UDP relay address or port")
		}
		seen[a] = true
	}
	return &pairRelay{addresses: addresses, slots: make(map[key.NodePublic]pairSlot), limiter: rate.NewLimiter(16, 32), logf: logf}, nil
}
func (p *pairRelay) listen(b *locoBackend) {
	ec := b.sys.Bus.Get().Client("tailcat-pair-relay")
	pub := eventbus.Publish[magicsock.UDPRelayAllocResp](ec)
	eventbus.SubscribeFunc(ec, func(req magicsock.UDPRelayAllocReq) {
		// Serialize the allow decision and allocation with RemoveAllowedClient.
		b.mu.Lock()
		node := b.clients[req.RxFromNodeKey]
		var resp *disco.AllocateUDPRelayEndpointResponse
		if req.Message != nil && b.allowedClients[req.RxFromNodeKey] && node != nil && node.DiscoKey == req.RxFromDiscoKey && node.DiscoKey != b.discoPublic() && req.Message.ClientDisco == key.NewSortedPairOfDiscoPublic(node.DiscoKey, b.discoPublic()).Get() {
			resp = p.allocate(req.RxFromNodeKey, req.Message)
		}
		b.mu.Unlock()
		if resp != nil {
			go pub.Publish(magicsock.UDPRelayAllocResp{ReqRxFromNodeKey: req.RxFromNodeKey, ReqRxFromDiscoKey: req.RxFromDiscoKey, Message: resp})
		}
	})
}

func (p *pairRelay) allocate(peer key.NodePublic, req *disco.AllocateUDPRelayEndpointRequest) *disco.AllocateUDPRelayEndpointResponse {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	pair := key.NewSortedPairOfDiscoPublic(req.ClientDisco[0], req.ClientDisco[1])
	slot, ok := p.slots[peer]
	if !ok {
		for _, existing := range p.slots {
			if existing.keys == pair {
				return nil
			}
		}
	}
	if ok && (slot.keys != pair || !slot.limiter.Allow()) {
		return nil
	}
	if (!ok && len(p.slots) >= 32) || !p.limiter.Allow() {
		return nil
	}
	if p.server == nil {
		server, err := udprelay.NewServer(p.logf, p.addresses[0].Port(), true, new(usermetric.Registry), new(controlknobs.Knobs))
		if err != nil {
			p.logf("UDP relay bind failed: %v", err)
			return nil
		}
		server.SetStaticAddrPorts(views.SliceOf(p.addresses))
		p.server = server
	}
	e, err := p.server.AllocateEndpoint(req.ClientDisco[0], req.ClientDisco[1])
	if err != nil {
		return nil
	}
	if !ok {
		slot = pairSlot{keys: pair, limiter: rate.NewLimiter(rate.Every(time.Second), 3)}
	}
	slot.vni = e.VNI
	p.slots[peer] = slot
	return &disco.AllocateUDPRelayEndpointResponse{
		Generation: req.Generation,
		UDPRelayEndpoint: disco.UDPRelayEndpoint{
			ServerDisco: e.ServerDisco, ClientDisco: e.ClientDisco,
			LamportID: e.LamportID, VNI: e.VNI, BindLifetime: e.BindLifetime.Duration,
			SteadyStateLifetime: e.SteadyStateLifetime.Duration, AddrPorts: e.AddrPorts,
		},
	}
}

func (p *pairRelay) remove(peer key.NodePublic) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if slot, ok := p.slots[peer]; ok {
		for _, session := range p.server.GetSessions() {
			if session.VNI == slot.vni {
				p.logf("released UDP relay pair: bytesTxA=%d bytesTxB=%d", session.Client1.BytesTx, session.Client2.BytesTx)
				break
			}
		}
		p.server.RevokeEndpoint(slot.keys)
		delete(p.slots, peer)
	}
}
func (p *pairRelay) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	if p.server != nil {
		p.server.Close()
	}
	clear(p.slots)
}

// PeerRelayTraffic reports upstream bytes on each authenticated leg of the active pair.
func (s *Server) PeerRelayTraffic(peer key.NodePublic) (counts [2]uint64) {
	if s.lb == nil {
		return counts
	}
	return s.lb.pairRelay.traffic(peer)
}
func (p *pairRelay) traffic(peer key.NodePublic) (counts [2]uint64) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	slot, ok := p.slots[peer]
	if !ok {
		return
	}
	for _, session := range p.server.GetSessions() {
		if session.VNI == slot.vni {
			return [2]uint64{uint64(session.Client1.BytesTx), uint64(session.Client2.BytesTx)}
		}
	}
	return
}
