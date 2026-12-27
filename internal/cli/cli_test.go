package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/auth"
	"github.com/mobiledevloperlab/nimote-connect/internal/buildinfo"
	"github.com/mobiledevloperlab/nimote-connect/internal/daemon"
	"github.com/mobiledevloperlab/nimote-connect/internal/diagnostic"
)

func TestDesktopLoginRetriesTransientPollingFailure(t *testing.T) {
	var polls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/device-login/start":
			fmt.Fprint(w, `{"userCode":"TEST-CODE","deviceCode":"private-device-code","expiresIn":10,"pollInterval":1}`)
		case "/device-login/status":
			if polls.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			fmt.Fprint(w, `{"state":"approved","deviceId":"device","deviceCredential":"private-credential"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	t.Setenv("NIMOTE_CONNECT_CONTROL_PLANE_URL", server.URL)
	home := t.TempDir()
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "APPDATA"} {
		t.Setenv(name, home)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var output bytes.Buffer
	if err := Run(ctx, []string{"desktop-login"}, &output, io.Discard); err != nil {
		t.Fatal(err)
	}
	firstLine, _, _ := strings.Cut(output.String(), "\n")
	var approval loginApproval
	if err := json.Unmarshal([]byte(firstLine), &approval); err != nil ||
		approval.Code != "TEST-CODE" || !approval.ExpiresAt.After(time.Now()) {
		t.Fatalf("unexpected desktop approval: %+v, %v", approval, err)
	}
	if polls.Load() != 2 || strings.Contains(output.String(), "private-") {
		t.Fatalf("unexpected polling or output: polls=%d", polls.Load())
	}
	config, err := daemon.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	binding, err := auth.NewStore(config.StateDir).Load()
	if err != nil || binding.DeviceCredential != "private-credential" {
		t.Fatalf("approved binding was not saved: %v", err)
	}
}

type fakeRuntime struct {
	state   daemon.State
	address string
	started bool
	stopped bool
	err     error
}

type fakeServiceRuntime struct {
	installed   bool
	uninstalled bool
	restarted   bool
	err         error
}

func (f *fakeServiceRuntime) Install(context.Context) error   { f.installed = true; return f.err }
func (f *fakeServiceRuntime) Uninstall(context.Context) error { f.uninstalled = true; return f.err }
func (f *fakeServiceRuntime) Restart(context.Context) error   { f.restarted = true; return f.err }

func (f *fakeRuntime) Start(context.Context, io.Writer) error {
	f.started = true
	return f.err
}

func (f *fakeRuntime) Status() (daemon.State, error) { return f.state, f.err }

func (f *fakeRuntime) Stop(context.Context) (bool, error) {
	f.stopped = true
	return f.state.Running, f.err
}

func (f *fakeRuntime) DebugAddress() (string, error) { return f.address, f.err }

func TestRunVersion(t *testing.T) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer

	if err := Run(context.Background(), []string{"version"}, &stdout, &stderr); err != nil {
		t.Fatalf("Run(version) error: %v", err)
	}

	if got, want := stdout.String(), "nimoteconn "+buildinfo.Version+"\n"; got != want {
		t.Errorf("version output = %q, want %q", got, want)
	}
}

func TestRunRejectsUnsupportedCommand(t *testing.T) {
	if err := Run(context.Background(), []string{"connect"}, &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
		t.Fatal("Run(connect) error = nil, want usage error")
	}
}

func TestRemoteAccessStatusAndDesktopInfoReadTheSamePreference(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("APPDATA", home)
	t.Setenv("NIMOTE_CONNECT_ENABLE_PUBLIC_TRANSPORT", "")
	ctx := context.Background()
	var stdout bytes.Buffer
	if err := Run(ctx, []string{"remote-access", "status"}, &stdout, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := stdout.String(); got != "Remote access is off.\n" {
		t.Fatalf("default status = %q", got)
	}
	config, err := daemon.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(config.StateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config.StateDir, "remote-access"), []byte("enabled\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	if err := Run(ctx, []string{"desktop-info"}, &stdout, io.Discard); err != nil {
		t.Fatal(err)
	}
	var desktop struct {
		Running      bool
		RemoteAccess daemon.RemoteAccessState
	}
	if err := json.Unmarshal(stdout.Bytes(), &desktop); err != nil {
		t.Fatal(err)
	}
	if desktop.Running || !desktop.RemoteAccess.Enabled || desktop.RemoteAccess.Online {
		t.Fatalf("desktop status = %+v", desktop)
	}
	stdout.Reset()
	if err := Run(ctx, []string{"remote-access", "status"}, &stdout, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := stdout.String(); got != "Remote access is enabled. The background service is stopped.\n" {
		t.Fatalf("enabled status without a daemon = %q", got)
	}
}

func TestRunHelpUsesSafeMultilineCommandList(t *testing.T) {
	var stdout bytes.Buffer
	if err := Run(context.Background(), []string{"help"}, &stdout, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"gui", "install", "uninstall", "restart", "logout"} {
		if !bytes.Contains(stdout.Bytes(), []byte(command)) {
			t.Fatalf("help output does not include %q: %q", command, stdout.String())
		}
	}
}

func TestRunUsesInvokedCommandInHelpAndErrors(t *testing.T) {
	const command = "nimoteconn"
	var stdout bytes.Buffer
	if err := RunAs(context.Background(), command, nil, &stdout, io.Discard); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stdout.String(), "Usage: "+command+" <command>\n") {
		t.Fatal(stdout.String())
	}
	err := RunAs(context.Background(), command, []string{"mistyped"}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(diagnostic.String(err), "Run `"+command+" help`") {
		t.Fatalf("missing help for unknown command: %v", err)
	}
}

func TestHostReportsMissingCompanion(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("LOCALAPPDATA", home)
	err := Run(context.Background(), []string{"host", "status"}, io.Discard, io.Discard)
	installer := "Run `./install.sh`"
	if runtime.GOOS == "windows" {
		installer = "Run `.\\install.ps1`"
	}
	if !errors.Is(err, os.ErrNotExist) || !strings.Contains(diagnostic.String(err), installer) {
		t.Fatalf("missing installer guidance for unavailable Host: %v", err)
	}
}

func TestPersonalTailscaleUsageAndPortDiagnostics(t *testing.T) {
	var stdout bytes.Buffer
	if err := RunAs(context.Background(), "nimoteconn", []string{"personal-tailscale", "help"}, &stdout, io.Discard); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "Usage: nimoteconn personal-tailscale <command>") {
		t.Fatal(stdout.String())
	}
	err := Run(context.Background(), []string{"personal-tailscale", "detect", "70000"}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(diagnostic.String(err), "Enter a port number from 1 to 65535.") {
		t.Fatalf("invalid port needs actionable guidance: %v", err)
	}
}

func TestConfiguredControlPlaneURLPrefersEnvironmentOverride(t *testing.T) {
	original := controlPlaneURL
	controlPlaneURL = "https://compiled.invalid"
	t.Cleanup(func() { controlPlaneURL = original })
	t.Setenv("NIMOTE_CONNECT_CONTROL_PLANE_URL", " https://override.invalid ")

	if got, want := configuredControlPlaneURL(), "https://override.invalid"; got != want {
		t.Errorf("configuredControlPlaneURL() = %q, want %q", got, want)
	}
}

func TestConfiguredControlPlaneURLUsesCompiledReleaseValue(t *testing.T) {
	original := controlPlaneURL
	controlPlaneURL = " https://compiled.invalid "
	t.Cleanup(func() { controlPlaneURL = original })
	t.Setenv("NIMOTE_CONNECT_CONTROL_PLANE_URL", "")

	if got, want := configuredControlPlaneURL(), "https://compiled.invalid"; got != want {
		t.Errorf("configuredControlPlaneURL() = %q, want %q", got, want)
	}
}

func TestRunWithRuntimeCommands(t *testing.T) {
	tests := []struct {
		name       string
		command    string
		runtime    *fakeRuntime
		wantOut    string
		wantErrOut string
	}{
		{name: "start", command: "start", runtime: &fakeRuntime{}},
		{name: "status running", command: "status", runtime: &fakeRuntime{state: daemon.State{Running: true, PID: 42}}, wantOut: "Status: Running\nPID: 42\n"},
		{name: "status starting", command: "status", runtime: &fakeRuntime{state: daemon.State{Running: true}}, wantOut: "Status: Starting\n"},
		{name: "status stopped", command: "status", runtime: &fakeRuntime{}, wantOut: "Status: Stopped\n"},
		{name: "stop running", command: "stop", runtime: &fakeRuntime{state: daemon.State{Running: true}}, wantOut: "Nimote Connect stopped.\n"},
		{name: "stop stopped", command: "stop", runtime: &fakeRuntime{}, wantOut: "Nimote Connect is not running.\n"},
		{
			name:       "debug address",
			command:    "debug-address",
			runtime:    &fakeRuntime{address: "secret-address"},
			wantOut:    "TAILCAT_ADDR=secret-address\n",
			wantErrOut: "WARNING: TAILCAT_ADDR is an ephemeral connection secret; share it only with the test client.\n",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stdout bytes.Buffer
			var stderr bytes.Buffer
			if err := runWithRuntime(context.Background(), test.command, &stdout, &stderr, test.runtime); err != nil {
				t.Fatal(err)
			}
			if got := stdout.String(); got != test.wantOut {
				t.Errorf("stdout = %q; want %q", got, test.wantOut)
			}
			if got := stderr.String(); got != test.wantErrOut {
				t.Errorf("stderr = %q; want %q", got, test.wantErrOut)
			}
		})
	}
}

func TestRunWithRuntimePropagatesErrorsWithoutPrintingSecrets(t *testing.T) {
	want := errors.New("bootstrap unavailable")
	runtime := &fakeRuntime{err: want, address: "secret-address"}
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	if err := runWithRuntime(context.Background(), "debug-address", &stdout, &stderr, runtime); !errors.Is(err, want) {
		t.Fatalf("error = %v; want %v", err, want)
	}
	if stdout.Len() != 0 || stderr.Len() != 0 {
		t.Fatalf("secret-bearing command wrote on failure: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

func TestRunWithServiceCommands(t *testing.T) {
	tests := []struct {
		command string
		want    string
		verify  func(*fakeServiceRuntime) bool
	}{
		{command: "install", want: "Nimote Connect background service installed and started.\n", verify: func(service *fakeServiceRuntime) bool { return service.installed }},
		{command: "uninstall", want: "Nimote Connect background service removed.\n", verify: func(service *fakeServiceRuntime) bool { return service.uninstalled }},
		{command: "restart", want: "Nimote Connect background service restarted.\n", verify: func(service *fakeServiceRuntime) bool { return service.restarted }},
	}
	for _, test := range tests {
		t.Run(test.command, func(t *testing.T) {
			service := &fakeServiceRuntime{}
			var stdout bytes.Buffer
			if err := runWithService(context.Background(), test.command, &stdout, service); err != nil {
				t.Fatal(err)
			}
			if stdout.String() != test.want || !test.verify(service) {
				t.Fatalf("service command output/state = %q, %#v", stdout.String(), service)
			}
		})
	}
}

func TestGUIMissingDesktopReportsInstallGuidance(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("LOCALAPPDATA", home)
	err := Run(context.Background(), []string{"gui"}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(diagnostic.String(err), "Install a NimoteConn desktop bundle") {
		t.Fatalf("missing guidance for unavailable desktop app: %v", err)
	}
}
