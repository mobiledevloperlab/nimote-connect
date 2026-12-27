package poc

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
)

// TestManualPublicOpenSSH exercises a real OpenSSH process through Tailcat's
// public bootstrap path. It is opt-in because CI has neither an SSH identity
// nor permission to configure a system SSH service.
func TestManualPublicOpenSSH(t *testing.T) {
	target := os.Getenv("NIMOTE_POC_OPENSSH_TARGET")
	user := os.Getenv("NIMOTE_POC_OPENSSH_USER")
	identity := os.Getenv("NIMOTE_POC_OPENSSH_IDENTITY")
	if target == "" || user == "" || identity == "" {
		t.Skip("set NIMOTE_POC_OPENSSH_TARGET, NIMOTE_POC_OPENSSH_USER, and NIMOTE_POC_OPENSSH_IDENTITY")
	}
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		t.Fatalf("invalid OpenSSH target: %v", err)
	}
	ip := net.ParseIP(host)
	if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		t.Fatalf("OpenSSH target must be loopback, got %q", host)
	}

	server, err := startServer(target, sshPort, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	client := tailcat.NewClient(tailcat.ConnBlob(server.Address()))
	client.Logf = discardLogf
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := pingUntilReady(ctx, client); err != nil {
		_ = client.Close()
		t.Fatalf("Tailcat handshake: %v", err)
	}

	forwarder, err := startForwarder(ctx, client, sshPort)
	if err != nil {
		_ = client.Close()
		t.Fatal(err)
	}
	defer forwarder.Close()

	_, localPort, err := net.SplitHostPort(forwarder.Address())
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(ctx, "ssh",
		"-i", identity,
		"-o", "BatchMode=yes",
		"-o", "IdentitiesOnly=yes",
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null",
		"-p", localPort,
		fmt.Sprintf("%s@127.0.0.1", user),
		"true",
	)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("OpenSSH through Tailcat: %v: %s", err, output)
	}

	pathCtx, pathCancel := context.WithTimeout(ctx, 10*time.Second)
	result, err := client.DiscoPing(pathCtx)
	pathCancel()
	if err != nil {
		t.Fatalf("route probe: %v", err)
	}
	if result.Endpoint != "" {
		t.Log("authenticated OpenSSH: PASS; route: Direct/P2P")
	} else {
		t.Logf("authenticated OpenSSH: PASS; route: DERP (%s)", result.DERPRegionCode)
	}
}
