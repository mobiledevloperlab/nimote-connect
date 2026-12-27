package daemon

import (
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/auth"
)

func TestWindowsDaemonLockAndGracefulStop(t *testing.T) {
	dir := t.TempDir()
	store := auth.NewStore(dir)
	if err := store.Save(auth.Binding{DeviceID: "fixture", DeviceCredential: "fixture", ControlPlaneURL: "https://example.test"}); err != nil {
		t.Fatal(err)
	}
	service, err := New(Config{StateDir: dir, PrivateOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { finished <- service.Start(t.Context(), io.Discard) }()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(25 * time.Millisecond) {
		state, err := service.Status()
		if err != nil {
			t.Fatal(err)
		}
		if state.Running && state.PID == os.Getpid() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("daemon never reported its PID: %+v", state)
		}
	}
	if err := service.Start(t.Context(), io.Discard); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("concurrent start = %v", err)
	}
	if stopped, err := service.Stop(t.Context()); err != nil || !stopped {
		t.Fatalf("stop = %v, %v", stopped, err)
	}
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
}
