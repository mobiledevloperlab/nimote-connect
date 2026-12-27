package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/thirdparty/tailcat"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
	"tailscale.com/wgengine/filter"
)

// This adapter points the fixture at a disposable loopback sshd. The daemon
// scheduler, WireGuard engine and external mobile/desktop client run normally.
type profileRelay struct{ *tailcat.Server }

func (s profileRelay) Address() string               { return string(s.ConnBlob()) }
func (s profileRelay) AllowClient(k key.NodePublic)  { s.AddAllowedClient(k) }
func (s profileRelay) RemoveClient(k key.NodePublic) { s.RemoveAllowedClient(k) }

func TestProfileRunningDaemon(t *testing.T) {
	helper, ready := os.Getenv("NIMOTE_PROFILE_HELPER"), os.Getenv("NIMOTE_PROFILE_READY")
	if helper == "" || ready == "" {
		t.Skip("requires the disposable connect_ha_profile SSH fixture")
	}
	port, err := strconv.ParseUint(os.Getenv("NIMOTE_PROFILE_SSH_PORT"), 10, 16)
	if err != nil || port == 0 {
		t.Fatal("invalid disposable sshd port")
	}
	identity := key.NewNode()
	dm, stopPrimary := relayFailureFixture(t, false)
	first := dm.Regions[1001]
	s := profileRelay{&tailcat.Server{Region: first, AllowedClients: []key.NodePublic{identity.Public()}, ServedTCPPorts: []filter.PortRange{{First: uint16(port), Last: uint16(port)}}, Logf: func(string, ...any) {}}}
	s.OnTCP = func(p uint16) func(net.Conn) {
		if uint64(p) != port {
			return nil
		}
		return func(c net.Conn) {
			upstream, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))), time.Second)
			if err != nil {
				c.Close()
				return
			}
			tailcat.ProxyConns(c, upstream)
		}
	}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.SetRelayMap(dm, first.RegionID)
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	initialCheck := time.Now()
	if err := s.CheckRelay(ctx); err != nil {
		t.Fatal(err)
	}
	service := &Service{config: Config{StateDir: t.TempDir(), StopTimeout: time.Second, HeartbeatInterval: time.Minute, RetryInitial: time.Second, RetryMaximum: time.Minute}}
	transport := &authorizedTransport{server: s, selection: &relaySelection{dm: dm, current: first, relayRTT: time.Since(initialCheck), measuredAt: time.Now(), load: func() (*tailcfg.DERPMap, error) { return dm, nil }}}
	reports := make(captureRegistration, 2)
	done := make(chan error, 1)
	go func() { done <- service.maintainControlPlane(ctx, reports, transport) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-reports:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cmd := exec.CommandContext(ctx, helper)
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		input.Close()
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}()
	secret, err := identity.MarshalText()
	if err != nil {
		t.Fatal(err)
	}
	if err = json.NewEncoder(input).Encode(map[string]any{"method": "startForward", "privateKey": string(secret), "leaseMillis": 75000, "remotePort": port, "connectionMetadata": s.Address()}); err != nil {
		t.Fatal(err)
	}
	var forward struct{ LocalPort int }
	if err = json.NewDecoder(output).Decode(&forward); err != nil || forward.LocalPort <= 0 {
		t.Fatal("authenticated forward did not start")
	}
	// Publish a complete ready file to the benchmark driver.
	temp := filepath.Join(filepath.Dir(ready), "daemon-port")
	if err := os.WriteFile(temp, []byte(strconv.Itoa(forward.LocalPort)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(temp, ready); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(ready)
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	switched := false
	for {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
		if _, err := os.Stat(ready); errors.Is(err, os.ErrNotExist) {
			peer := s.Status().Peer[identity.Public()]
			if !switched || peer == nil || peer.CurAddr != "" || peer.RxBytes == 0 || peer.TxBytes == 0 {
				t.Fatal("missing verified relayed traffic after failure")
			}
			return
		} else if err != nil {
			t.Fatal(err)
		}
		if switched {
			continue
		}
		if _, err := os.Stat(ready + ".switch"); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			t.Fatal(err)
		}
		stopPrimary()
		select {
		case update := <-reports:
			info, err := tailcat.ParseConnBlob(tailcat.ConnBlob(update))
			if err != nil || info.Region[0].RegionID == first.RegionID {
				t.Fatal("no independently confirmed replacement")
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if err := os.Rename(ready+".switch", ready+".switched"); err != nil {
			t.Fatal(err)
		}
		switched = true
	}
}
