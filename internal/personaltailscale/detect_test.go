package personaltailscale

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"testing"
)

func TestTailscaleStatus(t *testing.T) {
	if got := detect(context.Background(), "", 0, ""); got.State != "missing" {
		t.Fatalf("missing CLI: %+v", got)
	}
	const running = `"BackendState":"Running","TailscaleIPs":["100.65.1.2"],"Self":{"DNSName":"Host.Tail.ts.net."}`
	for _, test := range []struct{ input, state, dns string }{
		{"", "unavailable", ""},
		{`{"BackendState":"NeedsLogin","AuthURL":"https://example.invalid/private"}`, "login", ""},
		{`{"BackendState":"NeedsMachineAuth"}`, "login", ""},
		{`{"BackendState":"Stopped"}`, "stopped", ""},
		{`{"BackendState":"Running"}`, "unavailable", ""},
		{"{" + running + "}", "ready", ""},
		{"{" + running + `,"CurrentTailnet":{"MagicDNSEnabled":true}}`, "ready", "host.tail.ts.net"},
	} {
		got := parseStatus([]byte(test.input))
		if got.State != test.state || got.MagicDNS != test.dns {
			t.Errorf("got %+v for state %q and DNS %q", got, test.state, test.dns)
		}
	}
}

func TestListenerTables(t *testing.T) {
	for _, test := range []struct{ platform, table, processes string }{
		{"darwin", "tcp4 0 0 127.0.0.1.2222 *.* LISTEN", "p41\nn127.0.0.1:2222"},
		{"linux", `LISTEN 0 128 127.0.0.1:2222 0.0.0.0:* users:(("sshd",pid=41,fd=3))`, ""},
		{"linux", "tcp 0 0 127.0.0.1:2222 0.0.0.0:* LISTEN 41/sshd", ""},
		{"windows", "127.0.0.1 2222 True", ""},
	} {
		got := parseSockets(test.platform, test.table, test.processes)
		if len(got) != 1 || got[0].addr.String() != "127.0.0.1:2222" || !got[0].ssh {
			t.Errorf("unexpected %s listeners: %+v", test.platform, got)
		}
	}
}

func TestLoopbackOnly(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			fmt.Fprint(conn, "SSH-2.0-test\r\n")
			conn.Close()
		}
	}()
	port := listener.Addr().(*net.TCPAddr).Port
	sockets := []socket{{netip.MustParseAddrPort(listener.Addr().String()), true}}
	if got := inspectPort(context.Background(), []string{"127.0.0.2"}, sockets, port); got != "loopback" {
		t.Fatalf("listener = %q", got)
	}
}
