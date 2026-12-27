package daemon

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRemoteAccessStatusRequiresFreshRegistrationForCurrentDaemon(t *testing.T) {
	t.Setenv("NIMOTE_CONNECT_ENABLE_PUBLIC_TRANSPORT", "")
	service, err := New(Config{StateDir: t.TempDir(), PID: 42})
	if err != nil {
		t.Fatal(err)
	}
	running := State{Running: true, PID: 42}
	if got := service.RemoteAccess(running); got != (RemoteAccessState{}) {
		t.Fatalf("without a preference or registration = %+v", got)
	}
	service.reportRemotePresence("starting")
	if got := service.RemoteAccess(running); !got.Enabled || got.Online || got.Phase != RemoteStarting {
		t.Fatalf("starting = %+v", got)
	}
	service.reportRemotePresence("online")
	if got := service.RemoteAccess(running); !got.Enabled || !got.Online || got.LastCloudContact == nil {
		t.Fatalf("registered = %+v", got)
	}
	if got := service.RemoteAccess(State{Running: true, PID: 43}); got.Online {
		t.Fatalf("registration from previous process is online: %+v", got)
	}
	expired := time.Now().Add(-remotePresenceTTL - time.Minute)
	if err := os.Chtimes(service.remotePresencePath(), expired, expired); err != nil {
		t.Fatal(err)
	}
	if got := service.RemoteAccess(running); !got.Enabled || got.Online || got.Phase != RemoteRetrying || got.LastCloudContact == nil {
		t.Fatalf("expired registration = %+v", got)
	}
	service.writeRemotePresence(RemoteRetrying, expired)
	got := service.RemoteAccess(running)
	if got.Online || got.Phase != RemoteRetrying || got.LastCloudContact == nil || got.LastCloudContact.Unix() != expired.Unix() {
		t.Fatalf("retrying must retain the previous successful contact: %+v", got)
	}
}

func TestStoppedDaemonReportsAuthorizationFailureUntilBindingChanges(t *testing.T) {
	t.Setenv("NIMOTE_CONNECT_ENABLE_PUBLIC_TRANSPORT", "1")
	dir := t.TempDir()
	service, err := New(Config{StateDir: dir, PID: 42})
	if err != nil {
		t.Fatal(err)
	}
	binding := filepath.Join(dir, "device-binding.json")
	if err := os.WriteFile(binding, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	service.reportRemotePresence(RemoteAuthorizationRequired)
	if got := service.RemoteAccess(State{}); got.Online || got.Phase != RemoteAuthorizationRequired {
		t.Fatalf("stopped daemon lost its actionable failure: %+v", got)
	}
	newBindingTime := time.Now().Add(time.Minute)
	if err := os.Chtimes(binding, newBindingTime, newBindingTime); err != nil {
		t.Fatal(err)
	}
	if got := service.RemoteAccess(State{}); got.Phase != "" {
		t.Fatalf("a new binding inherited the previous binding's failure: %+v", got)
	}
}

func TestPrivateDaemonCanStartBeforeBindingWithoutCreatingTransport(t *testing.T) {
	service, err := New(Config{
		StateDir: t.TempDir(), PrivateOnly: true,
		NewTransport: func() (Transport, error) {
			return nil, errors.New("private startup attempted to create a transport")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- service.Start(ctx, io.Discard) }()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case err := <-done:
			t.Fatalf("private service stopped before showing ready: %v", err)
		case <-ctx.Done():
			t.Fatal("private service did not become ready")
		case <-ticker.C:
			state, err := service.Status()
			if err != nil {
				t.Fatal(err)
			}
			if state.Running && state.PID > 1 {
				cancel()
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				return
			}
		}
	}
}

func TestRemoteAccessChoiceOverridesServiceEnvironmentAndRollsBackOnRestartFailure(t *testing.T) {
	t.Setenv("NIMOTE_CONNECT_ENABLE_PUBLIC_TRANSPORT", "1")
	service, err := New(Config{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	restartErr := errors.New("test restart failure")
	path := filepath.Join(service.config.StateDir, remotePreferenceFile)
	err = service.SetRemoteAccess(t.Context(), false, func(context.Context) error {
		if enabled, explicit := remoteMode(service.config.StateDir); enabled || !explicit {
			t.Fatal("the new preference was not available before restart")
		}
		return restartErr
	})
	if !errors.Is(err, restartErr) {
		t.Fatalf("restart error = %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed to restore absence of preference: %v", err)
	}
	if got := service.RemoteAccess(State{}); !got.Enabled {
		t.Fatal("previous service setting was not restored")
	}
	if err := service.SetRemoteAccess(t.Context(), false, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	service.reportRemotePresence("online")
	if got := service.RemoteAccess(State{Running: true, PID: service.config.PID}); got != (RemoteAccessState{}) {
		t.Fatalf("saved off must override service environment and presence: %+v", got)
	}
}
