// Package tailcattransport contains the production Tailcat data-plane wrapper.
package tailcattransport

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"

	"github.com/mobiledevloperlab/nimote-connect/internal/thirdparty/tailcat"
	_ "tailscale.com/feature/portmapper" // Register gateway mapping for magicsock's UDP socket.
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
	"tailscale.com/wgengine/filter"
)

const (
	// SSHAddress is the only host service exposed by Nimote Connect V1.
	SSHAddress = "127.0.0.1:22"
	sshPort    = uint16(22)
)

// Server is a Tailcat server exposing only the host's loopback OpenSSH port.
type Server struct {
	tailcat *tailcat.Server
	cancel  context.CancelFunc
	target  string

	closeOnce sync.Once
	closeErr  error
	wg        sync.WaitGroup

	mu     sync.Mutex
	closed bool
	active map[net.Conn]netip.Addr
	peers  map[netip.Addr]key.NodePublic // nil for unrestricted servers
}

// StartAuthorizedSSHServer starts with no client authorized. A discarded random
// key avoids Tailcat's empty-allowlist-means-allow-all behavior.
func StartAuthorizedSSHServer(node key.NodePrivate, region *tailcfg.DERPRegion, relays ...tailcat.RelayNode) (*Server, error) {
	if raw := os.Getenv("NIMOTE_CONNECT_PEER_RELAY_NODE"); raw != "" {
		var identity struct {
			Node     key.NodePublic
			Disco    key.DiscoPublic
			RegionID int
		}
		if err := json.Unmarshal([]byte(raw), &identity); err != nil || identity.Node.IsZero() || identity.Node == node.Public() || identity.Disco.IsZero() || identity.RegionID < 1 || identity.RegionID > 65535 || os.Getenv("NIMOTE_CONNECT_PEER_RELAY_ENDPOINTS") != "" {
			return nil, fmt.Errorf("invalid independent UDP relay configuration")
		}
		relays = []tailcat.RelayNode{{Node: tailcat.NodePublic{NodePublic: identity.Node}, Disco: tailcat.DiscoPublic{DiscoPublic: identity.Disco}, RegionID: identity.RegionID}}
	}
	if !tailcat.ValidRelayNodes(relays, node.Public(), tailcat.DiscoPublicForNode(node).DiscoPublic) {
		return nil, fmt.Errorf("invalid independent relay catalog")
	}
	var pool []netip.AddrPort
	if value := os.Getenv("NIMOTE_CONNECT_PEER_RELAY_ENDPOINTS"); value != "" {
		relays = nil
		for _, raw := range strings.Split(value, ",") {
			addr, err := netip.ParseAddrPort(strings.TrimSpace(raw))
			if err != nil {
				return nil, fmt.Errorf("invalid NIMOTE_CONNECT_PEER_RELAY_ENDPOINTS: %w", err)
			}
			pool = append(pool, addr)
		}
	}
	return startServer(SSHAddress, sshPort, func(tc *tailcat.Server) {
		tc.RelayNodes = relays
		tc.PeerRelayEndpoints = pool
		tc.Region = region
		tc.Key = node
		tc.AllowedClients = []key.NodePublic{key.NewNode().Public()}
	})
}

func (s *Server) AllowClient(node key.NodePublic) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.peers == nil {
		return
	}
	addr := tailcat.ClientAddress(node)
	if existing, ok := s.peers[addr]; ok && existing != node {
		return
	}
	s.peers[addr] = node
	s.tailcat.AddAllowedClient(node)
}

// RemoveClient closes only this peer's sockets and removes its WireGuard state.
func (s *Server) RemoveClient(node key.NodePublic) {
	addr := tailcat.ClientAddress(node)
	s.mu.Lock()
	if s.closed || s.peers[addr] != node {
		s.mu.Unlock()
		return
	}
	delete(s.peers, addr)
	var connections []net.Conn
	for conn, peer := range s.active {
		if peer == addr {
			delete(s.active, conn)
			connections = append(connections, conn)
		}
	}
	s.tailcat.RemoveAllowedClient(node)
	s.mu.Unlock()
	for _, conn := range connections {
		_ = conn.Close()
	}
}

