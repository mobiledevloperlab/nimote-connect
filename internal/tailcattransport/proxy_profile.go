package tailcattransport

import (
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"sync/atomic"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/thirdparty/tailcat"
	"tailscale.com/ipn/ipnstate"
)

var profileSequence atomic.Uint64

// Count completed reads and writes independently. Their difference includes the
// current copy operation; it is not a socket queue size.
type profileConn struct {
	net.Conn
	read, written atomic.Uint64

	// Each copy direction has one reader and one writer on the same goroutine.
	sampleSmall bool
	readAt      time.Time
	source      *profileConn
	flow        uint64
	direction   string
}

func (c *profileConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if c.sampleSmall && n > 0 && n <= 2048 {
		c.readAt = time.Now()
	}
	c.read.Add(uint64(n))
	return n, err
}
func (c *profileConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if c.sampleSmall && n == len(p) && n > 0 && n <= 2048 && err == nil {
		end := time.Now()
		fmt.Fprintf(os.Stderr, "CONNECT_COPY flow=%d dir=%s bytes=%d read_us=%d write_us=%d duration_us=%d\n",
			c.flow, c.direction, n, c.source.readAt.UnixMicro(), end.UnixMicro(), end.Sub(c.source.readAt).Microseconds())
	}
	c.written.Add(uint64(n))
	return n, err
}
func (c *profileConn) CloseWrite() error {
	if half, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return c.Conn.Close()
}

// Report WireGuard's peer counters without logging its keys or endpoints.
func writePeerProfile(out io.Writer, id uint64, now time.Time, p *ipnstate.PeerStatus) {
	if p == nil {
		return
	}
	age := int64(-1)
	if !p.LastHandshake.IsZero() {
		age = now.Sub(p.LastHandshake).Milliseconds()
	}
	fmt.Fprintf(out, "CONNECT_WG ms=%d id=%d rx=%d tx=%d handshake_age_ms=%d direct_endpoint=%t\n", now.UnixMilli(), id, p.RxBytes, p.TxBytes, age, p.CurAddr != "" && p.PeerRelay == "")
}

func (s *Server) profileProxy(tunnel, local net.Conn) {
	id := profileSequence.Add(1)
	var peer netip.AddrPort
	if addr := tunnel.RemoteAddr(); addr != nil {
		peer, _ = netip.ParseAddrPort(addr.String())
	}
	s.mu.Lock()
	node, authorized := s.peers[peer.Addr()]
	s.mu.Unlock()
	t, l := &profileConn{Conn: tunnel}, &profileConn{Conn: local}
	if os.Getenv("NIMOTE_CONNECT_PROFILE_SMALL_WRITES") == "1" {
		t.sampleSmall, l.sampleSmall = true, true
		t.source, l.source = l, t
		t.flow, l.flow = id, id
		t.direction, l.direction = "to_tunnel", "to_ssh"
	}
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		var lastPeerSample time.Time
		for {
			select {
			case <-done:
				return
			case now := <-tick.C:
				if authorized && now.Sub(lastPeerSample) >= 5*time.Second {
					lastPeerSample = now
					writePeerProfile(os.Stderr, id, now, s.tailcat.Status().Peer[node])
				}
				sent, retried, dropped, rtt := s.tailcat.TransportCounters(peer)
				fmt.Fprintf(os.Stderr, "CONNECT_FLOW ms=%d id=%d ssh_read=%d tunnel_written=%d tunnel_read=%d ssh_written=%d stack_sent=%d stack_retrans=%d stack_dropped=%d inner_rtt_us=%d\n",
					now.UnixMilli(), id, l.read.Load(), t.written.Load(), t.read.Load(), l.written.Load(), sent, retried, dropped, rtt.Microseconds())
			}
		}
	}()
	tailcat.ProxyConns(t, l)
	close(done)
	<-finished
}
