// Package hostservice owns operating-system service integration for Nimote Connect.
// It deliberately contains no control-plane or transport code.
package hostservice

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/diagnostic"
)

const (
	label                = "com.nimote.connect"
	launchdReloadTimeout = 30 * time.Second
)

type commandRunner func(context.Context, string, ...string) error

// Config supplies the small platform boundary. Tests can provide temporary
// directories and a recording runner without interacting with a real service
// manager.
type Config struct {
	OS         string
	Executable string
	ConfigDir  string
	HomeDir    string
	UID        int
	Run        commandRunner
}

// Service installs and controls one per-user host service.
type Service struct{ config Config }

// NewDefault returns the production per-user service integration.
func NewDefault() (*Service, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, diagnostic.New("could not locate the Nimote Connect executable", "The operating system did not provide the path of the running client.", "Run the installed `nimote-connect` binary directly and retry.")
	}
	configDir, err := os.UserConfigDir()
	if err != nil {
		return nil, diagnostic.New("could not locate the user configuration directory", "The operating system did not provide a usable per-user configuration directory.", "Run as the desktop user with a valid home directory, then retry.")
	}
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, diagnostic.New("could not locate the user home directory", "The operating system did not provide a usable home directory for the service.", "Run as the desktop user with a valid home directory, then retry.")
	}
	return New(Config{OS: runtime.GOOS, Executable: executable, ConfigDir: configDir, HomeDir: homeDir, UID: os.Getuid()})
}

// New validates a platform service configuration.
func New(config Config) (*Service, error) {
	if config.OS == "" {
		config.OS = runtime.GOOS
	}
	if config.OS != "linux" && config.OS != "darwin" && config.OS != "windows" {
		return nil, diagnostic.New("Nimote Connect services are not supported on this platform", "Automatic background operation is available on macOS, Linux, and Windows.", "Run `nimoteconn start` in a terminal instead.")
	}
	if !filepath.IsAbs(config.Executable) || strings.ContainsAny(config.Executable, "\x00\r\n") {
		return nil, errors.New("invalid nimote-connect executable path")
	}
	if config.ConfigDir == "" || config.HomeDir == "" {
		return nil, errors.New("user service directories are required")
	}
	if config.UID < 0 && config.OS != "windows" {
		return nil, errors.New("user ID is required")
	}
	if config.Run == nil {
		config.Run = runCommand
	}
	return &Service{config: config}, nil
}

// Install writes and enables a per-user background service, then starts it.
func (s *Service) Install(ctx context.Context) error {
	if s.config.OS == "windows" {
		return s.installWindows(ctx)
	}
	path := s.definitionPath()
	_, wasInstalled := os.Stat(path)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create Nimote Connect service directory: %w", err)
	}
	if err := writePrivateFile(path, s.definition()); err != nil {
		return fmt.Errorf("write Nimote Connect service definition: %w", err)
	}
	if s.config.OS == "linux" {
		if err := s.run(ctx, "systemctl", "--user", "daemon-reload"); err != nil {
			return serviceManagerError("reload", err)
		}
		if err := s.run(ctx, "systemctl", "--user", "enable", filepath.Base(path)); err != nil {
			return serviceManagerError("enable", err)
		}
		if err := s.run(ctx, "systemctl", "--user", "restart", filepath.Base(path)); err != nil {
			return serviceManagerError("restart", err)
		}
		return nil
	}
	if err := s.loadLaunchAgent(ctx, path, wasInstalled == nil); err != nil {
		return serviceManagerError("start", err)
	}
	return nil
}

// Uninstall stops, disables, and removes only Nimote Connect's own service file.
func (s *Service) Uninstall(ctx context.Context) error {
	path := s.definitionPath()
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("inspect Nimote Connect service definition: %w", err)
	}
	if s.config.OS == "windows" {
		return s.uninstallWindows(ctx, path)
	}
	if s.config.OS == "linux" {
		if err := s.run(ctx, "systemctl", "--user", "disable", "--now", filepath.Base(path)); err != nil {
			return serviceManagerError("stop and disable", err)
		}
		if err := s.run(ctx, "systemctl", "--user", "daemon-reload"); err != nil {
			return serviceManagerError("reload", err)
		}
	} else if err := s.run(ctx, "launchctl", "bootout", fmt.Sprintf("gui/%d", s.config.UID), path); err != nil {
		return serviceManagerError("stop", err)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove Nimote Connect service definition: %w", err)
	}
	return nil
}

