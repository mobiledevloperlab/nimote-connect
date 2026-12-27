package tailcattransport

import (
	"context"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/thirdparty/tailcat"
	"tailscale.com/derp/derphttp"
	"tailscale.com/net/netmon"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

// Exercise the production allowlist, ConnBlob, magicsock and the host TCP proxy.
func TestAuthorizedPeerRelayTransport(t *testing.T) {
	for _, mode := range []string{"host", "independent", "two-live"} {
		t.Run(mode, func(t *testing.T) {
			if os.Getenv("NIMOTE_PEER_RELAY_TEST_CHILD") == "1" {
				testAuthorizedRelay(t, mode, false)
				return
			}
			// Magicsock reads this knob concurrently. Set it at process startup.
			runPeerRelayTest(t, nil, "NIMOTE_PEER_RELAY_TEST_CHILD=1", "TS_DEBUG_NEVER_DIRECT_UDP=true")
		})
	}
}

func TestAuthorizedPeerRelayRecoversDirectUDP(t *testing.T) {
	if runtime.GOOS != "linux" || os.Getenv("NIMOTE_TEST_ISOLATED_RELAY") != "1" {
		t.Skip("requires an isolated Linux network namespace")
	}
	namespace, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	parentNamespace := os.Getenv("NIMOTE_PEER_RELAY_PARENT_NETNS")
	if parentNamespace == "" {
		runPeerRelayTest(t, []string{"unshare", "-Urn"}, "NIMOTE_PEER_RELAY_PARENT_NETNS="+namespace, "TS_DEBUG_NEVER_DIRECT_UDP=false")
		return
	}
	if namespace == parentNamespace {
		t.Fatal("peer relay test did not enter a new network namespace")
	}
	runRelayNetworkCommand(t, "ip", "link", "set", "lo", "up")
	testAuthorizedRelay(t, "host", true)
}

func runPeerRelayTest(t *testing.T, prefix []string, settings ...string) {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pattern := "^" + strings.ReplaceAll(t.Name(), "/", "$/^") + "$"
	command := append(prefix, binary, "-test.run="+pattern, "-test.v")
	cmd := exec.CommandContext(t.Context(), command[0], command[1:]...)
	cmd.Env = append(os.Environ(), settings...)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("peer relay subprocess: %v\n%s", err, output)
	} else {
		t.Logf("%s", output)
	}
}

func runRelayNetworkCommand(t *testing.T, command string, args ...string) {
	t.Helper()
	if output, err := exec.CommandContext(t.Context(), command, args...).CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", command, args, err, output)
	}
}

