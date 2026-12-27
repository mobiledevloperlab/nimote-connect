package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestURLValidation(t *testing.T) {
	for _, s := range []string{"", "http://example.com", "https://", "https://user:password@example.com", "https://example.com?token=x", "https://example.com#x", "https://example.com/x y"} {
		if validURL(s) == nil {
			t.Errorf("accepted %q", s)
		}
	}
	if err := validURL("https://us-central1-nimotecode.cloudfunctions.net/nimoteConnect"); err != nil {
		t.Fatal(err)
	}
}

func TestRejectNonHostArtifacts(t *testing.T) {
	text := filepath.Join(t.TempDir(), "binary")
	os.WriteFile(text, []byte("not a binary"), 0600)
	if inspect(text, "linux", "arm64", "0.1.0", "", "") == nil {
		t.Fatal("accepted text")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if inspect(self, runtime.GOOS, runtime.GOARCH, "0.1.0", "", "") == nil {
		t.Fatal("accepted unrelated Go binary")
	}
}

// Execute the real installer against an isolated HOME and fake service manager.
// No Firebase, SSH, real service or production binding is accessed.
func TestInstallerLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix installer fixture uses Unix executables and paths")
	}
	if os.Geteuid() == 0 {
		t.Skip("installer requires a non-root user")
	}
	script, err := os.ReadFile("../../scripts/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"fresh", "upgrade", "failed-upgrade", "host-failed-upgrade", "corrupt", "skip-unbound", "startup-timeout", "mac-fresh", "mac-upgrade", "mac-failed-upgrade", "mac-host-failed-upgrade"} {
		t.Run(scenario, func(t *testing.T) {
			mac := strings.HasPrefix(scenario, "mac-")
			scenario = strings.TrimPrefix(scenario, "mac-")
			dir := t.TempDir()
			home := filepath.Join(dir, "home")
			bundle := filepath.Join(dir, "bundle")
			mocks := filepath.Join(dir, "mocks")
			configDir := filepath.Join(home, ".config")
			if mac {
				configDir = filepath.Join(home, "Library/Application Support")
			}
			for _, d := range []string{home, bundle, mocks, filepath.Join(home, ".local/bin"), filepath.Join(configDir, "nimote-connect"), filepath.Join(home, ".config/systemd/user"), filepath.Join(home, "Library/LaunchAgents")} {
				if err := os.MkdirAll(d, 0700); err != nil {
					t.Fatal(err)
				}
			}
			put := func(p, s string) {
				t.Helper()
				if err := os.WriteFile(p, []byte(s), 0755); err != nil {
					t.Fatal(err)
				}
			}
			put(filepath.Join(bundle, "install.sh"), string(script))
			program := `#!/bin/bash
printf 'binary:%s\n' "$1" >> "$CALLS"
case "$1" in
 version) echo 'nimote-connect 0.1.0' ;;
 wait-ready) [[ "$START_STOPPED" != 1 ]] ;;
esac
`
			put(filepath.Join(bundle, "nimote-connect"), program)
			if err := os.MkdirAll(filepath.Join(bundle, "host"), 0700); err != nil {
				t.Fatal(err)
			}
			host := `#!/bin/bash
printf 'host:%s\n' "$1" >> "$CALLS"
case "$1" in
 version) echo 'nimotehost 2.5.0+connect.0.1.0' ;;
 setup) [[ "$FAIL_HOST_SETUP" != 1 ]] ;;
esac
`
			put(filepath.Join(bundle, "host", "nimotehost"), host)
			put(filepath.Join(bundle, "SHA256SUMS"), fmt.Sprintf("%x  ./nimote-connect\n%x  ./install.sh\n%x  ./host/nimotehost\n", sha256.Sum256([]byte(program)), sha256.Sum256(script), sha256.Sum256([]byte(host))))
			put(filepath.Join(mocks, "systemctl"), `#!/bin/bash
printf 'manager:%s\n' "$*" >> "$CALLS"
if [[ "$*" == *restart* && "$FAIL_RESTART" == 1 ]]; then exit 1; fi
`)
			put(filepath.Join(mocks, "uname"), "#!/bin/bash\necho Linux\n")
			if mac {
				put(filepath.Join(mocks, "uname"), "#!/bin/bash\necho Darwin\n")
				put(filepath.Join(mocks, "launchctl"), `#!/bin/bash
printf 'launch:%s\n' "$*" >> "$CALLS"
if [[ "$1" == bootstrap && "$FAIL_RESTART" == 1 ]]; then exit 1; fi
`)
			}
			upgrade := strings.Contains(scenario, "upgrade")
			target := filepath.Join(home, ".local/bin/nimote-connect")
			service := filepath.Join(home, ".config/systemd/user/nimote-connect.service")
			if mac {
				service = filepath.Join(home, "Library/LaunchAgents/com.nimote.connect.plist")
			}
			definition := "[Service]\nExecStart=" + target + " start\nEnvironment=KEEP_CUSTOM=1\n"
			if upgrade {
				put(target, "old binary")
				put(service, definition)
				put(filepath.Join(configDir, "nimote-connect/device-binding.json"), "existing binding")
			}
			if scenario == "corrupt" {
				put(filepath.Join(bundle, "nimote-connect"), "corrupted")
			}
			args := []string{filepath.Join(bundle, "install.sh")}
			if scenario == "skip-unbound" {
				args = append(args, "--skip-login")
			}
			cmd := exec.Command("bash", args...)
			fail := "0"
			if scenario == "failed-upgrade" {
				fail = "1"
			}
			calls := filepath.Join(dir, "calls")
			cmd.Env = append(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"), "PATH="+mocks+":"+os.Getenv("PATH"), "CALLS="+calls, "FAIL_RESTART="+fail, "FAIL_HOST_SETUP="+map[bool]string{true: "1", false: "0"}[scenario == "host-failed-upgrade"], "START_STOPPED="+map[bool]string{true: "1", false: "0"}[scenario == "startup-timeout"])
			out, err := cmd.CombinedOutput()
			success := scenario == "fresh" || scenario == "upgrade"
			if (err == nil) != success {
				t.Fatalf("err=%v output=%s", err, out)
			}
			log, _ := os.ReadFile(calls)
			if success {
				readyAt := strings.Index(string(log), "binary:wait-ready")
				setupAt := strings.Index(string(log), "host:setup")
				if readyAt < 0 || setupAt <= readyAt {
					t.Fatalf("Host setup did not follow the readiness check: %s", log)
				}
			}
			if scenario == "startup-timeout" && (!strings.Contains(string(log), "binary:wait-ready") ||
				strings.Contains(string(log), "host:setup")) {
				t.Fatalf("Host setup should be skipped after the readiness check fails: %s", log)
			}
			if scenario == "upgrade" {
				restart := "manager:--user restart"
				stop := "manager:--user stop"
				if mac {
					restart = "launch:bootstrap"
					stop = "launch:bootout"
				}
				if strings.Contains(string(log), "binary:login") || !strings.Contains(string(log), "binary:stop") || !strings.Contains(string(log), restart) {
					t.Fatalf("unexpected sequence: %s", log)
				}
				if strings.Index(string(log), stop) > strings.Index(string(log), restart) {
					t.Fatal("restart before stop")
				}
				actual, _ := os.ReadFile(service)
				if string(actual) != definition {
					t.Fatal("custom service settings lost")
				}
			}
			if scenario == "failed-upgrade" {
				old, _ := os.ReadFile(target)
				if string(old) != "old binary" {
					t.Fatal("previous binary not restored")
				}
				if strings.Contains(string(out), "process is running") {
					t.Fatal("false success")
				}
			}
			if scenario == "corrupt" {
				if len(log) > 0 {
					t.Fatal("executed corrupt package")
				}
			}
			if scenario == "skip-unbound" || scenario == "startup-timeout" {
				if _, err := os.Stat(target); !os.IsNotExist(err) {
					t.Fatal("changed installation without binding")
				}
			}
		})
	}
}