// Restart asks the native manager to restart the existing Nimote Connect service.
func (s *Service) Restart(ctx context.Context) error {
	path := s.definitionPath()
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return diagnostic.New("Nimote Connect service is not installed", "No per-user background service is configured for this host.", "Run `nimoteconn install` first.")
		}
		return fmt.Errorf("inspect Nimote Connect service definition: %w", err)
	}
	if s.config.OS == "windows" {
		return s.restartWindows(ctx)
	}
	if s.config.OS == "linux" {
		if err := s.run(ctx, "systemctl", "--user", "restart", filepath.Base(path)); err != nil {
			return serviceManagerError("restart", err)
		}
		return nil
	}
	if err := s.loadLaunchAgent(ctx, path, true); err != nil {
		return serviceManagerError("restart", err)
	}
	return nil
}

func (s *Service) loadLaunchAgent(ctx context.Context, path string, reload bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Finish the reload once started, even if the caller cancels after bootout.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), launchdReloadTimeout)
	defer cancel()
	domain := fmt.Sprintf("gui/%d", s.config.UID)
	if reload {
		// bootout may report that the service is already unloaded. In both cases
		// bootstrap loads the existing definition without replacing its settings.
		_ = s.run(ctx, "launchctl", "bootout", domain, path)
	}
	return s.run(ctx, "launchctl", "bootstrap", domain, path)
}

func (s *Service) definitionPath() string {
	if s.config.OS == "windows" {
		return filepath.Join(s.config.ConfigDir, "nimote-connect", "service.xml")
	}
	if s.config.OS == "linux" {
		return filepath.Join(s.config.ConfigDir, "systemd", "user", "nimote-connect.service")
	}
	return filepath.Join(s.config.HomeDir, "Library", "LaunchAgents", label+".plist")
}

func (s *Service) definition() []byte {
	if s.config.OS == "linux" {
		description := "Nimote Connect"
		return []byte("[Unit]\nDescription=" + description + "\nAfter=network-online.target\nWants=network-online.target\nStartLimitIntervalSec=60\nStartLimitBurst=3\n\n[Service]\nType=simple\nExecStart=" + systemdQuote(s.config.Executable) + " start\nRestart=on-failure\nRestartSec=5\n\n[Install]\nWantedBy=default.target\n")
	}
	return []byte(launchdPlist(s.config.Executable))
}

func (s *Service) run(ctx context.Context, name string, args ...string) error {
	return s.config.Run(ctx, name, args...)
}

func runCommand(ctx context.Context, name string, args ...string) error {
	command := exec.CommandContext(ctx, name, args...)
	hideManagerWindow(command)
	output, err := command.CombinedOutput()
	if err != nil && len(output) != 0 {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(output)))
	}
	return err
}

func writePrivateFile(path string, value []byte) error {
	temporary, err := os.CreateTemp(filepath.Dir(path), ".nimote-connect-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o600); err != nil {
		_ = temporary.Close()
		return err
	}
	if _, err := temporary.Write(value); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryPath, path)
}

func serviceManagerError(action string, err error) error {
	return diagnostic.New("Nimote Connect service could not "+action, "The operating system did not accept the per-user service request.", "Confirm that your user-session service manager is available, then retry.", "Run `nimoteconn start` in a terminal for foreground operation.")
}

func systemdQuote(value string) string {
	return "\"" + strings.ReplaceAll(strings.ReplaceAll(value, "\\", "\\\\"), "\"", "\\\"") + "\""
}

func launchdPlist(executable string) string {
	// Build the small plist directly so the executable path is XML-escaped by
	// encoding/xml rather than interpolated into an XML document.
	return "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n<plist version=\"1.0\">\n<dict>\n  <key>Label</key>\n  <string>" + xmlEscape(label) + "</string>\n  <key>ProgramArguments</key>\n  <array>\n    <string>" + xmlEscape(executable) + "</string>\n    <string>start</string>\n  </array>\n  <key>RunAtLoad</key>\n  <true/>\n  <key>KeepAlive</key>\n  <dict><key>SuccessfulExit</key><false/></dict>\n  <key>ThrottleInterval</key>\n  <integer>30</integer>\n</dict>\n</plist>\n"
}

func xmlEscape(value string) string {
	var builder strings.Builder
	_ = xml.EscapeText(&builder, []byte(value))
	return builder.String()
}
