//go:build linux || darwin

package githubworkflow

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/mobiledevloperlab/nimotehost/pkg/hostclient"
)

// This acceptance test takes unpacked release archives. Host and Connect run
// their real CLI/service entry points. Only the OS manager, GitHub and the
// external Agent/control-plane protocols are supplied by fixtures.
func TestCommercialBundleUpgrade(t *testing.T) {
	bundle := os.Getenv("NIMOTE_TEST_BUNDLE")
	oldHost := os.Getenv("NIMOTE_TEST_LEGACY_HOST")
	community := os.Getenv("NIMOTE_TEST_COMMUNITY_HOST")
	if bundle == "" || oldHost == "" || community == "" {
		t.Skip("set NIMOTE_TEST_BUNDLE, NIMOTE_TEST_LEGACY_HOST and NIMOTE_TEST_COMMUNITY_HOST to unpacked release paths")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	home := filepath.Join(tmp, "fixture home")
	config := filepath.Join(home, ".config")
	if runtime.GOOS == "darwin" {
		config = filepath.Join(home, "Library", "Application Support")
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("NIMOTE_CONNECT_ENABLE_PUBLIC_TRANSPORT", "")
	var loginStarts atomic.Int32
	var publicCalls atomic.Int32
	cp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/device-login/start":
			loginStarts.Add(1)
			fmt.Fprint(w, `{"deviceCode":"fixture-device-code","userCode":"TESTCODE","pollInterval":1,"expiresIn":30}`)
		case "/device-login/status":
			fmt.Fprint(w, `{"state":"approved","deviceId":"fixture-device","deviceCredential":"fixture-credential"}`)
		default:
			publicCalls.Add(1)
			http.NotFound(w, r)
		}
	}))
	defer cp.Close()
	t.Setenv("NIMOTE_CONNECT_CONTROL_PLANE_URL", cp.URL)
	_, issue, repo := newWorkflowFixture(t)
	issue.ExecutionPolicy = "smart"
	verificationPermit := filepath.Join(tmp, "allow-verification")
	verificationStarted := filepath.Join(tmp, "verification-started")
	releaseVerification := filepath.Join(tmp, "release-verification")
	issue.Tests[0].Command = "/bin/sh"
	issue.Tests[0].Args = []string{"-c", "touch \"$2\" && while ! test -f \"$3\"; do sleep 0.1; done; test -f \"$1\"",
		"bundle-verification", verificationPermit, verificationStarted, releaseVerification}
	services := filepath.Join(tmp, "services")
	mocks := filepath.Join(tmp, "bin")
	hostState := filepath.Join(config, "nimotehost")
	for _, path := range []string{services, mocks, hostState} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("NIMOTE_FIXTURE_SERVICES", services)
	t.Setenv("PATH", mocks+":"+os.Getenv("PATH"))
	testManager := mustRead(t, filepath.Join("testdata", "service_manager.py"))
	for _, name := range []string{"systemctl", "launchctl"} {
		if err := os.WriteFile(filepath.Join(mocks, name), testManager, 0700); err != nil {
			t.Fatal(err)
		}
	}
	nativeLaunchd := runtime.GOOS == "darwin" && os.Getenv("NIMOTE_TEST_NATIVE_LAUNCHD") == "1"
	launchdTarget := func(name string) string {
		return fmt.Sprintf("gui/%d/com.nimote.acceptance.%s.%s", os.Getuid(), filepath.Base(filepath.Dir(tmp)), name)
	}
	t.Cleanup(func() {
		for _, name := range []string{"host", "connect"} {
			if nativeLaunchd {
				label := launchdTarget(name)
				_ = exec.Command("/bin/launchctl", "bootout", label).Run()
			}
			if data, err := os.ReadFile(filepath.Join(services, name+".pid")); err == nil {
				pid, _ := strconv.Atoi(string(data))
				if pid > 1 {
					_ = syscall.Kill(pid, syscall.SIGTERM)
				}
			}
			if t.Failed() {
				data, _ := os.ReadFile(filepath.Join(services, name+".log"))
				t.Logf("%s fixture service log: %s", name, data)
			}
		}
	})
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	configPath := filepath.Join(hostState, "config.json")
	if err := os.WriteFile(configPath, []byte(fmt.Sprintf(`{"port":%d,"log_level":"warn"}`, port)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostState, "tools.json"), []byte(`{"disable_shell":true}`), 0600); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(home, ".local/share/nimotehost/nimotehost")
	connect := filepath.Join(home, ".local/bin/nimote-connect")
	connectCommand := filepath.Join(home, ".local/bin/nimoteconn")
	guiPath := "nimoteconn-gui"
	launcher := filepath.Join(home, ".local/bin/nimoteconn-gui")
	if runtime.GOOS == "darwin" {
		guiPath = "NimoteConn.app"
		launcher = filepath.Join(home, "Applications", guiPath)
	}
	guiTarget := filepath.Join(filepath.Dir(target), guiPath)
	_, guiErr := os.Stat(filepath.Join(bundle, "host", guiPath))
	hasDesktop := guiErr == nil
	legacyLauncher := filepath.Join(home, "Applications", "NimoteConnect.app")
	legacyTarget := filepath.Join(filepath.Dir(target), "NimoteHost.app")
	install := filepath.Join(bundle, "install.sh")
	installed := func(path string, args ...string) []byte {
		t.Helper()
		data, err := fixtureCommand(t, path, nil, args...)
		if err != nil {
			t.Fatalf("%s %v: %v: %s", path, args, err, data)
		}
		return data
	}
	rpc := func(binary, method, path string, body, response any) {
		t.Helper()
		payload, err := json.Marshal(map[string]any{"method": method, "path": path, "body": body})
		if err != nil {
			t.Fatal(err)
		}
		data, err := fixtureCommand(t, binary, payload, "rpc")
		if err != nil {
			t.Fatalf("%s %s: %v: %s", method, path, err, data)
		}
		if response != nil {
			if err := json.Unmarshal(data, response); err != nil {
				t.Fatalf("%s: %v: %s", path, err, data)
			}
		}
	}
	var task GitHubTask
	installed(oldHost, "setup")
	rpc(target, "POST", "/v1/github-tasks", issue, &task)
	path := "/v1/github-tasks/" + task.ID
	for until := time.Now().Add(25 * time.Second); time.Now().Before(until); {
		if _, err := os.Stat(verificationStarted); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if _, err := os.Stat(verificationStarted); err != nil {
		t.Fatalf("legacy Issue verification did not start: %v", err)
	}
	data, err := fixtureCommand(t, community, nil, "setup")
	if err == nil || !(bytes.Contains(data, []byte("active GitHub workflows")) ||
		bytes.Contains(data, []byte("Host RPC 409")) && bytes.Contains(data, []byte("Host has active tasks"))) {
		t.Fatalf("Community upgrade did not protect the running legacy workflow: %v: %s", err, data)
	}
	rpc(target, "GET", path, nil, &task)
	if !task.Running {
		t.Fatalf("legacy workflow stopped during rejected upgrade: %+v", task)
	}
	if err := os.WriteFile(releaseVerification, nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitTask := func(binary, phase string) {
		t.Helper()
		for until := time.Now().Add(25 * time.Second); time.Now().Before(until); {
			rpc(binary, "GET", path, nil, &task)
			if !task.Running && task.Phase == phase {
				return
			}
			if !task.Running && task.Error != "" {
				t.Fatal(task)
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("task did not reach %s: %+v", phase, task)
	}
	waitTask(target, "verification_failed")
	workspace, id := task.Workspace, task.SessionID
	workFile := filepath.Join(workspace, "file.txt")
	issueRecord := filepath.Join(hostState, "sessions", "github-tasks", task.ID+".json")
	oldRecord := mustRead(t, issueRecord)
	oldWork := mustRead(t, workFile)
	defaultBinding := filepath.Join(config, "nimote-connect", "device-binding.json")
	type session struct {
		ID, State string
		Finished  *time.Time
	}
	var terminal session
	rpc(target, "POST", "/v1/sessions", map[string]any{"kind": "terminal", "command": "/bin/sh", "directory": repo, "request_id": "terminal-old-host"}, &terminal)
	terminalPath := "/v1/sessions/" + terminal.ID
	if data, err := fixtureCommand(t, install, nil); err == nil || !bytes.Contains(data, []byte("active tasks")) {
		t.Fatalf("expected active-task protection: %v: %s", err, data)
	}
	if _, err := os.Stat(defaultBinding); loginStarts.Load() != 0 || !os.IsNotExist(err) {
		t.Fatalf("active-task preflight started pairing: requests=%d, binding stat=%v", loginStarts.Load(), err)
	}
	rpc(target, "GET", terminalPath, nil, &terminal)
	if terminal.State != "running" {
		t.Fatal(terminal)
	}
	stopSession := func(path string) {
		t.Helper()
		rpc(target, "POST", path+"/cancel", nil, nil)
		for until := time.Now().Add(10 * time.Second); time.Now().Before(until); {
			var current session
			rpc(target, "GET", path, nil, &current)
			if current.Finished != nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("session did not stop: %s", path)
	}
	stopSession(terminalPath)
	stopSession("/v1/sessions/" + id)
	installed(filepath.Join(bundle, "nimote-connect"), "login")
	bindingBefore := mustRead(t, defaultBinding)
	installed(oldHost, "deploy", "stop")
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, community, "start")
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = cmd.Wait() })
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until); {
		if _, err := fixtureCommand(t, community, nil, "status"); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	readCaps := func(binary string, enabled bool) {
		t.Helper()
		var caps struct {
			Features map[string]bool
			Protocol int
		}
		rpc(binary, "GET", "/v1/capabilities", nil, &caps)
		if caps.Protocol != 1 || caps.Features["github_issue_tasks_v1"] != enabled || caps.Features["github_issue_dispatch_v1"] != enabled || !caps.Features["task_verification_v1"] || caps.Features["public_transport"] {
			t.Fatal(caps)
		}
	}
	readCaps(community, false)
	if data, err := fixtureCommand(t, community, []byte(`{"method":"GET","path":"/v1/github-tasks"}`), "rpc"); err == nil || !bytes.Contains(data, []byte("404")) {
		t.Fatalf("Community route: %v: %s", err, data)
	}
	installed(community, "stop")
	_ = cmd.Wait()
	cancel()
	if !bytes.Equal(oldRecord, mustRead(t, issueRecord)) || !bytes.Equal(oldWork, mustRead(t, workFile)) {
		t.Fatal("Community changed Issue/worktree state")
	}
	installed(oldHost, "deploy", "start")
	if hasDesktop && runtime.GOOS == "darwin" {
		if err := os.MkdirAll(filepath.Dir(legacyLauncher), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(legacyTarget, legacyLauncher); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(services, "fail-host-once"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	failedInstall, err := fixtureCommand(t, install, nil, "--skip-login")
	if err == nil || !bytes.Contains(failedInstall, []byte("restored")) {
		t.Fatalf("expected rollback: %v: %s", err, failedInstall)
	}
	if got := installed(target, "version"); !bytes.Contains(got, []byte("2.4.1")) {
		t.Fatalf("old Host version not restored: %s\ninstaller output: %s", got, failedInstall)
	}
	if hasDesktop && runtime.GOOS == "darwin" {
		if got, err := os.Readlink(legacyLauncher); err != nil || got != legacyTarget {
			t.Fatalf("rollback lost legacy launcher: %q, %v", got, err)
		}
		if _, err := os.Lstat(launcher); !os.IsNotExist(err) {
			t.Fatalf("failed installation left a new launcher: %v", err)
		}
	}
	waitTask(target, "verification_failed")
	installed(install, "--skip-login")
	installed(install, "--skip-login")
	if got := installed(connectCommand, "help"); !bytes.HasPrefix(got, []byte("Usage: nimoteconn <command>")) {
		t.Fatalf("incorrect installed CLI help: %s", got)
	}
	readCaps(target, true)
	client := hostclient.Client{Transport: hostclient.CommandTransport(target, "rpc-stream")}
	if caps, err := client.Capabilities(context.Background()); err != nil || !caps.Features["github_issue_tasks_v1"] {
		t.Fatal(caps, err)
	}
	if os.Getenv("NIMOTE_TEST_OPENSSH") == "1" {
		checkBundleOpenSSH(t, home, target)
	}
	checkBundleMCP(t, target)
	if hasDesktop {
		if got, err := os.Readlink(launcher); err != nil || got != guiTarget {
			t.Fatalf("incorrect NimoteConn launcher: %q, %v", got, err)
		}
		if _, err := os.Stat(launcher); err != nil {
			t.Fatalf("NimoteConn launcher does not resolve: %v", err)
		}
		if _, err := os.Lstat(legacyLauncher); !os.IsNotExist(err) {
			t.Fatalf("old launcher survived upgrade: %v", err)
		}
	}
	if os.Getenv("NIMOTE_TEST_DESKTOP") == "1" {
		gui := guiTarget
		if runtime.GOOS == "darwin" {
			gui = filepath.Join(guiTarget, "Contents", "MacOS", "NimoteConn")
		}
		checkBundleDesktop(t, gui)
	}
	rpc(target, "POST", "/v1/extensions", map[string]string{"protocol": "1.0", "operation": "plugins.list"}, nil)
	if plugin := os.Getenv("NIMOTE_TEST_HCP_BUNDLE"); plugin != "" {
		checkBundleHCP(t, client, plugin)
	}
	if !bytes.Equal(mustRead(t, filepath.Join(filepath.Dir(target), "BUILD.json")), mustRead(t, filepath.Join(bundle, "host", "BUILD.json"))) {
		t.Fatal("installed Host build manifest differs from the commercial bundle")
	}
	if data, err := fixtureCommand(t, community, nil, "setup"); err == nil || !bytes.Contains(data, []byte("Nimote Connect manages this Host")) {
		t.Fatalf("Community setup did not protect the Connect installation: %v: %s", err, data)
	}
	if data, err := fixtureCommand(t, community, nil, "deploy", "uninstall"); err == nil || !bytes.Contains(data, []byte("Nimote Connect manages this Host")) {
		t.Fatalf("Community uninstall did not protect the Connect installation: %v: %s", err, data)
	}
	readCaps(target, true)
	if _, err := fixtureCommand(t, filepath.Join(bundle, "host", "nimotehost"), nil, "deploy", "upgrade"); err == nil {
		t.Fatal("commercial Host consulted Community channel")
	}
	waitTask(target, "verification_failed")
	if task.Workspace != workspace || task.SessionID != id {
		t.Fatal(task)
	}
	if err := os.WriteFile(verificationPermit, nil, 0600); err != nil {
		t.Fatal(err)
	}
	rpc(target, "POST", path+"/verify", map[string]string{"request_id": "bundle-reverify"}, nil)
	waitTask(target, "ready_for_pr")
	var duplicate GitHubTask
	rpc(target, "POST", "/v1/github-tasks", issue, &duplicate)
	if duplicate.ID != task.ID {
		t.Fatal(duplicate)
	}
	for range 2 {
		rpc(target, "POST", path+"/publish", map[string]string{"request_id": "bundle-publish"}, nil)
	}
	waitTask(target, "review")
	if task.PRNumber != 9 || task.CommitSHA == "" || task.Workspace != workspace {
		t.Fatal(task)
	}
	rpc(target, "POST", path+"/refresh_pr", map[string]string{"request_id": "bundle-refresh"}, nil)
	waitTask(target, "review")
	var evidence struct {
		Status          string
		Stale           bool
		PublishedCommit string `json:"published_commit"`
		DiffSHA         string `json:"diff_sha"`
	}
	var diff struct{ Diff string }
	rpc(target, "GET", "/v1/sessions/"+id+"/verification", nil, &evidence)
	rpc(target, "GET", "/v1/sessions/"+id+"/verification-diff", nil, &diff)
	if evidence.Status != "passed" || evidence.Stale || evidence.PublishedCommit != task.CommitSHA ||
		!strings.Contains(diff.Diff, "+after fixture implementation") ||
		evidence.DiffSHA != fmt.Sprintf("%x", sha256.Sum256([]byte(diff.Diff))) {
		t.Fatalf("verification evidence not bound to the published commit and diff: %+v", evidence)
	}
	checkBundleDeviceScope(t, target, path, id, terminal.ID)
	var retained struct {
		ExecutionPolicy string `json:"execution_policy"`
	}
	rpc(target, "GET", "/v1/sessions/"+id, nil, &retained)
	if retained.ExecutionPolicy != "smart" {
		t.Fatal(retained)
	}
	// Exercise a terminal over independent command processes, then stop Host
	// with another live session and confirm its durable interruption marker.
	terminalSpec := map[string]any{"kind": "terminal", "command": "/bin/sh", "args": []string{"-c", "stty -echo; read message; stty size; printf 'bundle-output=%s\n' \"$message\"; sleep 60"}, "directory": repo, "request_id": "commercial-terminal"}
	var live, replay struct{ ID, State string }
	rpc(target, "POST", "/v1/sessions", terminalSpec, &live)
	rpc(target, "POST", "/v1/sessions", terminalSpec, &replay)
	if live.ID == "" || live.ID != replay.ID {
		t.Fatal(live, replay)
	}
	livePath := "/v1/sessions/" + live.ID
	rpc(target, "POST", livePath+"/resize", map[string]int{"rows": 41, "cols": 101}, nil)
	input := map[string]any{"data": []byte("marker\n"), "request_id": "commercial-terminal-input"}
	for range 2 {
		rpc(target, "POST", livePath+"/input", input, nil)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		var output struct {
			Data []byte
			Next int64 `json:"next_offset"`
		}
		rpc(target, "GET", livePath+"/output?offset=0&wait_ms=300", nil, &output)
		if bytes.Contains(output.Data, []byte("bundle-output=marker")) && bytes.Contains(output.Data, []byte("41 101")) {
			var after struct{ Data []byte }
			rpc(target, "GET", fmt.Sprintf("%s/output?offset=%d", livePath, output.Next), nil, &after)
			if len(after.Data) != 0 {
				t.Fatal(string(after.Data))
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("terminal replay: %q", output.Data)
		}
	}
	rpc(target, "POST", livePath+"/cancel", nil, nil)

	var cursor struct{ Cursor uint64 }
	rpc(target, "GET", "/v1/events?after=0", nil, &cursor)
	var job struct{ ID, State string }
	rpc(target, "POST", "/v1/sessions", map[string]any{"kind": "task", "command": "/bin/sleep", "args": []string{"60"}, "directory": repo, "request_id": "commercial-restart"}, &job)
	installed(target, "stop")
	// The listener can stop before shutdown finishes persisting interrupted work.
	lock, err := os.OpenFile(filepath.Join(hostState, "host.lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	lockDeadline := time.Now().Add(15 * time.Second)
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(lockDeadline) {
			_ = lock.Close()
			t.Fatalf("wait for Host state lock after stop: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	installed(filepath.Join(bundle, "host", "nimotehost"), "deploy", "start")
	rpc(target, "GET", "/v1/sessions/"+job.ID, nil, &job)
	if job.State != "interrupted" {
		t.Fatal(job)
	}
	var events struct {
		Events []struct {
			SessionID string `json:"session_id"`
			State     string
		}
	}
	rpc(target, "GET", fmt.Sprintf("/v1/events?after=%d", cursor.Cursor), nil, &events)
	found := false
	for _, event := range events.Events {
		if event.SessionID == job.ID && event.State == "interrupted" {
			found = true
		}
	}
	if !found {
		t.Fatalf("interrupted event missing: %+v", events)
	}
	if nativeLaunchd {
		for _, name := range []string{"host", "connect"} {
			label := launchdTarget(name)
			if out := installed("/bin/launchctl", "print", label); !bytes.Contains(out, []byte("state = running")) {
				t.Fatalf("launchd did not report a running job for %s", name)
			}
		}
	}
	if got := installed(connect, "status"); !bytes.Contains(got, []byte("Status: Running")) {
		t.Fatal(string(got))
	}
	if loginStarts.Load() != 1 || publicCalls.Load() != 0 {
		t.Fatal(loginStarts.Load(), publicCalls.Load())
	}
	installed(install, "--uninstall")
	installed(install, "--uninstall")
	if _, err := os.Lstat(connectCommand); !os.IsNotExist(err) {
		t.Fatalf("nimoteconn CLI launcher survived uninstall: %v", err)
	}
	if hasDesktop {
		if _, err := os.Lstat(launcher); !os.IsNotExist(err) {
			t.Fatalf("NimoteConn launcher survived uninstall: %v", err)
		}
	}
	if nativeLaunchd {
		for _, name := range []string{"host", "connect"} {
			label := launchdTarget(name)
			if _, err := fixtureCommand(t, "/bin/launchctl", nil, "print", label); err == nil {
				t.Fatalf("launchd job %s remained after uninstall", name)
			}
		}
	}
	for _, file := range []string{target, connect} {
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Fatal(file, err)
		}
	}
	if !bytes.Equal(bindingBefore, mustRead(t, defaultBinding)) || !bytes.Equal(oldWork, mustRead(t, workFile)) {
		t.Fatal("uninstall changed binding or worktree")
	}
	_ = mustRead(t, issueRecord)

	freshHome := filepath.Join(tmp, "fresh home")
	freshConfig := filepath.Join(freshHome, ".config")
	if runtime.GOOS == "darwin" {
		freshConfig = filepath.Join(freshHome, "Library", "Application Support")
	}
	t.Setenv("HOME", freshHome)
	t.Setenv("XDG_CONFIG_HOME", freshConfig)
	freshState := filepath.Join(freshConfig, "nimotehost")
	if err := os.MkdirAll(freshState, 0700); err != nil {
		t.Fatal(err)
	}
	// Use the reserved fixture port so we can leave the user's normal Host alone.
	if err := os.WriteFile(filepath.Join(freshState, "config.json"), mustRead(t, configPath), 0600); err != nil {
		t.Fatal(err)
	}
	installed(community, "setup")
	freshHost := filepath.Join(freshHome, ".local/share/nimotehost/nimotehost")
	readCaps(freshHost, false)
	type hostStatus struct {
		HostID     string `json:"host_id"`
		InstanceID string `json:"instance_id"`
	}
	var beforeUpgrade hostStatus
	rpc(freshHost, "GET", "/v1/status", nil, &beforeUpgrade)
	var communityTerminal session
	rpc(freshHost, "POST", "/v1/sessions", map[string]any{"kind": "terminal", "command": "/bin/sh", "directory": repo, "request_id": "terminal-community-host"}, &communityTerminal)
	communityTerminalPath := "/v1/sessions/" + communityTerminal.ID
	if data, err := fixtureCommand(t, install, nil); err == nil || !bytes.Contains(data, []byte("active tasks")) {
		t.Fatalf("expected Community preflight to reject active work: %v: %s", err, data)
	}
	if loginStarts.Load() != 1 {
		t.Fatal("the rejected Community upgrade started pairing")
	}
	readCaps(freshHost, false)
	rpc(freshHost, "GET", communityTerminalPath, nil, &communityTerminal)
	if communityTerminal.State != "running" {
		t.Fatalf("preflight interrupted the Community terminal: %+v", communityTerminal)
	}
	rpc(freshHost, "POST", communityTerminalPath+"/cancel", nil, nil)
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		rpc(freshHost, "GET", communityTerminalPath, nil, &communityTerminal)
		if communityTerminal.Finished != nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if communityTerminal.Finished == nil {
		t.Fatal("Community terminal did not finish")
	}
	var installArgs []string
	if !hasDesktop {
		installArgs = []string{"--defer-login"}
	}
	if output := installed(install, installArgs...); !bytes.Contains(output, []byte("to Nimote Connect")) {
		t.Fatalf("installer did not identify the existing Host: %s", output)
	}
	freshConnect := filepath.Join(freshHome, ".local", "bin", "nimoteconn")
	if loginStarts.Load() != 1 || publicCalls.Load() != 0 {
		t.Fatalf("installation contacted the cloud before binding: login=%d remote=%d", loginStarts.Load(), publicCalls.Load())
	}
	if output := installed(freshConnect, "status"); !bytes.Contains(output, []byte("Status: Running")) {
		t.Fatalf("unbound Connect did not stabilize: %s", output)
	}
	if output := installed(freshConnect, "remote-access", "status"); !bytes.Contains(output, []byte("Remote access is off.")) {
		t.Fatalf("unbound Connect did not keep internet access off: %s", output)
	}
	readCaps(freshHost, true)
	sshHost := filepath.Join(freshHome, ".local/bin/nimotehost")
	readCaps(sshHost, true)
	var afterUpgrade hostStatus
	rpc(sshHost, "GET", "/v1/status", nil, &afterUpgrade)
	if beforeUpgrade.HostID == "" || afterUpgrade.HostID != beforeUpgrade.HostID ||
		afterUpgrade.InstanceID == "" || afterUpgrade.InstanceID == beforeUpgrade.InstanceID {
		t.Fatalf("Host identity or service transition was not preserved: %+v -> %+v", beforeUpgrade, afterUpgrade)
	}
	var retainedTerminal session
	rpc(sshHost, "GET", communityTerminalPath, nil, &retainedTerminal)
	if retainedTerminal.ID != communityTerminal.ID || retainedTerminal.State != communityTerminal.State || retainedTerminal.Finished == nil {
		t.Fatalf("Community terminal history not retained: %+v", retainedTerminal)
	}
	if os.Getenv("NIMOTE_TEST_OPENSSH") == "1" {
		checkBundleOpenSSH(t, freshHome, sshHost)
	}
	installed(freshConnect, "login")
	installed(freshConnect, "restart")
	installed(freshConnect, "wait-ready")
	if loginStarts.Load() != 2 || publicCalls.Load() != 0 {
		t.Fatal(loginStarts.Load(), publicCalls.Load())
	}
	installed(install, "--uninstall")
	installed(community, "setup")
	installed(community, "deploy", "uninstall")
	if _, err := os.Stat(freshHost); !os.IsNotExist(err) {
		t.Fatalf("Community executable remained after uninstall: %v", err)
	}
}

func fixtureCommand(t *testing.T, binary string, stdin []byte, args ...string) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Stdin = strings.NewReader(string(stdin))
	return cmd.CombinedOutput()
}

func checkBundleMCP(t *testing.T, binary string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "mcp")
	cmd.Env = append(os.Environ(), "NIMOTEHOST_MCP_WRITE=")
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = input.Close(); _ = cmd.Wait() }()
	decoder := json.NewDecoder(bufio.NewReader(out))
	send := func(frame string, response bool) json.RawMessage {
		t.Helper()
		if _, err := fmt.Fprintln(input, frame); err != nil {
			t.Fatal(err)
		}
		if !response {
			return nil
		}
		var reply map[string]json.RawMessage
		if err := decoder.Decode(&reply); err != nil || reply["error"] != nil {
			t.Fatal(reply, err)
		}
		return reply["result"]
	}
	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"bundle-test","version":"1"}}}`, true)
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`, false)
	tools := send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, true)
	if !bytes.Contains(tools, []byte("host_capabilities")) || bytes.Contains(tools, []byte("host_start")) {
		t.Fatal(string(tools))
	}
	result := send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"host_capabilities","arguments":{}}}`, true)
	if !bytes.Contains(result, []byte("github_issue_tasks_v1")) {
		t.Fatal(string(result))
	}
}

func checkBundleOpenSSH(t *testing.T, home, binary string) {
	t.Helper()
	temp := t.TempDir()
	sshd, err := exec.LookPath("sshd")
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"host", "client"} {
		if output, err := fixtureCommand(t, "ssh-keygen", nil, "-q", "-t", "ed25519", "-N", "", "-f", filepath.Join(temp, kind)); err != nil {
			t.Fatalf("ssh-keygen: %v: %s", err, output)
		}
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'" }
	sshConfig := fmt.Sprintf("Port %d\nListenAddress 127.0.0.1\nHostKey %s\nPidFile %s\nAuthorizedKeysFile %s\nPasswordAuthentication no\nKbdInteractiveAuthentication no\nUsePAM no\nStrictModes no\n", port, filepath.Join(temp, "host"), filepath.Join(temp, "pid"), filepath.Join(temp, "client.pub"))
	config := filepath.Join(temp, "sshd_config")
	if err := os.WriteFile(config, []byte(sshConfig), 0600); err != nil {
		t.Fatal(err)
	}
	known := filepath.Join(temp, "known_hosts")
	if err := os.WriteFile(known, fmt.Appendf(nil, "[127.0.0.1]:%d %s", port, mustRead(t, filepath.Join(temp, "host.pub"))), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	daemon := exec.CommandContext(ctx, sshd, "-D", "-e", "-f", config)
	var logs bytes.Buffer
	daemon.Stderr = &logs
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		_ = daemon.Wait()
		if t.Failed() {
			t.Log(logs.String())
		}
	}()
	args := []string{"-F", "/dev/null", "-p", strconv.Itoa(port), "-i", filepath.Join(temp, "client"), "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes", "-o", "StrictHostKeyChecking=yes", "-o", "UserKnownHostsFile=" + known, "127.0.0.1", "env HOME=" + quote(home) + " XDG_CONFIG_HOME=" + quote(os.Getenv("XDG_CONFIG_HOME")) + " " + quote(binary) + " rpc-stream"}
	c := hostclient.Client{Transport: hostclient.CommandTransport("ssh", args...)}
	for i := 0; i < 20; i++ {
		caps, err := c.Capabilities(ctx)
		if err == nil && caps.Features["github_issue_tasks_v1"] {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("OpenSSH connection did not negotiate commercial Host capabilities")
}

func checkBundleDesktop(t *testing.T, binary string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != context.DeadlineExceeded {
		t.Fatalf("desktop exited before showing a window: %v: %s", err, out)
	}
}

func checkBundleDeviceScope(t *testing.T, binary, path, sessionID, unrelated string) {
	t.Helper()
	t.Setenv("SSH_ORIGINAL_COMMAND", "nimotehost rpc")
	makeDevice := func(scope string) string {
		t.Helper()
		data, err := fixtureCommand(t, binary, nil, "devices", "add-scoped", "Bundle fixture", "session_observer", scope)
		var device struct{ ID string }
		if err != nil || json.Unmarshal(data, &device) != nil || device.ID == "" {
			t.Fatalf("device creation failed: %v", err)
		}
		return device.ID
	}
	allowed := makeDevice(sessionID)
	denied := makeDevice(unrelated)
	request := func(device, method, route, expected string) {
		t.Helper()
		input, _ := json.Marshal(map[string]string{"method": method, "path": route})
		output, err := fixtureCommand(t, binary, input, "device-bridge", device)
		if expected == "" {
			if err != nil || !json.Valid(output) {
				t.Fatalf("scoped read: %v: %s", err, output)
			}
		} else if err == nil || !strings.Contains(string(output), expected) {
			t.Fatalf("device access %s: %v: %s", expected, err, output)
		}
	}
	request(allowed, "GET", path, "")
	request(denied, "GET", path, "403")
	request(allowed, "POST", path+"/publish", "403")
	if output, err := fixtureCommand(t, binary, nil, "devices", "revoke", allowed); err != nil {
		t.Fatalf("revoke: %v: %s", err, output)
	}
	request(allowed, "GET", path, "device authorization revoked")
}

func checkBundleHCP(t *testing.T, client hostclient.Client, source string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	call := func(operation string, fields map[string]any, result any) {
		t.Helper()
		req := map[string]any{"protocol": "1.0", "operation": operation}
		for key, value := range fields {
			req[key] = value
		}
		var envelope struct{ Result json.RawMessage }
		if err := client.Do(ctx, "POST", "/v1/extensions", req, &envelope); err != nil {
			t.Fatalf("HCP %s: %v", operation, err)
		}
		if result != nil {
			if err := json.Unmarshal(envelope.Result, result); err != nil {
				t.Fatalf("HCP %s: invalid result: %v", operation, err)
			}
		}
	}
	sum := sha256.Sum256(mustRead(t, filepath.Join(source, "manifest.json")))
	call("plugins.install", map[string]any{"source": source, "sha256": fmt.Sprintf("%x", sum), "confirmed": true}, nil)
	call("plugins.enable", map[string]any{"id": "system-monitor", "grants": []string{"process.same-user"}, "confirmed": true}, nil)
	capability := "system-monitor/snapshot"
	for {
		var entry struct{ State string }
		call("capabilities.get", map[string]any{"id": capability}, &entry)
		if entry.State == "ready" {
			break
		}
		if ctx.Err() != nil {
			t.Fatalf("HCP capability did not become ready: %s", entry.State)
		}
		time.Sleep(100 * time.Millisecond)
	}
	var subscription struct{ Epoch string }
	call("capabilities.subscribe", nil, &subscription)
	if subscription.Epoch == "" {
		t.Fatal("HCP subscription epoch missing")
	}
	var invocation, duplicate struct{ ID string }
	request := map[string]any{"id": capability, "input": map[string]any{"mode": "demo", "limit": 4},
		"epoch": subscription.Epoch, "request_id": fmt.Sprintf("%x", sum), "confirmed": true}
	call("capabilities.invoke", request, &invocation)
	call("capabilities.invoke", request, &duplicate)
	if invocation.ID == "" || duplicate.ID != invocation.ID {
		t.Fatal("HCP retry created a different invocation")
	}
	for {
		var result struct {
			State  string
			Result struct{ Mode string }
		}
		call("capabilities.result", map[string]any{"id": invocation.ID}, &result)
		if result.State == "succeeded" {
			if result.Result.Mode != "demo" {
				t.Fatal("HCP response did not contain the demo snapshot")
			}
			break
		}
		if result.State == "failed" || result.State == "canceled" || ctx.Err() != nil {
			t.Fatalf("HCP invocation failed: %s", result.State)
		}
		time.Sleep(100 * time.Millisecond)
	}
	call("plugins.disable", map[string]any{"id": "system-monitor"}, nil)
	call("plugins.uninstall", map[string]any{"id": "system-monitor", "confirmed": true}, nil)
}