func testAuthorizedRelay(t *testing.T, mode string, recoverDirect bool) {
	sock, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	endpoint := sock.LocalAddr().(*net.UDPAddr).AddrPort()
	sock.Close()
	backend, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	go echoConnections(backend)
	clientKey := key.NewNode()
	reg := localVerifiedRelay(t).Regions[1]
	var directIPv4Rule []string
	directIPv6Rule := []string{"OUTPUT", "-o", "lo", "-p", "udp", "-j", "DROP"}
	if recoverDirect {
		// Allow STUN and relayed UDP while blocking direct UDP between the peers.
		// These rules exist only in the subprocess's disposable namespace.
		ports := strconv.Itoa(int(endpoint.Port())) + "," + strconv.Itoa(reg.Nodes[0].STUNPort)
		directIPv4Rule = []string{"OUTPUT", "-o", "lo", "-p", "udp", "-m", "multiport", "!", "--ports", ports, "-j", "DROP"}
		runRelayNetworkCommand(t, "iptables", append([]string{"-A"}, directIPv4Rule...)...)
		runRelayNetworkCommand(t, "ip6tables", append([]string{"-A"}, directIPv6Rule...)...)
	}
	hostKey := key.NewNode()
	var candidates []tailcat.RelayNode
	stops := map[string]context.CancelFunc{}
	startWorker := func(addr netip.AddrPort) {
		t.Helper()
		relayKey := key.NewNode()
		candidates = append(candidates, tailcat.RelayNode{Node: tailcat.NodePublic{NodePublic: relayKey.Public()}, Disco: tailcat.DiscoPublicForNode(relayKey), RegionID: 1})
		ctx, stop := context.WithCancel(context.Background())
		worker := derphttp.NewRegionClient(relayKey, t.Logf, netmon.NewStatic(), func() *tailcfg.DERPRegion { return reg })
		if err := worker.Connect(ctx); err != nil {
			stop()
			t.Fatal(err)
		}
		service, err := tailcat.NewRelayWorker([]netip.AddrPort{addr}, t.Logf)
		if err != nil {
			stop()
			worker.Close()
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			done <- service.Serve(ctx, worker, relayKey, func(_ context.Context, n key.NodePublic, h key.DiscoPublic) (time.Duration, error) {
				if n == clientKey.Public() && h == tailcat.DiscoPublicForNode(hostKey).DiscoPublic {
					return 20 * time.Second, nil
				}
				return 0, nil
			})
		}()
		stopWorker := sync.OnceFunc(func() {
			stop()
			if err := <-done; err != nil {
				t.Error(err)
			}
		})
		stops[addr.String()] = stopWorker
		t.Cleanup(stopWorker)
	}
	if mode != "host" {
		if mode == "independent" {
			offline := key.NewNode()
			candidates = append(candidates, tailcat.RelayNode{Node: tailcat.NodePublic{NodePublic: offline.Public()}, Disco: tailcat.DiscoPublicForNode(offline), RegionID: 1})
		} else {
			// Reserve the first port while choosing the second worker's address.
			first, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(endpoint))
			if err != nil {
				t.Fatal(err)
			}
			other, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
			first.Close()
			if err != nil {
				t.Fatal(err)
			}
			addr := other.LocalAddr().(*net.UDPAddr).AddrPort()
			other.Close()
			startWorker(addr)
		}
		startWorker(endpoint)
	}
	server, err := startServer(backend.Addr().String(), 22, func(s *tailcat.Server) {
		s.Region = reg
		s.AllowedClients = []key.NodePublic{clientKey.Public()}
		s.Key = hostKey
		if mode == "host" {
			s.PeerRelayEndpoints = []netip.AddrPort{endpoint}
		} else {
			s.RelayNodes = candidates
		}
		s.Logf = t.Logf
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client := tailcat.NewClient(tailcat.ConnBlob(server.Address()))
	client.Key = clientKey
	client.Logf = t.Logf
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	for {
		_, err := client.DiscoPing(ctx)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(100 * time.Millisecond)
	}
	conn, err := client.DialTCPPort(ctx, 22)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	var active string
	var stableSince time.Time
	for {
		if _, err := io.WriteString(conn, "test"); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, 4)
		if _, err := io.ReadFull(conn, got); err != nil || string(got) != "test" {
			t.Fatalf("echo %q %v", got, err)
		}
		probe, stop := context.WithTimeout(ctx, time.Second)
		path, err := client.DiscoPing(probe)
		stop()
		if err == nil && path.PeerRelay != "" {
			next, _, _ := strings.Cut(path.PeerRelay, ":vni:")
			if next != active {
				active = next
				stableSince = time.Now()
			}
			// Concurrent initial allocations can both succeed. Avoid attributing an
			// already in-flight startup switch to the injected worker failure.
			if mode != "two-live" || time.Since(stableSince) >= time.Second {
				break
			}
		} else {
			active = ""
		}
		if ctx.Err() != nil {
			t.Fatalf("no UDP peer relay: %+v %v", path, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if mode != "host" {
		stopWorker := stops[active]
		if stopWorker == nil {
			t.Fatalf("unrecognized active UDP relay %q", active)
		}
		stopWorker()
		started := time.Now()
		if _, err := io.WriteString(conn, "survived"); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, 8)
		if _, err := io.ReadFull(conn, got); err != nil || string(got) != "survived" {
			t.Fatalf("existing TCP stream recovery: %q %v", got, err)
		}
		t.Logf("independent relay exit first_tcp_echo_ms=%d", time.Since(started).Milliseconds())
		for {
			probe, stop := context.WithTimeout(ctx, time.Second)
			path, err := client.DiscoPing(probe)
			stop()
			if err == nil {
				if mode == "independent" && path.DERPRegionID != 0 && path.PeerRelay == "" {
					break
				}
				next, _, _ := strings.Cut(path.PeerRelay, ":vni:")
				if mode == "two-live" && next != active && stops[next] != nil {
					if _, err := conn.Write([]byte("next")); err != nil {
						t.Fatal(err)
					}
					if _, err := io.ReadFull(conn, got[:4]); err != nil || string(got[:4]) != "next" {
						t.Fatalf("alternate UDP echo: %q %v", got[:4], err)
					}
					t.Logf("alternate_udp_echo_ms=%d", time.Since(started).Milliseconds())
					break
				}
			}
			time.Sleep(100 * time.Millisecond)
			if ctx.Err() != nil {
				t.Fatalf("alternate path not observed after %s stopped", active)
			}
		}
	}
	if recoverDirect {
		runRelayNetworkCommand(t, "iptables", append([]string{"-D"}, directIPv4Rule...)...)
		runRelayNetworkCommand(t, "ip6tables", append([]string{"-D"}, directIPv6Rule...)...)
		for ctx.Err() == nil {
			probe, stop := context.WithTimeout(ctx, time.Second)
			path, err := client.DiscoPing(probe)
			stop()
			if err == nil && path.Endpoint != "" && path.PeerRelay == "" && path.DERPRegionID == 0 {
				if _, err = io.WriteString(conn, "direct"); err != nil {
					t.Fatal(err)
				}
				var reply [6]byte
				if _, err = io.ReadFull(conn, reply[:]); err != nil || string(reply[:]) != "direct" {
					t.Fatalf("direct recovery echo: %v", err)
				}
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if err := ctx.Err(); err != nil {
			t.Fatal("direct UDP did not recover", err)
		}
	}
	server.RemoveClient(clientKey.Public())
	if server.tailcat.Status().Peer[clientKey.Public()] != nil {
		t.Fatal("revoked peer remains in Host network map")
	}
}
