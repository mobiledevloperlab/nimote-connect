package poc

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type echoDialer struct {
	closed atomic.Bool
}

func (d *echoDialer) DialTCPPort(ctx context.Context, _ uint16) (net.Conn, error) {
	if d.closed.Load() {
		return nil, net.ErrClosed
	}
	client, server := net.Pipe()
	go func() {
		defer server.Close()
		_, _ = io.Copy(server, server)
	}()
	return client, nil
}

func (d *echoDialer) Close() error {
	d.closed.Store(true)
	return nil
}

func TestForwardBindsRandomLoopbackPortAndReleasesIt(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	f, err := startForwarder(ctx, &echoDialer{}, 22)
	if err != nil {
		t.Fatal(err)
	}
	address := f.Address()
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	if host != "127.0.0.1" || port == "0" {
		t.Fatalf("listener = %q; want 127.0.0.1:<ephemeral>", address)
	}

	conn, err := net.DialTimeout("tcp", address, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, "hello"); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len("hello"))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatal(err)
	}
	if got := string(buf); got != "hello" {
		t.Fatalf("echo = %q; want hello", got)
	}
	_ = conn.Close()

	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-f.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("forwarder goroutines did not stop")
	}
	replacement, err := net.Listen("tcp4", address)
	if err != nil {
		t.Fatalf("released address cannot be rebound: %v", err)
	}
	_ = replacement.Close()
}

func TestCancellationStopsForwarderWithoutResidualWork(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	dialer := &echoDialer{}
	f, err := startForwarder(ctx, dialer, 22)
	if err != nil {
		t.Fatal(err)
	}

	cancel()
	select {
	case <-f.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("forwarder remained alive after cancellation")
	}
	if !dialer.closed.Load() {
		t.Fatal("Tailcat client was not closed after cancellation")
	}
}

func TestBadAddressFailsClearlyWithoutWaiting(t *testing.T) {
	started := time.Now()
	_, err := StartSSHForward(context.Background(), "not-a-tailcat-address")
	if err == nil {
		t.Fatal("invalid address unexpectedly succeeded")
	}
	if time.Since(started) > time.Second {
		t.Fatalf("invalid address took %v to fail: %v", time.Since(started), err)
	}
	if got := err.Error(); !strings.Contains(got, "invalid Tailcat address") {
		t.Fatalf("error = %q; want clear invalid-address error", got)
	}
}

func TestAlreadyCanceledStartupFails(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := pingUntilReady(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("pingUntilReady = %v; want context canceled", err)
	}
}
