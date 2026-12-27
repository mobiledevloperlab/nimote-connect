package tailcattransport

import (
	"bytes"
	"io"
	"net"
	"tailscale.com/ipn/ipnstate"
	"testing"
	"time"
)

func TestProfileConnCountsCompletedBytes(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	p := &profileConn{Conn: a}
	done := make(chan error, 1)
	go func() {
		var bytes [3]byte
		if _, err := io.ReadFull(b, bytes[:]); err != nil {
			done <- err
			return
		}
		_, err := b.Write(bytes[:])
		done <- err
	}()
	if _, err := p.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 3)
	if _, err := io.ReadFull(p, buf); err != nil || string(buf) != "abc" {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if p.read.Load() != 3 || p.written.Load() != 3 {
		t.Fatal("wrong completed byte counts")
	}
	if err := p.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Read(buf); err != io.EOF {
		t.Fatalf("pipe close: %v", err)
	}
}

func TestPeerProfileDoesNotExposeEndpoints(t *testing.T) {
	now := time.Unix(25, 0)
	var b bytes.Buffer
	writePeerProfile(&b, 3, now, nil)
	p := &ipnstate.PeerStatus{RxBytes: 120, TxBytes: 42, CurAddr: "fixture-private-endpoint", LastHandshake: time.Unix(21, 0)}
	writePeerProfile(&b, 3, now, p)
	if got := b.String(); got != "CONNECT_WG ms=25000 id=3 rx=120 tx=42 handshake_age_ms=4000 direct_endpoint=true\n" {
		t.Fatalf("unexpected profile %q", got)
	}
	b.Reset()
	p.PeerRelay = "fixture-peer-relay"
	p.LastHandshake = time.Time{}
	writePeerProfile(&b, 3, now, p)
	if got := b.String(); got != "CONNECT_WG ms=25000 id=3 rx=120 tx=42 handshake_age_ms=-1 direct_endpoint=false\n" {
		t.Fatalf("unexpected profile %q", got)
	}
}
