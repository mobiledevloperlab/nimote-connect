//go:build darwin || linux

package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/auth"
	"github.com/mobiledevloperlab/nimote-connect/internal/buildinfo"
	"github.com/mobiledevloperlab/nimote-connect/internal/diagnostic"
)

const helperEnvironment = "NIMOTE_CONNECT_DAEMON_TEST_HELPER"

func TestRegistrationUsesTheBuiltClientVersion(t *testing.T) {
	original := buildinfo.Version
	buildinfo.Version = "0.2.0-version-test"
	t.Cleanup(func() { buildinfo.Version = original })

	dir := t.TempDir()
	if err := auth.NewStore(dir).Save(auth.Binding{
		DeviceID: "fixture", DeviceCredential: "fixture",
		ControlPlaneURL: "https://connect.example.com",
	}); err != nil {
		t.Fatal(err)
	}
	reporter, err := defaultReporter(dir)()
	if err != nil {
		t.Fatal(err)
	}
	if got := reporter.(*controlPlaneReporter).descriptor.ClientVersion; got != buildinfo.Version {
		t.Fatalf("registration version = %q, want %q", got, buildinfo.Version)
	}
}

type fakeTransport struct {
	address string
	closed  atomic.Bool
	marker  string
}

type retryReporter struct {
	mu            sync.Mutex
	failRegisters int
	registers     int
	heartbeats    int
	recovered     chan struct{}
	once          sync.Once
}

func (r *retryReporter) Register(context.Context, string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.registers++
	if r.registers <= r.failRegisters {
		return errors.New("temporary control-plane failure")
	}
	r.once.Do(func() { close(r.recovered) })
	return nil
}

func (r *retryReporter) Heartbeat(context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.heartbeats++
	if r.heartbeats == 1 {
		return errors.New("temporary network failure")
	}
	return nil
}

func (r *retryReporter) Offline(context.Context) error { return nil }

func (f *fakeTransport) Address() string { return f.address }

func (f *fakeTransport) Close() error {
	f.closed.Store(true)
	if f.marker != "" {
		return os.WriteFile(f.marker, []byte("closed\n"), 0o600)
	}
	return nil
}

func TestStartStatusDuplicateAndCancellation(t *testing.T) {
	listener := listenForSSH(t)
	defer listener.Close()
	transport := &fakeTransport{address: "phase-two-secret"}
	service := newTestService(t, t.TempDir(), listener.Addr().String(), func() (Transport, error) {
		return transport, nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	var stdout bytes.Buffer
	result := make(chan error, 1)
	go func() { result <- service.Start(ctx, &stdout) }()
	waitForRunning(t, service)

	state, err := service.Status()
	if err != nil {
		t.Fatal(err)
	}
	if !state.Running || state.PID != os.Getpid() {
		t.Fatalf("state = %+v; want running PID %d", state, os.Getpid())
	}
	if got, err := service.DebugAddress(); err != nil || got != transport.address {
		t.Fatalf("DebugAddress = %q, %v", got, err)
	}

	duplicate := newTestService(t, service.config.StateDir, listener.Addr().String(), func() (Transport, error) {
		return &fakeTransport{address: "unused"}, nil
	})
	if err := duplicate.Start(context.Background(), &bytes.Buffer{}); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("duplicate Start error = %v; want ErrAlreadyRunning", err)
	}

	assertPrivateMode(t, service.config.StateDir, 0o700)
	assertPrivateMode(t, service.lockPath(), 0o600)
	assertPrivateMode(t, service.metadataPath(), 0o600)

	cancel()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("daemon did not stop after context cancellation")
	}
	if !transport.closed.Load() {
		t.Fatal("Tailcat transport was not closed")
	}
	if strings.Contains(stdout.String(), transport.address) {
		t.Fatal("start output disclosed Tailcat metadata")
	}
	if _, err := os.Stat(service.metadataPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("metadata remains after graceful stop: %v", err)
	}
	state, err = service.Status()
	if err != nil || state.Running {
		t.Fatalf("state after stop = %+v, %v", state, err)
	}
}

