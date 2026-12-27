package poc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"

	"github.com/tailscale/tailcat"
	"tailscale.com/wgengine/filter"
)

const (
	sshHost = "127.0.0.1"
	sshPort = uint16(22)
)

// Server is the server side of the standalone Tailcat SSH PoC.
type Server struct {
	tailcat *tailcat.Server
	cancel  context.CancelFunc

	closeOnce sync.Once
	closeErr  error
	wg        sync.WaitGroup

	mu     sync.Mutex
	closed bool
	active map[net.Conn]struct{}
}

// StartSSHServer starts a Tailcat server that exposes only 127.0.0.1:22.
func StartSSHServer() (*Server, error) {
	return startServer(net.JoinHostPort(sshHost, fmt.Sprint(sshPort)), sshPort, nil)
}

// startServer accepts test-only configuration while the exported PoC remains
// hard-coded to the system OpenSSH endpoint.
func startServer(target string, port uint16, configure func(*tailcat.Server)) (*Server, error) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		cancel: cancel,
		active: make(map[net.Conn]struct{}),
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
			s.proxy(ctx, tunnel, target)
		}
	}
	if configure != nil {
		configure(tc)
	}
	s.tailcat = tc

	if err := tc.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("start Tailcat SSH server: %w", err)
	}
	return s, nil
}

func (s *Server) proxy(ctx context.Context, tunnel net.Conn, target string) {
	if !s.beginProxy(tunnel) {
		_ = tunnel.Close()
		return
	}
	defer s.wg.Done()
	defer s.untrack(tunnel)

	local, err := (&net.Dialer{}).DialContext(ctx, "tcp", target)
	if err != nil {
		_ = tunnel.Close()
		return
	}
	if !s.track(local) {
		_ = tunnel.Close()
		_ = local.Close()
		return
	}
	defer s.untrack(local)

	tailcat.ProxyConns(tunnel, local)
}

func (s *Server) beginProxy(tunnel net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.active[tunnel] = struct{}{}
	s.wg.Add(1)
	return true
}

func (s *Server) track(conns ...net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	for _, conn := range conns {
		s.active[conn] = struct{}{}
	}
	return true
}

func (s *Server) untrack(conns ...net.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, conn := range conns {
		delete(s.active, conn)
	}
}

// Address returns the ephemeral Tailcat connection address.
func (s *Server) Address() string {
	return string(s.tailcat.ConnBlob())
}

// Close releases the Tailcat server and all active proxy connections.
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
	conns := make([]net.Conn, 0, len(s.active))
	for conn := range s.active {
		conns = append(conns, conn)
	}
	s.mu.Unlock()

	for _, conn := range conns {
		_ = conn.Close()
	}
}

// ValidateAddress verifies that address is syntactically valid without
// connecting or disclosing its contents.
func ValidateAddress(address string) error {
	if address == "" {
		return errors.New("Tailcat address is empty")
	}
	if _, err := tailcat.ParseConnBlob(tailcat.ConnBlob(address)); err != nil {
		return fmt.Errorf("invalid Tailcat address: %w", err)
	}
	return nil
}
