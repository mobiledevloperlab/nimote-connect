package personaltailscale

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Detection struct {
	State    string   `json:"state"`
	IPs      []string `json:"ips,omitempty"`
	MagicDNS string   `json:"magicDns,omitempty"`
	Port     int      `json:"port,omitempty"`
	Listener string   `json:"listener,omitempty"`
}

type status struct {
	BackendState   string
	TailscaleIPs   []netip.Addr
	CurrentTailnet *struct{ MagicDNSEnabled bool }
	Self           *struct{ DNSName string }
}

func Detect(ctx context.Context, port int, selectedIP string) Detection {
	return detect(ctx, tailscaleCLI(), port, selectedIP)
}

func detect(ctx context.Context, executable string, port int, selectedIP string) Detection {
	if executable == "" {
		return Detection{State: "missing"}
	}
	cmd := exec.CommandContext(ctx, executable, "status", "--json", "--peers=false")
	cmd.Env = append(os.Environ(), "TAILSCALE_BE_CLI=1")
	output, _ := cmd.Output() // Some backend states return JSON with a nonzero status.
	result := parseStatus(output)
	if result.State != "ready" {
		return result
	}
	if selectedIP != "" {
		found := false
		for _, ip := range result.IPs {
			found = found || selectedIP == ip
		}
		if !found {
			return Detection{State: "unavailable"}
		}
		result.IPs = []string{selectedIP}
	}
	result.Port, result.Listener = detectSSH(ctx, result.IPs, port)
	return result
}

func parseStatus(output []byte) Detection {
	var data status
	if json.Unmarshal(output, &data) != nil {
		return Detection{State: "unavailable"}
	}
	switch data.BackendState {
	case "NeedsLogin", "NeedsMachineAuth":
		return Detection{State: "login"}
	case "Stopped":
		return Detection{State: "stopped"}
	case "Running":
	default:
		return Detection{State: "unavailable"}
	}
	result := Detection{State: "ready"}
	for _, ip := range data.TailscaleIPs {
		if tailIP(ip) {
			result.IPs = append(result.IPs, ip.String())
		}
	}
	if len(result.IPs) == 0 {
		return Detection{State: "unavailable"}
	}
	if data.Self != nil && data.CurrentTailnet != nil && data.CurrentTailnet.MagicDNSEnabled {
		name := strings.ToLower(strings.TrimSuffix(data.Self.DNSName, "."))
		if validDNS(name) {
			result.MagicDNS = name
		}
	}
	return result
}

func tailscaleCLI() string {
	if path, err := exec.LookPath("tailscale"); err == nil {
		return path
	}
	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		candidates = []string{"/usr/local/bin/tailscale", "/opt/homebrew/bin/tailscale", "/Applications/Tailscale.app/Contents/MacOS/Tailscale"}
	case "windows":
		for _, dir := range []string{os.Getenv("ProgramW6432"), os.Getenv("ProgramFiles")} {
			if dir != "" {
				candidates = append(candidates, filepath.Join(dir, "Tailscale", "tailscale.exe"))
			}
		}
	case "linux":
		candidates = []string{"/usr/bin/tailscale", "/usr/local/bin/tailscale"}
	}
	for _, path := range candidates {
		if _, err := exec.LookPath(path); err == nil {
			return path
		}
	}
	return ""
}

func detectSSH(ctx context.Context, ips []string, port int) (int, string) {
	listeners := listeningSockets(ctx)
	if port != 0 {
		return port, inspectPort(ctx, ips, listeners, port)
	}
	// The socket table can identify non-default ports when the OS exposes
	// the process. Otherwise, try OpenSSH's effective configuration and port 22.
	candidates := map[int]bool{22: true}
	for _, entry := range listeners {
		if entry.ssh {
			candidates[int(entry.addr.Port())] = true
		}
	}
	for _, p := range configuredSSHPorts(ctx) {
		candidates[p] = true
	}
	var ports []int
	for candidate := range candidates {
		ports = append(ports, candidate)
	}
	sort.Ints(ports)
	var reachable, loopback []int
	for _, candidate := range ports {
		switch inspectPort(ctx, ips, listeners, candidate) {
		case "listening":
			reachable = append(reachable, candidate)
		case "loopback":
			loopback = append(loopback, candidate)
		}
	}
	if len(reachable) == 1 {
		return reachable[0], "listening"
	}
	if len(reachable) == 0 && len(loopback) == 1 {
		return loopback[0], "loopback"
	}
	return 0, "confirm"
}

func configuredSSHPorts(ctx context.Context) []int {
	executable, err := exec.LookPath("sshd")
	if err != nil {
		path := "/usr/sbin/sshd"
		if runtime.GOOS == "windows" {
			path = filepath.Join(os.Getenv("SystemRoot"), "System32", "OpenSSH", "sshd.exe")
		}
		executable, err = exec.LookPath(path)
		if err != nil {
			return nil
		}
	}
	output, _ := exec.CommandContext(ctx, executable, "-T").Output()
	var ports []int
	for _, line := range strings.Split(string(output), "\n") {
		key, value, _ := strings.Cut(line, " ")
		if key == "listenaddress" {
			if address, err := netip.ParseAddrPort(strings.TrimSpace(value)); err == nil {
				ports = append(ports, int(address.Port()))
			}
		}
	}
	return ports
}

