package poc

import (
	"context"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/tstest/integration"
)

func TestTailcatServerAddressAndForwardChain(t *testing.T) {
	derpMap := integration.RunDERPAndSTUN(t, t.Logf, "127.0.0.1")
	region := derpMap.Regions[1]
	if region == nil {
		t.Fatal("local DERP region is missing")
	}

	backend, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	go func() {
		for {
			conn, acceptErr := backend.Accept()
			if acceptErr != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}()
		}
	}()

	_, portString, err := net.SplitHostPort(backend.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	portNumber, err := strconv.ParseUint(portString, 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(portNumber)

	server, err := startServer(backend.Addr().String(), port, func(tc *tailcat.Server) {
		tc.Region = region
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if err := ValidateAddress(server.Address()); err != nil {
		t.Fatalf("server generated invalid address: %v", err)
	}

	client := tailcat.NewClient(tailcat.ConnBlob(server.Address()))
	client.Logf = discardLogf
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := pingUntilReady(ctx, client); err != nil {
		_ = client.Close()
		t.Fatalf("Tailcat handshake: %v", err)
	}

	forwarder, err := startForwarder(ctx, client, port)
	if err != nil {
		_ = client.Close()
		t.Fatal(err)
	}
	defer forwarder.Close()

	local, err := net.DialTimeout("tcp", forwarder.Address(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	const payload = "tailcat-poc"
	if _, err := io.WriteString(local, payload); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(local, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != payload {
		t.Fatalf("round trip = %q; want %q", got, payload)
	}
}
