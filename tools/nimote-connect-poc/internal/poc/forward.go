package poc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/tailscale/tailcat"
)

const startupTimeout = 15 * time.Second

type portDialer interface {
	DialTCPPort(context.Context, uint16) (net.Conn, error)
	Close() error
}

// Forwarder exposes a loopback-only ephemeral TCP port and forwards accepted
// connections through Tailcat to the remote system OpenSSH port.
type Forwarder struct {
	listener net.Listener
	client   portDialer
	port     uint16
	cancel   context.CancelFunc
	path     func(context.Context) (string, error)

	closeOnce sync.Once
	closeErr  error
	done      chan struct{}
	wg        sync.WaitGroup

	mu     sync.Mutex
	closed bool
	active map[net.Conn]struct{}
}

// StartSSHForward validates address, establishes Tailcat connectivity, then
// binds an OS-assigned port on 127.0.0.1. The supplied context owns the whole
// forwarder's lifetime.
func StartSSHForward(ctx context.Context, address string) (*Forwarder, error) {
	if err := ValidateAddress(address); err != nil {
		return nil, err
	}

	client := tailcat.NewClient(tailcat.ConnBlob(address))
	client.Logf = discardLogf
	startupCtx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	if err := pingUntilReady(startupCtx, client); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("connect to Tailcat server: %w", err)
	}

	f, err := startForwarder(ctx, client, sshPort)
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	f.path = func(pathCtx context.Context) (string, error) {
		result, err := client.DiscoPing(pathCtx)
		if err != nil {
			return "", err
		}
		if result.Endpoint != "" {
			return "Direct/P2P", nil
		}
		region := result.DERPRegionCode
		if region == "" {
			region = result.DERPRegionID.String()
		}
		return "DERP (" + region + ")", nil
	}
	return f, nil
}

func pingUntilReady(ctx context.Context, client *tailcat.Client) error {
	var lastErr error
	for ctx.Err() == nil {
		attemptCtx, cancel := context.WithTimeout(ctx, time.Second)
		_, lastErr = client.Ping(attemptCtx)
		cancel()
		if lastErr == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return lastErr
		case <-time.After(25 * time.Millisecond):
		}
	}
	if lastErr == nil {
		return ctx.Err()
	}
	return lastErr
}

func startForwarder(ctx context.Context, client portDialer, port uint16) (*Forwarder, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("bind loopback forward: %w", err)
	}
	lifecycleCtx, cancel := context.WithCancel(ctx)
	f := &Forwarder{
		listener: listener,
		client:   client,
		port:     port,
		cancel:   cancel,
		done:     make(chan struct{}),
		active:   make(map[net.Conn]struct{}),
	}
	f.wg.Add(1)
	go f.accept(lifecycleCtx)
	go func() {
		<-lifecycleCtx.Done()
		_ = f.Close()
	}()
	return f, nil
}

func (f *Forwarder) accept(ctx context.Context) {
	defer f.wg.Done()
	for {
		local, err := f.listener.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		if !f.beginForward(local) {
			_ = local.Close()
			return
		}
		go f.forward(ctx, local)
	}
}

func (f *Forwarder) beginForward(local net.Conn) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return false
	}
	f.active[local] = struct{}{}
	f.wg.Add(1)
	return true
}

func (f *Forwarder) forward(ctx context.Context, local net.Conn) {
	defer f.wg.Done()
	defer f.untrack(local)

	remote, err := f.client.DialTCPPort(ctx, f.port)
	if err != nil {
		_ = local.Close()
		return
	}
	if !f.track(remote) {
		_ = local.Close()
		_ = remote.Close()
		return
	}
	defer f.untrack(remote)

	tailcat.ProxyConns(local, remote)
}

func discardLogf(string, ...any) {}

func (f *Forwarder) track(conn net.Conn) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return false
	}
	f.active[conn] = struct{}{}
	return true
}

func (f *Forwarder) untrack(conn net.Conn) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.active, conn)
}

// Address is the loopback listener address.
func (f *Forwarder) Address() string {
	return f.listener.Addr().String()
}

// Route reports whether the last connectivity probe used P2P or DERP.
func (f *Forwarder) Route(ctx context.Context) (string, error) {
	if f.path == nil {
		return "", errors.New("route probe unavailable")
	}
	return f.path(ctx)
}

// Done is closed after all listener and connection goroutines have stopped.
func (f *Forwarder) Done() <-chan struct{} {
	return f.done
}

// Close releases the listener, active sockets, Tailcat client, and goroutines.
func (f *Forwarder) Close() error {
	f.closeOnce.Do(func() {
		f.cancel()
		_ = f.listener.Close()
		f.closeActive()
		f.closeErr = f.client.Close()
		f.wg.Wait()
		close(f.done)
	})
	return f.closeErr
}

func (f *Forwarder) closeActive() {
	f.mu.Lock()
	f.closed = true
	conns := make([]net.Conn, 0, len(f.active))
	for conn := range f.active {
		conns = append(conns, conn)
	}
	f.mu.Unlock()

	for _, conn := range conns {
		_ = conn.Close()
	}
}