type socket struct {
	addr netip.AddrPort
	ssh  bool
}

func listeningSockets(ctx context.Context) []socket {
	switch runtime.GOOS {
	case "darwin":
		table, _ := exec.CommandContext(ctx, "/usr/sbin/netstat", "-an", "-p", "tcp").Output()
		processes, _ := exec.CommandContext(ctx, "/usr/sbin/lsof", "-nP", "-a", "-c", "sshd", "-iTCP", "-sTCP:LISTEN", "-Fn").Output()
		return parseSockets("darwin", string(table), string(processes))
	case "linux":
		table, _ := exec.CommandContext(ctx, "ss", "-H", "-ltnp").Output()
		if len(table) == 0 {
			table, _ = exec.CommandContext(ctx, "netstat", "-ltnp").Output()
		}
		return parseSockets("linux", string(table), "")
	case "windows":
		powershell := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		const command = `
$sshd = @(Get-Process -Name sshd -ErrorAction SilentlyContinue | ForEach-Object Id)
Get-NetTCPConnection -State Listen | ForEach-Object {
  '{0} {1} {2}' -f $_.LocalAddress, $_.LocalPort, ($sshd -contains $_.OwningProcess)
}`
		table, _ := exec.CommandContext(ctx, powershell, "-NoProfile", "-NonInteractive", "-Command", command).Output()
		return parseSockets("windows", string(table), "")
	}
	return nil
}

func parseSockets(platform, table, processes string) []socket {
	ssh := map[string]bool{}
	for _, line := range strings.Split(processes, "\n") {
		switch platform {
		case "darwin":
			if address, ok := strings.CutPrefix(strings.TrimSpace(line), "n"); ok {
				ssh[address] = true
			}
		}
	}
	var sockets []socket
	for _, line := range strings.Split(table, "\n") {
		fields := strings.Fields(line)
		var address string
		var isSSH bool
		switch {
		case platform == "darwin" && len(fields) >= 6 && fields[5] == "LISTEN":
			end := strings.LastIndex(fields[3], ".")
			if end < 0 {
				continue
			}
			address = net.JoinHostPort(fields[3][:end], fields[3][end+1:])
			isSSH = ssh[address] || ssh["*:"+fields[3][end+1:]]
		case platform == "linux" && len(fields) >= 5 && fields[0] == "LISTEN":
			address, isSSH = fields[3], strings.Contains(line, `"sshd"`) || strings.Contains(line, `"sshd-session"`)
		case platform == "linux" && len(fields) >= 7 && fields[5] == "LISTEN":
			address, isSSH = fields[3], strings.HasSuffix(fields[6], "/sshd")
		case platform == "windows" && len(fields) == 3:
			address, isSSH = net.JoinHostPort(fields[0], fields[1]), fields[2] == "True"
		default:
			continue
		}
		if strings.HasPrefix(address, "*:") {
			address = "[::]:" + strings.TrimPrefix(address, "*:")
		}
		if parsed, err := netip.ParseAddrPort(address); err == nil {
			sockets = append(sockets, socket{parsed, isSSH})
		}
	}
	return sockets
}

func inspectPort(ctx context.Context, ips []string, sockets []socket, port int) string {
	for _, ip := range ips {
		if sshBanner(ctx, ip, port) {
			return "listening"
		}
	}
	var loopback []socket
	for _, entry := range sockets {
		if int(entry.addr.Port()) != port {
			continue
		}
		if !entry.addr.Addr().Unmap().IsLoopback() {
			return "unverified"
		}
		loopback = append(loopback, entry)
	}
	for _, entry := range loopback {
		if entry.ssh || sshBanner(ctx, entry.addr.Addr().String(), port) {
			return "loopback"
		}
	}
	return "unverified"
}

func sshBanner(ctx context.Context, ip string, port int) bool {
	const timeout = 450 * time.Millisecond
	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip, strconv.Itoa(port)))
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	line, err := bufio.NewReaderSize(conn, 256).ReadSlice('\n')
	return err == nil && strings.HasPrefix(string(line), "SSH-")
}

func Verify(ctx context.Context, config Config) error {
	if err := config.Validate(); err != nil {
		return err
	}
	detection := Detect(ctx, config.Port, config.IP)
	for _, ip := range detection.IPs {
		if ip != config.IP {
			continue
		}
		if config.MagicDNS != "" && config.MagicDNS != detection.MagicDNS {
			return fmt.Errorf("Tailscale DNS name changed")
		}
		if detection.Listener == "loopback" {
			return fmt.Errorf("SSH listens on loopback only")
		}
		return nil
	}
	return fmt.Errorf("Tailscale address changed or is unavailable")
}
