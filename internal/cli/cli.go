// Package cli contains the host CLI command dispatch.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/auth"
	"github.com/mobiledevloperlab/nimote-connect/internal/buildinfo"
	"github.com/mobiledevloperlab/nimote-connect/internal/controlplane"
	"github.com/mobiledevloperlab/nimote-connect/internal/daemon"
	"github.com/mobiledevloperlab/nimote-connect/internal/diagnostic"
	"github.com/mobiledevloperlab/nimote-connect/internal/hostservice"
	"github.com/mobiledevloperlab/nimote-connect/internal/tailscalewizard"
)

// controlPlaneURL is injected by scripts/build.sh from the public release config.
// Direct source builds have no default; development/tests may override via environment,
// while distributed binaries work without a second wrapper or config file.
var controlPlaneURL string

var errLoginExpired = diagnostic.New("device login expired before approval", "The displayed device code was not approved before it expired.", "Run `nimoteconn login` again and approve the new code in NimoteCode.")
var errRevokeUnconfirmed = errors.New("cloud unbinding unconfirmed")

// DesktopErrorCode is the allowlisted failure protocol used by the desktop UI.
func DesktopErrorCode(err error) string {
	switch {
	case errors.Is(err, daemon.ErrSSHUnavailable):
		return "ssh_unreachable"
	case errors.Is(err, errLoginExpired):
		return "code_expired"
	case errors.Is(err, errRevokeUnconfirmed):
		return "revoke_unconfirmed"
	case errors.Is(err, controlplane.ErrUnavailable):
		return "cloud_unavailable"
	case errors.Is(err, controlplane.ErrRouteUnavailable):
		return "cloud_incompatible"
	default:
		return "unknown"
	}
}

type daemonRuntime interface {
	Start(context.Context, io.Writer) error
	Status() (daemon.State, error)
	Stop(context.Context) (bool, error)
	DebugAddress() (string, error)
}

type serviceRuntime interface {
	Install(context.Context) error
	Uninstall(context.Context) error
	Restart(context.Context) error
}

var newHostService = hostservice.NewDefault

// Run executes a Nimote Connect CLI command.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return RunAs(ctx, "nimoteconn", args, stdout, stderr)
}