// startServer allows hermetic tests to use a high loopback target port while
// the exported production entry point remains fixed to OpenSSH on port 22.
func startServer(target string, port uint16, configure func(*tailcat.Server)) (*Server, error) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		cancel: cancel,
		target: target,
		active: make(map[net.Conn]netip.Addr),
	}

	tc := &tailcat.Server{
		ServedTCPPorts: []filter.PortRange{{First: port, Last: port}},
		Logf:           discardLogf,
	}
	tc.OnTCP = func(requestedPort uint16) func(net.Conn) {
		if requestedPort != port {
			return nil
		}
		return func(tunnel net.Conn) {
			s.proxy(ctx, tunnel)
		}
	}
	if configure != nil {
		configure(tc)
	}
	if len(tc.AllowedClients) > 0 {
		s.peers = make(map[netip.Addr]key.NodePublic, len(tc.AllowedClients))
		for _, peer := range tc.AllowedClients {
			s.peers[tailcat.ClientAddress(peer)] = peer
		}
	}
	if err := validateRegion(tc.Region, false); err != nil {
		cancel()
		return nil, fmt.Errorf("select Tailcat relay: %w", err)
	}
	s.tailcat = tc

	if err := tc.Start(); err != nil {
		cancel()
		_ = tc.Close()
		return nil, fmt.Errorf("start Tailcat server: %w", err)
	}
	return s, nil
}

func discardLogf(string, ...any) {}

func (s *Server) proxy(ctx context.Context, tunnel net.Conn) {
	if !s.beginProxy(tunnel) {
		_ = tunnel.Close()
		return
	}
	defer s.wg.Done()
	defer s.untrack(tunnel)

	local, err := (&net.Dialer{}).DialContext(ctx, "tcp", s.target)
	if err != nil {
		_ = tunnel.Close()
		return
	}
	if !s.track(local, tunnel) {
		_ = tunnel.Close()
		_ = local.Close()
		return
	}
	defer s.untrack(local)

	if os.Getenv("NIMOTE_CONNECT_PROFILE") == "1" {
		s.profileProxy(tunnel, local)
		return
	}
	tailcat.ProxyConns(tunnel, local)
}

func (s *Server) beginProxy(tunnel net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	var peer netip.Addr
	if s.peers != nil {
		addr, ok := tunnel.RemoteAddr().(*net.TCPAddr)
		if !ok {
			return false
		}
		peer = addr.AddrPort().Addr()
		if _, allowed := s.peers[peer]; !allowed {
			return false
		}
	}
	s.active[tunnel] = peer
	s.wg.Add(1)
	return true
}

func (s *Server) track(conn, tunnel net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	peer, active := s.active[tunnel]
	if s.closed || !active {
		return false
	}
	s.active[conn] = peer
	return true
}

func (s *Server) untrack(conn net.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.active, conn)
}

// Address returns the ephemeral Tailcat connection metadata.
func (s *Server) Address() string {
	return string(s.tailcat.ConnBlob())
}

// Close releases Tailcat and all active proxy connections.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.cancel()
		s.closeActive()
		s.closeErr = s.tailcat.Close()
		s.wg.Wait()
	})
	return s.closeErr
}

func (s *Server) closeActive() {
	s.mu.Lock()
	s.closed = true
	connections := make([]net.Conn, 0, len(s.active))
	for conn := range s.active {
		connections = append(connections, conn)
	}
	s.mu.Unlock()

	for _, conn := range connections {
		_ = conn.Close()
	}
}

func (s *Server) CheckRelay(ctx context.Context) error { return s.tailcat.CheckRelay(ctx) }

func (s *Server) SetRelayMap(dm *tailcfg.DERPMap, home tailcfg.DERPRegionID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.tailcat.SetRelayMap(dm, home)
	}
}

func (s *Server) CheckRegion(ctx context.Context, region tailcfg.DERPRegionID) error {
	return s.tailcat.CheckRegion(ctx, region)
}

func (s *Server) SetRelayNodes(nodes []tailcat.RelayNode) {
	s.tailcat.SetRelayNodes(nodes)
}

func (s *Server) RelayCatalogPublication(nodes []tailcat.RelayNode, force bool) (string, string) {
	node, blob := s.tailcat.RelayCatalogPublication(nodes, force)
	return node, string(blob)
}
