package tailcat

import (
	"net"
	"testing"
	"time"
)

func TestProxyConnsReleasesIdlePeerOnReset(t *testing.T) {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	pair := func() (*net.TCPConn, *net.TCPConn) {
		client, err := net.DialTCP("tcp4", nil, listener.Addr().(*net.TCPAddr))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { client.Close() })
		server, err := listener.AcceptTCP()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { server.Close() })
		return client, server
	}
	reset, left := pair()
	_, right := pair() // The opposite peer stays open and idle.
	done := make(chan struct{})
	go func() {
		ProxyConns(left, right)
		close(done)
	}()
	if err := reset.SetLinger(0); err != nil {
		t.Fatal(err)
	}
	reset.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("proxy still waiting for the idle peer after TCP reset")
	}
}