// RunAs preserves the historical CLI identity when invoked by the service.
func RunAs(ctx context.Context, name string, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || (len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h")) {
		_, err := fmt.Fprintln(stdout, usage(name))
		return err
	}
	if args[0] == "gui" {
		switch {
		case len(args) == 1:
			return launchGUI(ctx, nil)
		case len(args) == 2 && args[1] == "--connect":
			return launchGUI(ctx, args[1:])
		default:
			return diagnostic.New("Invalid desktop launch command", "", "Usage: "+name+" gui [--connect]")
		}
	}
	if len(args) > 0 && args[0] == "host" {
		return runHost(ctx, args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "personal-tailscale" {
		return tailscalewizard.Run(ctx, name+" personal-tailscale", args[1:], stdout)
	}
	if args[0] == "remote-access" {
		return runRemoteAccess(ctx, name, args[1:], stdout)
	}
	if len(args) != 1 {
		return diagnostic.New("Expected one Nimote Connect command", "", fmt.Sprintf("Run `%s help` for command usage.", name))
	}
	if args[0] == "version" {
		_, err := fmt.Fprintf(stdout, "%s %s\n", name, buildinfo.Version)
		return err
	}
	switch args[0] {
	case "login", "login-code", "desktop-login", "desktop-info", "logout", "install", "uninstall", "restart", "start", "stop", "status", "debug-address", "doctor", "wait-ready":
	default:
		return diagnostic.New("Unknown Nimote Connect command", "", fmt.Sprintf("Run `%s help` to list available commands.", name))
	}

	config, err := daemon.DefaultConfig()
	if err != nil {
		return err
	}
	switch args[0] {
	case "login", "login-code", "desktop-login":
		return loginWithCode(ctx, stdout, config.StateDir, func(approval loginApproval) error {
			switch args[0] {
			case "desktop-login":
				return json.NewEncoder(stdout).Encode(approval)
			case "login-code":
				_, err := fmt.Fprintln(stdout, approval.Code)
				return err
			default:
				_, err := fmt.Fprintf(stdout, "Open NimoteCode and enter:\n%s\n", approval.Code)
				return err
			}
		})
	}
	if args[0] == "logout" {
		runtime, err := daemon.New(config)
		if err != nil {
			return err
		}
		return logout(ctx, stdout, config.StateDir, runtime)
	}
	if args[0] == "install" || args[0] == "restart" {
		if err := requireLogin(config.StateDir); err != nil && !(config.PrivateOnly && errors.Is(err, auth.ErrNoBinding)) {
			return err
		}
	}
	if args[0] == "install" || args[0] == "uninstall" || args[0] == "restart" {
		service, err := newHostService()
		if err != nil {
			return err
		}
		return runWithService(ctx, args[0], stdout, service)
	}
	runtime, err := daemon.New(config)
	if err != nil {
		return err
	}
	switch args[0] {
	case "desktop-info", "doctor":
		return writeLocalStatus(ctx, stdout, config.StateDir, runtime, args[0] == "doctor")
	case "wait-ready":
		return waitForReady(ctx, stdout, runtime.Status, time.Second)
	}
	return runWithRuntime(ctx, args[0], stdout, stderr, runtime)
}

func runRemoteAccess(ctx context.Context, name string, args []string, stdout io.Writer) error {
	usage := fmt.Sprintf("Usage: %s remote-access <status|enable|disable>", name)
	if len(args) == 0 || (len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h")) {
		_, err := fmt.Fprintln(stdout, usage)
		return err
	}
	if len(args) != 1 || (args[0] != "status" && args[0] != "enable" && args[0] != "disable") {
		return diagnostic.New("Invalid remote access command", "", usage)
	}
	config, err := daemon.DefaultConfig()
	if err != nil {
		return err
	}
	runtime, err := daemon.New(config)
	if err != nil {
		return err
	}
	if args[0] == "status" {
		return printRemoteAccessStatus(stdout, runtime)
	}
	enabled := args[0] == "enable"
	if enabled {
		if err := requireLogin(config.StateDir); err != nil {
			return err
		}
	}
	service, err := newHostService()
	if err != nil {
		return err
	}
	if err := runtime.SetRemoteAccess(ctx, enabled, service.Restart); err != nil {
		return err
	}
	return printRemoteAccessStatus(stdout, runtime)
}

func printRemoteAccessStatus(stdout io.Writer, runtime *daemon.Service) error {
	state, err := runtime.Status()
	if err != nil {
		return err
	}
	remote := runtime.RemoteAccess(state)
	message := "Remote access is off."
	switch {
	case remote.Online:
		message = "Remote access is registered. Connect from NimoteCode to verify SSH and the Host session."
	case remote.Phase == daemon.RemoteAuthorizationRequired:
		message = "Remote access needs a new device binding. Run nimoteconn login, then nimoteconn restart."
	case remote.Phase == daemon.RemoteSSHUnavailable:
		message = "Remote access could not reach local SSH. Restore the SSH service, then run nimoteconn restart."
	case remote.Phase == daemon.RemoteRetrying:
		message = "Nimote registration is unavailable. Connect will retry automatically."
	case remote.Phase == daemon.RemoteServiceError:
		message = "Remote access could not start. Run nimoteconn doctor, then retry."
	case remote.Enabled && state.Running:
		message = "Remote access is enabled and waiting for Nimote registration."
	case remote.Enabled:
		message = "Remote access is enabled. The background service is stopped."
	}
	_, err = fmt.Fprintln(stdout, message)
	return err
}

func runHost(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	executable, installer, err := hostExecutable()
	if err != nil {
		return err
	}
	command := exec.CommandContext(ctx, executable, args...)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, stdout, stderr
	err = command.Run()
	if errors.Is(err, os.ErrNotExist) {
		return diagnostic.Wrap(err, "NimoteHost executable was not found",
			"The host subcommand needs the Host companion installed for this user.",
			"Run `"+installer+"` from an extracted Nimote Connect bundle, then retry.")
	}
	return err
}

func hostExecutable() (path, installer string, err error) {
	if runtime.GOOS == "windows" {
		local, err := os.UserCacheDir()
		if err != nil {
			return "", "", err
		}
		return filepath.Join(local, "NimoteHost", "nimotehost.exe"), `.\install.ps1`, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	return filepath.Join(home, ".local", "share", "nimotehost", "nimotehost"), "./install.sh", nil
}

type loginApproval struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func loginWithCode(ctx context.Context, stdout io.Writer, stateDir string, showCode func(loginApproval) error) error {
	endpoint := configuredControlPlaneURL()
	client, err := controlplane.New(endpoint)
	if err != nil {
		return err
	}
	name, err := os.Hostname()
	if err != nil || strings.TrimSpace(name) == "" {
		name = "Nimote Connect device"
	}
	start, err := client.StartLogin(ctx, controlplane.Descriptor{
		Name: name, Platform: runtime.GOOS, Arch: runtime.GOARCH, ClientVersion: buildinfo.Version,
	})
	if err != nil {
		return err
	}
	expiresAt := time.Now().Add(time.Duration(start.ExpiresIn) * time.Second)
	if err := showCode(loginApproval{Code: start.UserCode, ExpiresAt: expiresAt}); err != nil {
		return err
	}
	pollCtx, cancel := context.WithDeadline(ctx, expiresAt)
	defer cancel()
	pollInterval := time.Duration(start.PollInterval) * time.Second
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		status, err := client.LoginStatus(pollCtx, start.UserCode, start.DeviceCode)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if pollCtx.Err() != nil {
			return errLoginExpired
		}
		switch {
		case errors.Is(err, controlplane.ErrUnavailable):
			// Retry with the same code until approval or expiry.
		case err != nil:
			return err
		case status.State == "approved":
			if status.DeviceID == "" || status.DeviceCredential == "" {
				return diagnostic.New("received an incomplete approved-device response", "The control plane approved the login but omitted required device credentials.", "Update the client and confirm the current control-plane functions are deployed, then log in again.")
			}
			if err := auth.NewStore(stateDir).Save(auth.Binding{
				DeviceID: status.DeviceID, DeviceCredential: status.DeviceCredential, ControlPlaneURL: endpoint,
			}); err != nil {
				return err
			}
			_, err := fmt.Fprintln(stdout, "Login successful.")
			return err
		case status.State == "expired":
			return errLoginExpired
		case status.State == "pending":
		default:
			return diagnostic.New("received an invalid device-login status", "The control plane returned a login state this client does not recognize.", "Update the client and confirm the current control-plane functions are deployed, then try again.")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-pollCtx.Done():
			if err := ctx.Err(); err != nil {
				return err
			}
			return errLoginExpired
		case <-ticker.C:
		}
	}
}

func configuredControlPlaneURL() string {
	if endpoint := strings.TrimSpace(os.Getenv("NIMOTE_CONNECT_CONTROL_PLANE_URL")); endpoint != "" {
		return endpoint
	}
	return strings.TrimSpace(controlPlaneURL)
}

func logout(ctx context.Context, stdout io.Writer, stateDir string, runtime daemonRuntime) error {
	_, err := runtime.Stop(ctx)
	if err != nil {
		return err
	}
	store := auth.NewStore(stateDir)
	binding, err := store.Load()
	if err != nil {
		return err
	}
	client, err := controlplane.New(binding.ControlPlaneURL)
	if err != nil {
		return err
	}
	if err := client.Revoke(ctx, binding); err != nil && !errors.Is(err, controlplane.ErrAuthenticationRequired) {
		return errors.Join(errRevokeUnconfirmed, err)
	}
	if err := store.Delete(); err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, "Nimote Connect logged out.")
	return err
}

func requireLogin(stateDir string) error {
	if _, err := auth.NewStore(stateDir).Load(); err != nil {
		return err
	}
	return nil
}

func runWithService(ctx context.Context, command string, stdout io.Writer, service serviceRuntime) error {
	switch command {
	case "install":
		if err := service.Install(ctx); err != nil {
			return err
		}
		_, err := fmt.Fprintln(stdout, "Nimote Connect background service installed and started.")
		return err
	case "uninstall":
		if err := service.Uninstall(ctx); err != nil {
			return err
		}
		_, err := fmt.Fprintln(stdout, "Nimote Connect background service removed.")
		return err
	case "restart":
		if err := service.Restart(ctx); err != nil {
			return err
		}
		_, err := fmt.Fprintln(stdout, "Nimote Connect background service restarted.")
		return err
	default:
		return usageError()
	}
}

func runWithRuntime(ctx context.Context, command string, stdout, stderr io.Writer, runtime daemonRuntime) error {
	switch command {
	case "start":
		return runtime.Start(ctx, stdout)
	case "status":
		state, err := runtime.Status()
		if err != nil {
			return err
		}
		if !state.Running {
			_, err = fmt.Fprintln(stdout, "Status: Stopped")
			return err
		}
		if state.PID <= 1 {
			_, err = fmt.Fprintln(stdout, "Status: Starting")
			return err
		}
		_, err = fmt.Fprintf(stdout, "Status: Running\nPID: %d\n", state.PID)
		return err
	case "stop":
		stopped, err := runtime.Stop(ctx)
		if err != nil {
			return err
		}
		if stopped {
			_, err = fmt.Fprintln(stdout, "Nimote Connect stopped.")
		} else {
			_, err = fmt.Fprintln(stdout, "Nimote Connect is not running.")
		}
		return err
	case "debug-address":
		address, err := runtime.DebugAddress()
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintln(stderr, "WARNING: TAILCAT_ADDR is an ephemeral connection secret; share it only with the test client."); err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "TAILCAT_ADDR=%s\n", address)
		return err
	default:
		return usageError()
	}
}

func usageError() error {
	return diagnostic.New("Invalid Nimote Connect command", "Use one supported command at a time.", "Run `nimoteconn help` to list available commands.")
}

func usage(name string) string {
	return "Usage: " + name + ` <command>

Commands:
  gui                 Open NimoteConn desktop app
  host                Run a NimoteHost command (for example: host status)
  personal-tailscale  Manage the optional personal tailnet route
  remote-access       View or change Nimote remote access
  login               Bind this computer to NimoteCode
  logout              Stop the local daemon and remove this computer's binding
  install             Install and start the per-user background service
  uninstall           Stop and remove the per-user background service
  start               Run in the foreground
  stop                Stop the running daemon
  restart             Restart the installed background service
  status              Show daemon status
  doctor              Print a shareable JSON report of local checks
  wait-ready          Wait for a stable local daemon (up to 30 seconds)
  version             Print client version
  help                Show this help`
}
