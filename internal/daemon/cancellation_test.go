package daemon

import (
	"context"
	"testing"
	"time"
)

type blockedReporter struct{ entered chan struct{} }

func (r *blockedReporter) Register(ctx context.Context, _ string) error {
	close(r.entered)
	<-ctx.Done()
	return ctx.Err()
}
func (*blockedReporter) Heartbeat(context.Context) error { return nil }
func (*blockedReporter) Offline(context.Context) error   { return nil }

func TestCancellationInterruptsRegistration(t *testing.T) {
	s, err := New(Config{StateDir: t.TempDir(), StopTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &blockedReporter{entered: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- s.maintainControlPlane(ctx, r, cancellationTransport{}) }()
	<-r.entered
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("registration ignored lifecycle cancellation")
	}
}

type cancellationTransport struct{}

func (cancellationTransport) Address() string { return "test" }
func (cancellationTransport) Close() error    { return nil }
