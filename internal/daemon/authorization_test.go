package daemon

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/controlplane"
	"tailscale.com/types/key"
)

type policyFake struct {
	mu      sync.Mutex
	keys    []key.NodePublic
	closed  chan struct{}
	removed chan key.NodePublic
	once    sync.Once
}

func (f *policyFake) AllowClient(k key.NodePublic) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, k)
}
func (f *policyFake) RemoveClient(k key.NodePublic) { f.removed <- k }
func (f *policyFake) Close() error                  { f.once.Do(func() { close(f.closed) }); return nil }
func TestAuthorizationRemovalKeepsHostTransportOnline(t *testing.T) {
	f := &policyFake{closed: make(chan struct{}), removed: make(chan key.NodePublic, 1)}
	client := key.NewNode().Public()
	calls := 0
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go maintainAuthorization(ctx, f, func(context.Context, []string) (controlplane.TransportPolicy, error) {
		calls++
		keys := []string{client.String()}
		if calls > 1 {
			keys = []string{}
		}
		return controlplane.TransportPolicy{AllowedClientKeys: keys, LeaseSeconds: 90}, nil
	}, time.Second, time.Millisecond)
	select {
	case got := <-f.removed:
		if got != client {
			t.Fatal("removed the wrong peer")
		}
	case <-f.closed:
		t.Fatal("revoking one peer closed the Host transport")
	case <-time.After(time.Second):
		t.Fatal("removed peer remained active")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.keys) != 1 || f.keys[0] != client {
		t.Fatal("incorrect peer policy")
	}
}
func TestAuthorizationWatchdogClosesDuringBlockedRequest(t *testing.T) {
	f := &policyFake{closed: make(chan struct{})}
	entered := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go maintainAuthorization(ctx, f, func(ctx context.Context, _ []string) (controlplane.TransportPolicy, error) {
		close(entered)
		<-ctx.Done()
		return controlplane.TransportPolicy{}, ctx.Err()
	}, 50*time.Millisecond, time.Millisecond)
	<-entered
	select {
	case <-f.closed:
	case <-time.After(time.Second):
		t.Fatal("blocked request bypassed authorization expiry")
	}
}
func TestAuthorizationRejectionClosesImmediately(t *testing.T) {
	for _, err := range []error{controlplane.ErrAuthenticationRequired, errors.New("network down")} {
		f := &policyFake{closed: make(chan struct{})}
		ctx, cancel := context.WithCancel(context.Background())
		go maintainAuthorization(ctx, f, func(context.Context, []string) (controlplane.TransportPolicy, error) {
			return controlplane.TransportPolicy{}, err
		}, 30*time.Millisecond, time.Millisecond)
		select {
		case <-f.closed:
		case <-time.After(time.Second):
			t.Fatal("authorization failure left transport running")
		}
		cancel()
	}
}

func TestHostWatchdogDoesNotOutliveClientGrant(t *testing.T) {
	f := &policyFake{closed: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	started := time.Now()
	go maintainAuthorization(ctx, f, func(ctx context.Context, _ []string) (controlplane.TransportPolicy, error) {
		calls++
		if calls == 1 {
			return controlplane.TransportPolicy{AllowedClientKeys: []string{key.NewNode().Public().String()}, LeaseSeconds: 1}, nil
		}
		<-ctx.Done()
		return controlplane.TransportPolicy{}, ctx.Err()
	}, 3*time.Second, time.Millisecond)
	select {
	case <-f.closed:
		if time.Since(started) < 800*time.Millisecond {
			t.Fatal("closed before short policy expiry")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("host extended client grant to its own lease")
	}
}

func TestAuthorizationAcknowledgesAppliedPeerWithoutAnotherPoll(t *testing.T) {
	f := &policyFake{closed: make(chan struct{})}
	client := key.NewNode().Public()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := make(chan time.Time, 1)
	ack := make(chan time.Time, 1)
	const poll = 250 * time.Millisecond
	go maintainAuthorization(ctx, f, func(ctx context.Context, applied []string) (controlplane.TransportPolicy, error) {
		if len(applied) == 0 {
			first <- time.Now()
		} else {
			f.mu.Lock()
			installed := len(f.keys) == 1 && f.keys[0] == client
			f.mu.Unlock()
			if !installed || len(applied) != 1 || applied[0] != client.String() {
				t.Error("acknowledged a peer before applying its policy")
			}
			ack <- time.Now()
		}
		return controlplane.TransportPolicy{AllowedClientKeys: []string{client.String()}, LeaseSeconds: 90}, nil
	}, time.Second, poll)
	started := <-first
	select {
	case end := <-ack:
		t.Logf("apply-to-ack %s", end.Sub(started))
		if end.Sub(started) >= poll/2 {
			t.Error("applied peer acknowledgement waited for a scheduled poll")
		}
	case <-time.After(2 * poll):
		t.Fatal("no acknowledgement")
	}
}

func TestPolicyChurnCannotChainImmediateAcknowledgements(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := &policyFake{closed: make(chan struct{}), removed: make(chan key.NodePublic, 8)}
	client := key.NewNode().Public().String()
	calls := make(chan time.Time, 4)
	const poll = 200 * time.Millisecond
	go maintainAuthorization(ctx, f, func(ctx context.Context, applied []string) (controlplane.TransportPolicy, error) {
		calls <- time.Now()
		policy := controlplane.TransportPolicy{LeaseSeconds: 90}
		if len(applied) == 0 {
			policy.AllowedClientKeys = []string{client}
		}
		return policy, nil
	}, time.Second, poll)
	first := <-calls
	<-calls
	if third := <-calls; third.Sub(first) < poll/2 {
		t.Fatal("rapidly changing policies triggered an unbounded acknowledgement loop")
	}
}

func TestIndependentPeerExpiryDuringBlockedFetch(t *testing.T) {
	f := &policyFake{closed: make(chan struct{}), removed: make(chan key.NodePublic, 2)}
	short, long := key.NewNode().Public(), key.NewNode().Public()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go maintainAuthorization(ctx, f, func(ctx context.Context, keys []string) (controlplane.TransportPolicy, error) {
		if len(keys) > 0 {
			<-ctx.Done()
			return controlplane.TransportPolicy{}, ctx.Err()
		}
		return controlplane.TransportPolicy{LeaseSeconds: 4, AllowedClientKeys: []string{short.String(), long.String()}, PeerLeaseSeconds: map[string]int{short.String(): 1, long.String(): 3}}, nil
	}, 4*time.Second, time.Millisecond)
	select {
	case k := <-f.removed:
		if k != short {
			t.Fatal("wrong peer expired")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("short lease outlived deadline")
	}
	select {
	case <-f.closed:
		t.Fatal("host stopped with short peer")
	case <-f.removed:
		t.Fatal("second peer removed early")
	case <-time.After(150 * time.Millisecond):
	}
}