func TestStartFailsClearlyWhenSSHIsUnavailable(t *testing.T) {
	// A released ephemeral port can be reused by concurrent tests. Port zero
	// cannot be a listening service and keeps this negative test deterministic.
	address := "127.0.0.1:0"
	transportStarted := false
	service := newTestService(t, t.TempDir(), address, func() (Transport, error) {
		transportStarted = true
		return &fakeTransport{address: "unused"}, nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := service.Start(ctx, &bytes.Buffer{})
	if !errors.Is(err, ErrSSHUnavailable) {
		t.Fatalf("Start error = %v; want %v", err, ErrSSHUnavailable)
	}
	if got := diagnostic.String(err); !strings.Contains(got, "SSH service is not reachable on localhost:22") || !strings.Contains(got, "non-default port such as 2222") {
		t.Fatalf("diagnostic = %q; want port-specific remediation", got)
	}
	if transportStarted {
		t.Fatal("Tailcat started before the SSH preflight passed")
	}
}

func TestControlPlaneTemporaryFailuresRetryWithoutStoppingTransport(t *testing.T) {
	listener := listenForSSH(t)
	defer listener.Close()
	transport := &fakeTransport{address: "phase-six-test-transport"}
	reporter := &retryReporter{failRegisters: 1, recovered: make(chan struct{})}
	service, err := New(Config{
		StateDir: t.TempDir(), SSHAddress: listener.Addr().String(), DialTimeout: time.Second, StopTimeout: time.Second,
		HeartbeatInterval: 5 * time.Millisecond, RetryInitial: 5 * time.Millisecond, RetryMaximum: 20 * time.Millisecond,
		NewTransport: func() (Transport, error) { return transport, nil }, NewReporter: func() (Reporter, error) { return reporter, nil }, PID: os.Getpid(),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- service.Start(ctx, &bytes.Buffer{}) }()

	select {
	case <-reporter.recovered:
	case <-time.After(time.Second):
		t.Fatal("temporary registration failure was not retried")
	}
	if transport.closed.Load() {
		t.Fatal("transport closed during recoverable control-plane failure")
	}
	cancel()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestRetryDelayIsBounded(t *testing.T) {
	if got := nextRetryDelay(time.Second, 5*time.Second); got != 2*time.Second {
		t.Fatalf("first retry delay = %s", got)
	}
	if got := nextRetryDelay(4*time.Second, 5*time.Second); got != 5*time.Second {
		t.Fatalf("bounded retry delay = %s", got)
	}
}

func TestTailcatStartupErrorsRemainActionable(t *testing.T) {
	listener := listenForSSH(t)
	defer listener.Close()
	tests := []string{
		"listen udp: address already in use",
		"network is unreachable",
		"bootstrap service unavailable",
	}
	for _, message := range tests {
		t.Run(message, func(t *testing.T) {
			service := newTestService(t, t.TempDir(), listener.Addr().String(), func() (Transport, error) {
				return nil, errors.New(message)
			})
			err := service.Start(context.Background(), &bytes.Buffer{})
			if err == nil || !strings.Contains(diagnostic.String(err), "could not start the secure Nimote tunnel") {
				t.Fatalf("Start diagnostic = %v; want actionable tunnel startup error", err)
			}
		})
	}
}

func TestDebugAddressRejectsInsecureMetadataFile(t *testing.T) {
	listener := listenForSSH(t)
	defer listener.Close()
	service := newTestService(t, t.TempDir(), listener.Addr().String(), func() (Transport, error) {
		return &fakeTransport{address: "phase-two-secret"}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- service.Start(ctx, &bytes.Buffer{}) }()
	waitForRunning(t, service)
	if err := os.Chmod(service.metadataPath(), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := service.DebugAddress(); err == nil || !strings.Contains(err.Error(), "not private") {
		t.Fatalf("DebugAddress error = %v; want private-permission rejection", err)
	}
	cancel()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestStopSendsSIGTERMAndCleansResources(t *testing.T) {
	listener := listenForSSH(t)
	defer listener.Close()
	stateDir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "closed")
	command := startHelper(t, stateDir, listener.Addr().String(), marker)
	service := newTestService(t, stateDir, listener.Addr().String(), nil)
	waitForRunning(t, service)

	stopped, err := service.Stop(context.Background())
	if err != nil || !stopped {
		t.Fatalf("Stop = %v, %v; want true, nil", stopped, err)
	}
	if err := command.Wait(); err != nil {
		t.Fatalf("helper after SIGTERM: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("transport close marker missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, metadataFilename)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("metadata remains after SIGTERM: %v", err)
	}
}

func TestSIGINTStopsGracefully(t *testing.T) {
	listener := listenForSSH(t)
	defer listener.Close()
	stateDir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "closed")
	command := startHelper(t, stateDir, listener.Addr().String(), marker)
	service := newTestService(t, stateDir, listener.Addr().String(), nil)
	waitForRunning(t, service)

	if err := command.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	if err := command.Wait(); err != nil {
		t.Fatalf("helper after SIGINT: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("transport close marker missing: %v", err)
	}
}

func TestCrashAllowsCleanRestart(t *testing.T) {
	listener := listenForSSH(t)
	defer listener.Close()
	stateDir := t.TempDir()
	first := startHelper(t, stateDir, listener.Addr().String(), "")
	service := newTestService(t, stateDir, listener.Addr().String(), nil)
	waitForRunning(t, service)
	if err := first.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = first.Wait()
	waitForStopped(t, service)

	second := startHelper(t, stateDir, listener.Addr().String(), "")
	waitForRunning(t, service)
	if stopped, err := service.Stop(context.Background()); err != nil || !stopped {
		t.Fatalf("stop restarted helper = %v, %v", stopped, err)
	}
	if err := second.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestMain(m *testing.M) {
	if os.Getenv(helperEnvironment) != "1" {
		os.Exit(m.Run())
	}
	// Bypass the test runner so the child behaves like the production main
	// process when lifecycle tests send Ctrl+C or SIGTERM.
	signal.Reset(os.Interrupt, syscall.SIGTERM)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server := &fakeTransport{address: "phase-two-helper-secret", marker: os.Getenv("NIMOTE_CONNECT_CLOSE_MARKER")}
	service, err := New(Config{
		StateDir:     os.Getenv("NIMOTE_CONNECT_STATE_DIR"),
		SSHAddress:   os.Getenv("NIMOTE_CONNECT_SSH_ADDRESS"),
		DialTimeout:  time.Second,
		StopTimeout:  5 * time.Second,
		NewTransport: func() (Transport, error) { return server, nil },
		PID:          os.Getpid(),
	})
	if err == nil {
		err = service.Start(ctx, os.Stdout)
	}
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func newTestService(t *testing.T, stateDir, sshAddress string, start func() (Transport, error)) *Service {
	t.Helper()
	if start == nil {
		start = func() (Transport, error) { return &fakeTransport{address: "unused"}, nil }
	}
	service, err := New(Config{
		StateDir:     stateDir,
		SSHAddress:   sshAddress,
		DialTimeout:  time.Second,
		StopTimeout:  5 * time.Second,
		NewTransport: start,
		PID:          os.Getpid(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func listenForSSH(t *testing.T) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	return listener
}

func waitForRunning(t *testing.T, service *Service) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := service.DebugAddress(); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	state, err := service.Status()
	_, addressErr := service.DebugAddress()
	t.Fatalf("daemon did not become ready: state=%+v status_error=%v metadata_error=%v", state, err, addressErr)
}

func waitForStopped(t *testing.T, service *Service) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state, err := service.Status()
		if err == nil && !state.Running {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	state, err := service.Status()
	t.Fatalf("daemon did not stop: state=%+v error=%v", state, err)
}

func startHelper(t *testing.T, stateDir, sshAddress, marker string) *exec.Cmd {
	t.Helper()
	command := exec.Command(os.Args[0])
	command.Env = append(os.Environ(),
		helperEnvironment+"=1",
		"NIMOTE_CONNECT_STATE_DIR="+stateDir,
		"NIMOTE_CONNECT_SSH_ADDRESS="+sshAddress,
		"NIMOTE_CONNECT_CLOSE_MARKER="+marker,
	)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if command.ProcessState == nil {
			_ = command.Process.Kill()
			_, _ = command.Process.Wait()
		}
		if stderr.Len() > 0 && !strings.Contains(stderr.String(), "signal: killed") {
			t.Logf("helper stderr: %s", stderr.String())
		}
	})
	return command
}

func assertPrivateMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("%s mode = %#o; want %#o", filepath.Base(path), got, want)
	}
}

func TestStateDirectoryRejectsSymlink(t *testing.T) {
	target := t.TempDir()
	link := filepath.Join(t.TempDir(), "state")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	service := newTestService(t, link, "127.0.0.1:1", nil)
	err := service.Start(context.Background(), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "not a symlink") {
		t.Fatalf("Start error = %v; want symlink rejection", err)
	}
}

func ExampleErrSSHUnavailable() {
	fmt.Println(ErrSSHUnavailable)
	// Output:
	// SSH service is not reachable on localhost:22
}
