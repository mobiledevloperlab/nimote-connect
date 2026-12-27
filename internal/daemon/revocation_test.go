//go:build darwin || linux

package daemon

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/controlplane"
)

type revokedReporter struct {
	onHeartbeat               bool
	registrations, heartbeats int
}

func (r *revokedReporter) Register(context.Context, string) error {
	r.registrations++
	if !r.onHeartbeat {
		return controlplane.ErrAuthenticationRequired
	}
	return nil
}
func (r *revokedReporter) Heartbeat(context.Context) error {
	r.heartbeats++
	return controlplane.ErrAuthenticationRequired
}
func (r *revokedReporter) Offline(context.Context) error { return nil }

func TestRevocationStopsTransportWithoutSupervisorRestart(t *testing.T) {
	for _, onHeartbeat := range []bool{false, true} {
		listener := listenForSSH(t)
		transport := &fakeTransport{address: "private-test-metadata"}
		reporter := &revokedReporter{onHeartbeat: onHeartbeat}
		service, err := New(Config{
			StateDir: t.TempDir(), SSHAddress: listener.Addr().String(), DialTimeout: time.Second, StopTimeout: time.Second,
			HeartbeatInterval: time.Millisecond, RetryInitial: time.Millisecond, RetryMaximum: time.Millisecond,
			NewTransport: func() (Transport, error) { return transport, nil }, NewReporter: func() (Reporter, error) { return reporter, nil }, PID: os.Getpid(),
		})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		var output bytes.Buffer
		err = service.Start(ctx, &output)
		cancel()
		listener.Close()
		if err != nil {
			t.Fatalf("revocation must exit successfully: %v", err)
		}
		if !transport.closed.Load() || reporter.registrations != 1 {
			t.Fatal("revoked transport was not stopped without retries")
		}
		if !strings.Contains(output.String(), "nimoteconn login") || strings.Contains(output.String(), transport.address) {
			t.Fatal("unsafe or missing recovery guidance")
		}
	}
}

type endedPolicyTransport struct {
	*fakeTransport
	ended  chan struct{}
	denied bool
}

func (t *endedPolicyTransport) Done() <-chan struct{}     { return t.ended }
func (t *endedPolicyTransport) AuthorizationDenied() bool { return t.denied }

func TestPolicyExitDistinguishesDenialFromLostLease(t *testing.T) {
	for _, denied := range []bool{false, true} {
		listener := listenForSSH(t)
		tr := &endedPolicyTransport{&fakeTransport{address: "test-only"}, make(chan struct{}), denied}
		reporter := &retryReporter{recovered: make(chan struct{})}
		service, err := New(Config{
			StateDir: t.TempDir(), SSHAddress: listener.Addr().String(), PID: os.Getpid(),
			NewTransport: func() (Transport, error) { return tr, nil },
			NewReporter:  func() (Reporter, error) { return reporter, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		go func() {
			select {
			case <-reporter.recovered:
				close(tr.ended)
			case <-ctx.Done():
			}
		}()
		var out bytes.Buffer
		err = service.Start(ctx, &out)
		cancel()
		listener.Close()
		if !tr.closed.Load() {
			t.Fatal("transport still open")
		}
		if denied {
			if err != nil || !strings.Contains(out.String(), "nimoteconn login") {
				t.Fatalf("explicit denial must stop the managed service: %v", err)
			}
		} else if err != errPolicyChanged {
			t.Fatalf("expired lease should permit a fresh supervised admission: %v", err)
		}
	}
}
