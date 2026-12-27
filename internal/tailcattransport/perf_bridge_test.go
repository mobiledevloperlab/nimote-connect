package tailcattransport

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/thirdparty/tailcat"
	"tailscale.com/derp/derphttp"
	"tailscale.com/net/netmon"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
	"tailscale.com/types/nettype"
)

// Connect a disposable loopback sshd through the production desktop forward.
// The helper receives its temporary identity through a private pipe. The ready
// file contains only the local TCP port. Remove the file after benchmarking.
// Without a ready file, set NIMOTE_PROFILE_SSH_KEY and
// NIMOTE_PROFILE_KNOWN_HOSTS for the one-shot SSH login.
func TestLoopbackSSHProfileBridge(t *testing.T) {
	ready := os.Getenv("NIMOTE_PROFILE_READY")
	if os.Getenv("NIMOTE_PROFILE_HELPER") == "" {
		t.Skip("requires a disposable loopback SSH server and desktop helper")
	}
	value, err := strconv.ParseUint(os.Getenv("NIMOTE_PROFILE_SSH_PORT"), 10, 16)
	if err != nil || value == 0 {
		t.Fatal("invalid SSH fixture port")
	}
	dm, stopFirst := localRelayWithStop(t, nettype.Std{})
	region := dm.Regions[1]
	migrate := os.Getenv("NIMOTE_PROFILE_MIGRATE") == "1"
	if migrate {
		other := localVerifiedRelay(t).Regions[1]
		other.RegionID = 2
		other.RegionCode = "other"
		other.Nodes[0].RegionID = 2
		other.Nodes[0].Name = "other1"
		dm.Regions[2] = other
	}
	identity := key.NewNode()
	var udpRelay []netip.AddrPort
	peerMode := os.Getenv("NIMOTE_PROFILE_PEER_RELAY")
	if peerMode != "" {
		sock, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		udpRelay = []netip.AddrPort{sock.LocalAddr().(*net.UDPAddr).AddrPort()}
		sock.Close()
		if ip := os.Getenv("NIMOTE_PROFILE_UDP_IP"); ip != "" {
			addr, err := netip.ParseAddr(ip)
			if err != nil || !addr.Is4() || addr.IsUnspecified() || addr.IsMulticast() {
				t.Fatal("invalid device-test UDP address")
			}
			udpRelay[0] = netip.AddrPortFrom(addr, udpRelay[0].Port())
		}
	}
	hostKey := key.NewNode()
	var candidate *tailcat.RelayNode
	var worker *tailcat.RelayWorker
	var stopWorker context.CancelFunc
	if peerMode == "independent" {
		k := key.NewNode()
		candidate = &tailcat.RelayNode{Node: tailcat.NodePublic{NodePublic: k.Public()}, Disco: tailcat.DiscoPublicForNode(k), RegionID: 1}
		var err error
		worker, err = tailcat.NewRelayWorker(udpRelay, t.Logf)
		if err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithCancel(context.Background())
		stopWorker = stop
		signaling := derphttp.NewRegionClient(k, t.Logf, netmon.NewStatic(), func() *tailcfg.DERPRegion { return region })
		if err := signaling.Connect(ctx); err != nil {
			stop()
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			done <- worker.Serve(ctx, signaling, k, func(_ context.Context, peer key.NodePublic, host key.DiscoPublic) (time.Duration, error) {
				if peer == identity.Public() && host == tailcat.DiscoPublicForNode(hostKey).DiscoPublic {
					return 60 * time.Second, nil
				}
				return 0, nil
			})
		}()
		defer func() {
			stop()
			if err := <-done; err != nil {
				t.Error(err)
			}
		}()
	}
	server, err := startServer(net.JoinHostPort("127.0.0.1", strconv.Itoa(int(value))), uint16(value), func(tc *tailcat.Server) {
		tc.Key = hostKey
		if candidate != nil {
			tc.RelayNodes = []tailcat.RelayNode{*candidate}
		}
		if candidate == nil {
			tc.PeerRelayEndpoints = udpRelay
		}
		tc.Region = region
		tc.AllowedClients = []key.NodePublic{identity.Public()}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if migrate {
		server.SetRelayMap(dm, 1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Getenv("NIMOTE_PROFILE_HELPER"))
	cmd.Env = append(os.Environ(), "NIMOTE_PROFILE_DERP_PORT="+strconv.Itoa(region.Nodes[0].DERPPort))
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
	encoder, decoder := json.NewEncoder(input), json.NewDecoder(output)
	encoded, _ := identity.MarshalText()
	begin := time.Now()
	err = encoder.Encode(map[string]any{"method": "startForward", "connectionMetadata": server.Address(), "remotePort": value, "privateKey": string(encoded), "leaseMillis": 90000})
	if err != nil {
		t.Fatal(err)
	}
	var result struct{ LocalPort int }
	if err = decoder.Decode(&result); err != nil || result.LocalPort <= 0 || result.LocalPort > 65535 {
		t.Fatalf("helper startup failed after %s", time.Since(begin))
	}
	t.Logf("forward_ready_us=%d", time.Since(begin).Microseconds())
	if ready == "" {
		login := exec.CommandContext(ctx, "ssh", "-T", "-F", "/dev/null",
			"-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes", "-o", "StrictHostKeyChecking=yes",
			"-o", "HostKeyAlias=127.0.0.1", "-o", "ConnectTimeout=5",
			"-o", "UserKnownHostsFile="+os.Getenv("NIMOTE_PROFILE_KNOWN_HOSTS"),
			"-i", os.Getenv("NIMOTE_PROFILE_SSH_KEY"), "-p", strconv.Itoa(result.LocalPort),
			"127.0.0.1", "true")
		if err := login.Run(); err != nil {
			t.Fatalf("fixture SSH login: %v", err)
		}
		t.Logf("ssh_command_us=%d", time.Since(begin).Microseconds())
		return
	}
	file, err := os.CreateTemp(filepath.Dir(ready), ".nimote-profile-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(strconv.Itoa(result.LocalPort))
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		t.Fatal("could not publish fixture port")
	}
	if err := os.Link(file.Name(), ready); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(ready)
	lastRenew := time.Now()
	for {
		if _, err := os.Stat(ready); os.IsNotExist(err) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		if stopWorker != nil {
			if _, err := os.Stat(ready + ".switch"); err == nil {
				stats := worker.Traffic(identity.Public())
				if stats[0] < 32768 || stats[1] < 32768 {
					t.Fatalf("insufficient independent UDP bytes: %v", stats)
				}
				t.Logf("verified_independent_udp_bytes=%v", stats)
				stopWorker()
				stopWorker = nil
				if err := os.Rename(ready+".switch", ready+".switched"); err != nil {
					t.Fatal(err)
				}
			}
		}
		if migrate {
			if _, err := os.Stat(ready + ".switch"); err == nil {
				stopFirst()
				server.SetRelayMap(dm, 2)
				if err := server.CheckRegion(ctx, 2); err != nil {
					t.Fatal(err)
				}
				if os.Getenv("NIMOTE_PROFILE_AUTODISCOVER") != "1" {
					var accepted bool
					if encoder.Encode(map[string]any{"method": "updateRelays", "connectionMetadata": server.Address()}) != nil || decoder.Decode(&accepted) != nil || !accepted {
						t.Fatal("in-place relay update failed")
					}
				}
				if err := os.Rename(ready+".switch", ready+".switched"); err != nil {
					t.Fatal(err)
				}
				migrate = false
			} else if !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
		if time.Since(lastRenew) > 30*time.Second {
			var ok bool
			if encoder.Encode(map[string]any{"method": "renewLease", "leaseMillis": 90000}) != nil || decoder.Decode(&ok) != nil || !ok {
				t.Fatal("fixture lease renewal failed")
			}
			lastRenew = time.Now()
		}
		time.Sleep(250 * time.Millisecond)
	}
	status := server.tailcat.Status()
	peer := status.Peer[identity.Public()]
	if len(udpRelay) > 0 && candidate == nil {
		stats := server.tailcat.PeerRelayTraffic(identity.Public())
		if stats[0] < 32768 || stats[1] < 32768 {
			t.Fatalf("UDP relay bytes insufficient: %v", stats)
		}
		t.Logf("verified_udp_relay_bytes=%v", stats)
	}
	if peer == nil || peer.RxBytes == 0 {
		t.Fatal("fixture observed no peer traffic")
	}
	relay := os.Getenv("TS_DEBUG_ALWAYS_USE_DERP") == "true" || os.Getenv("TS_DEBUG_NEVER_DIRECT_UDP") == "true"
	if (peer.CurAddr == "") != relay {
		t.Fatal("unexpected final peer route")
	}
	t.Logf("direct=%t rx_bytes=%d tx_bytes=%d", peer.CurAddr != "", peer.RxBytes, peer.TxBytes)
}
