package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/auth"
	"github.com/mobiledevloperlab/nimote-connect/internal/buildinfo"
	"github.com/mobiledevloperlab/nimote-connect/internal/daemon"
)

func TestDoctorReportsLocalChecksWithoutBindingSecrets(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	dir := t.TempDir()
	runtime, err := daemon.New(daemon.Config{StateDir: dir, SSHAddress: listener.Addr().String()})
	if err != nil {
		t.Fatal(err)
	}
	check := func(wantBinding string, bound bool) {
		t.Helper()
		var output bytes.Buffer
		if err := writeLocalStatus(context.Background(), &output, dir, runtime, true); err != nil {
			t.Fatal(err)
		}
		raw := output.String()
		var report localStatus
		if err := json.Unmarshal(output.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
		if report.Version != buildinfo.Version || report.Binding != wantBinding ||
			report.Bound != bound || report.Daemon != "stopped" || report.SSHTCP != "reachable" {
			t.Fatalf("unexpected doctor report: %+v", report)
		}
		for _, value := range []string{"secret-device-id", "secret-credential", "private-control-plane", listener.Addr().String()} {
			if bytes.Contains([]byte(raw), []byte(value)) {
				t.Fatal("doctor included a private value")
			}
		}
	}
	check("missing", false)
	if err := auth.NewStore(dir).Save(auth.Binding{
		DeviceID: "secret-device-id", DeviceCredential: "secret-credential",
		ControlPlaneURL: "https://private-control-plane.example",
	}); err != nil {
		t.Fatal(err)
	}
	check("bound", true)
	if err := os.WriteFile(filepath.Join(dir, "device-binding.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	check("unreadable", false)
}

func TestWaitReadyResetsWhenDaemonRestarts(t *testing.T) {
	states := []daemon.State{
		{Running: true, PID: 42}, {Running: true, PID: 42},
		{Running: true, PID: 43}, {Running: true, PID: 43},
		{Running: true}, {},
		{Running: true, PID: 44}, {Running: true, PID: 44}, {Running: true, PID: 44},
	}
	checks := 0
	var output bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := waitForReady(ctx, &output, func() (daemon.State, error) {
		state := states[checks]
		checks++
		return state, nil
	}, time.Millisecond)
	if err != nil || checks != len(states) || output.Len() == 0 {
		t.Fatalf("wait-ready after %d checks: output=%q error=%v", checks, output.String(), err)
	}
}
