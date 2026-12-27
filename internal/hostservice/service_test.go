package hostservice

import (
	"context"
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type recordedCommand struct {
	name string
	args []string
}

func TestLinuxInstallRestartAndUninstall(t *testing.T) {
	var commands []recordedCommand
	service := newTestService(t, "linux", func(_ context.Context, name string, args ...string) error {
		commands = append(commands, recordedCommand{name: name, args: append([]string(nil), args...)})
		return nil
	})
	path := service.definitionPath()

	if err := service.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(contents)
	for _, want := range []string{"ExecStart=\"/opt/Nimote Connect/nimote-connect\" start", "Restart=on-failure", "RestartSec=5"} {
		if !strings.Contains(text, want) {
			t.Fatalf("systemd definition missing %q:\n%s", want, text)
		}
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("definition permissions = %v, %v; want 0600", info.Mode(), err)
	}
	if err := service.Restart(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := service.Uninstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("service definition remains: %v", err)
	}
	want := []recordedCommand{
		{name: "systemctl", args: []string{"--user", "daemon-reload"}},
		{name: "systemctl", args: []string{"--user", "enable", "nimote-connect.service"}},
		{name: "systemctl", args: []string{"--user", "restart", "nimote-connect.service"}},
		{name: "systemctl", args: []string{"--user", "restart", "nimote-connect.service"}},
		{name: "systemctl", args: []string{"--user", "disable", "--now", "nimote-connect.service"}},
		{name: "systemctl", args: []string{"--user", "daemon-reload"}},
	}
	if len(commands) != len(want) {
		t.Fatalf("commands = %#v; want %#v", commands, want)
	}
	for index := range want {
		if commands[index].name != want[index].name || strings.Join(commands[index].args, "|") != strings.Join(want[index].args, "|") {
			t.Fatalf("command %d = %#v; want %#v", index, commands[index], want[index])
		}
	}
}

func TestMacOSDefinitionAndCommands(t *testing.T) {
	var commands []recordedCommand
	service := newTestService(t, "darwin", func(_ context.Context, name string, args ...string) error {
		commands = append(commands, recordedCommand{name: name, args: append([]string(nil), args...)})
		return nil
	})
	if err := service.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(service.definitionPath())
	if err != nil {
		t.Fatal(err)
	}
	text := string(contents)
	for _, want := range []string{"<key>ProgramArguments</key>", "<string>/opt/Nimote Connect/nimote-connect</string>", "<key>SuccessfulExit</key><false/>", "<key>ThrottleInterval</key>"} {
		if !strings.Contains(text, want) {
			t.Fatalf("launchd definition missing %q:\n%s", want, text)
		}
	}
	var document struct{}
	if err := xml.Unmarshal(contents, &document); err != nil {
		t.Fatalf("launchd definition is not valid XML: %v", err)
	}
	if err := service.Restart(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := service.Uninstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(commands) != 4 || commands[0].name != "launchctl" || commands[0].args[0] != "bootstrap" || commands[1].args[0] != "bootout" || commands[2].args[0] != "bootstrap" || commands[3].args[0] != "bootout" {
		t.Fatalf("launchctl commands = %#v", commands)
	}
}

func TestServiceRejectsUnsupportedPlatformAndMissingInstall(t *testing.T) {
	if _, err := New(Config{OS: "freebsd", Executable: "/opt/nimote-connect", ConfigDir: t.TempDir(), HomeDir: t.TempDir(), UID: 1}); err == nil {
		t.Fatal("New(freebsd) error = nil")
	}
	service := newTestService(t, "linux", func(context.Context, string, ...string) error { return nil })
	if err := service.Restart(context.Background()); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("Restart missing definition error = %v", err)
	}
	if err := service.Uninstall(context.Background()); err != nil {
		t.Fatalf("Uninstall missing definition error = %v", err)
	}
}

func newTestService(t *testing.T, platform string, run commandRunner) *Service {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Unix service fixture uses Unix paths and permissions")
	}
	root := t.TempDir()
	service, err := New(Config{
		OS: platform, Executable: "/opt/Nimote Connect/nimote-connect",
		ConfigDir: filepath.Join(root, "config"), HomeDir: filepath.Join(root, "home"), UID: 501, Run: run,
	})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func TestWindowsTaskLifecycle(t *testing.T) {
	dir := t.TempDir()
	executable := filepath.Join(dir, "Nimote & Connect.exe")
	var requests []string
	service, err := New(Config{OS: "windows", Executable: executable, ConfigDir: dir, HomeDir: dir, UID: -1,
		Run: func(_ context.Context, name string, args ...string) error {
			requests = append(requests, filepath.Base(name)+" "+args[0])
			return nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Install(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := VerifyWindowsTaskExecutable(service.definitionPath(), executable); err != nil {
		t.Fatal(err)
	}
	if err := VerifyWindowsTaskExecutable(service.definitionPath(), filepath.Join(dir, "other.exe")); err == nil {
		t.Fatal("task accepted an unrelated executable")
	}
	if err := service.Restart(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := service.Uninstall(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := "schtasks.exe /Create|schtasks.exe /Run|Nimote & Connect.exe stop|schtasks.exe /Run|Nimote & Connect.exe stop|schtasks.exe /Delete"
	if got := strings.Join(requests, "|"); got != want {
		t.Fatalf("commands = %q; want %q", got, want)
	}
}
