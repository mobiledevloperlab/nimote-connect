package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/auth"
	"github.com/mobiledevloperlab/nimote-connect/internal/controlplane"
	"github.com/mobiledevloperlab/nimote-connect/internal/diagnostic"
	"github.com/mobiledevloperlab/nimote-connect/internal/tailcattransport"
	"github.com/mobiledevloperlab/nimote-connect/internal/thirdparty/tailcat"
	"golang.org/x/crypto/ssh"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

const authorizationLease = 90 * time.Second

var errPolicyChanged = diagnostic.New(
	"Nimote Connect authorization changed or expired",
	"The host could no longer verify an active transport policy and closed the local tunnel.",
	"Check connectivity to the control plane, then reconnect with a fresh authorization.",
)

type authorizedTransport struct {
	server relayServer

	catalog   chan []tailcat.RelayNode
	selection *relaySelection
	peers     map[key.NodePublic]bool
	mu        sync.Mutex
	closed    bool
	cancel    context.CancelFunc
	done      chan struct{}
	once      sync.Once
	denied    atomic.Bool
}

func (t *authorizedTransport) AuthorizationDenied() bool { return t.denied.Load() }
func (t *authorizedTransport) Done() <-chan struct{}     { return t.done }
func (t *authorizedTransport) Close() error {
	var err error
	t.once.Do(func() {
		t.cancel()
		t.mu.Lock()
		t.closed = true
		server := t.server
		t.mu.Unlock()
		close(t.done)
		err = server.Close()
	})
	return err
}

func (t *authorizedTransport) Address() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.server.Address()
}

func (t *authorizedTransport) AllowClient(k key.NodePublic) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.closed {
		t.peers[k] = true
		t.server.AllowClient(k)
	}
}

func (t *authorizedTransport) RemoveClient(k key.NodePublic) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.peers, k)
	if !t.closed {
		t.server.RemoveClient(k)
	}
}

// readSSHHostKeys reads only PUBLIC keys. The optional file supports an existing
// nonstandard sshd configuration without reading private material or changing sshd.
func readSSHHostKeys() ([]string, error) {
	if path := os.Getenv("NIMOTE_CONNECT_SSH_HOST_KEYS_FILE"); path != "" {
		return readSSHHostKeyFiles([]string{path})
	}
	keyDirectory := "/etc/ssh"
	if runtime.GOOS == "windows" {
		keyDirectory = filepath.Join(os.Getenv("ProgramData"), "ssh")
	}
	return readSSHHostKeysFromDirectory(keyDirectory)
}

func readSSHHostKeysFromDirectory(dir string) ([]string, error) {
	var paths []string
	if filepath.IsAbs(dir) {
		paths, _ = filepath.Glob(filepath.Join(dir, "ssh_host_*_key.pub"))
	}
	return readSSHHostKeyFiles(paths)
}

func readSSHHostKeyFiles(paths []string) ([]string, error) {
	seen := map[string]bool{}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, diagnostic.New("could not read SSH host public keys", "Nimote Connect could not read the public host keys needed for SSH fingerprint verification.", "Ensure OpenSSH host public key files are readable, then retry.")
		}
		if len(data) > 32768 {
			return nil, diagnostic.New("SSH host public key file is invalid", "An SSH host public key file exceeds the supported size.", "Restore a valid OpenSSH host public key file, then retry.")
		}
		// Parse one line at a time: ParseAuthorizedKey otherwise silently skips
		// malformed entries while searching for the next parseable key.
		for line := range bytes.SplitSeq(data, []byte("\n")) {
			if trimmed := bytes.TrimSpace(line); len(trimmed) == 0 || trimmed[0] == '#' {
				continue
			}
			pub, _, options, _, err := ssh.ParseAuthorizedKey(line)
			if err != nil || len(options) != 0 {
				return nil, diagnostic.New("SSH host public key file is invalid", "A configured SSH host public key cannot be parsed or contains authorization options.", "Regenerate or restore the OpenSSH host public key, then retry.")
			}
			switch pub.Type() {
			case ssh.KeyAlgoED25519, ssh.KeyAlgoRSA, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521:
				seen[strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))] = true
			default:
				log.Printf("WARNING: skipping unsupported SSH host public key type %q", pub.Type())
			}
		}
	}
	if len(seen) == 0 {
		return nil, diagnostic.New("SSH host public keys are required", "No valid, supported SSH host public keys were found for fingerprint verification.", "Install or restore an Ed25519, ECDSA, or RSA OpenSSH host key, then retry.")
	}
	if len(seen) > 8 {
		return nil, diagnostic.New("too many SSH host public keys", "Nimote Connect supports at most eight distinct SSH host public keys for fingerprint verification.", "Configure only the public keys used by the local OpenSSH service, then retry.")
	}
	keys := make([]string, 0, len(seen))
	for value := range seen {
		keys = append(keys, value)
	}
	sort.Strings(keys)
	return keys, nil
}

func startAuthorizedTransport(stateDir string) (Transport, error) {
	binding, err := auth.NewStore(stateDir).Load()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	startedTransport := false
	defer func() {
		if !startedTransport {
			cancel()
		}
	}()
	load, err := tailcattransport.RelayMapSource(ctx, stateDir, binding.ControlPlaneURL)
	if err != nil {
		return nil, err
	}
	dm, err := load()
	if err != nil {
		return nil, diagnostic.Wrap(err, "could not load the Nimote DERP Map", "", "Check the configured DERP Map and the control-plane deployment, then restart Nimote Connect.")
	}
	client, err := controlplane.New(binding.ControlPlaneURL)
	if err != nil {
		return nil, err
	}
	hostKeys, err := readSSHHostKeys()
	if err != nil {
		return nil, err
	}
	node := key.NewNode()
	var discovered []tailcat.RelayNode
	selection := &relaySelection{load: load, dm: dm, measure: tailcat.RegionLatencies, start: func(r *tailcfg.DERPRegion) (relayServer, error) {
		return tailcattransport.StartAuthorizedSSHServer(node, r, discovered...)
	}}
	selection.startMeasurement(ctx, dm)
	requestCtx, requestCancel := context.WithTimeout(ctx, 5*time.Second)
	discover := os.Getenv("NIMOTE_CONNECT_DISCOVER_PEER_RELAYS") == "1" && os.Getenv("NIMOTE_CONNECT_PEER_RELAY_NODE") == "" && os.Getenv("NIMOTE_CONNECT_PEER_RELAY_ENDPOINTS") == ""
	discovered, err = client.PrepareTransport(requestCtx, binding, node.Public(), tailcat.DiscoPublicForNode(node).DiscoPublic, hostKeys, discover)
	requestCancel()
	if err != nil {
		cancel()
		return nil, err
	}
	startup, stop := context.WithTimeout(ctx, authorizationLease/2)
	server, region, err := selection.selectRegion(startup, 0)
	stop()
	selection.current = region
	if err != nil {
		cancel()
		return nil, err
	}
	server.SetRelayMap(mapWithRegion(dm, region), region.RegionID)
	transport := &authorizedTransport{server: server, selection: selection, peers: map[key.NodePublic]bool{}, cancel: cancel, done: make(chan struct{})}
	if discover {
		transport.catalog = make(chan []tailcat.RelayNode, 1)
	}
	// Watchdog runs independently of blocked control-plane I/O. A stale policy
	// cannot keep established SSH or direct WireGuard connections alive indefinitely.
	go maintainAuthorization(ctx, transport, func(ctx context.Context, applied []string) (controlplane.TransportPolicy, error) {
		policy, err := client.TransportPolicy(ctx, binding, node.Public().String(), applied, discover)
		if err == nil && discover {
			if nodes := policy.RelayCatalog(node.Public(), tailcat.DiscoPublicForNode(node).DiscoPublic); nodes != nil {
				select {
				case <-transport.catalog:
				default:
				}
				// The policy loop is the sole producer. Keep the latest snapshot
				// while a publication is in flight without blocking revocation.
				select {
				case transport.catalog <- nodes:
				case <-ctx.Done():
				}
			}
		}
		if errors.Is(err, controlplane.ErrAuthenticationRequired) {
			transport.denied.Store(true)
		}
		return policy, err
	}, authorizationLease, 4500*time.Millisecond+rand.N(time.Second))
	startedTransport = true
	return transport, nil
}

type policyTransport interface {
	AllowClient(key.NodePublic)
	RemoveClient(key.NodePublic)
	Close() error
}

func maintainAuthorization(ctx context.Context, transport policyTransport, fetch func(context.Context, []string) (controlplane.TransportPolicy, error), lease, poll time.Duration) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer transport.Close()
	profile := os.Getenv("NIMOTE_CONNECT_PROFILE") == "1"
	watchdog := time.AfterFunc(lease, func() {
		_ = transport.Close()
		cancel()
		if profile {
			fmt.Fprintf(os.Stderr, "CONNECT_POLICY ms=%d result=lease_expired\n", time.Now().UnixMilli())
		}
	})
	defer watchdog.Stop()
	var peersMu sync.Mutex
	applied := map[string]key.NodePublic{}
	expiry := map[string]*time.Timer{}
	defer func() {
		peersMu.Lock()
		defer peersMu.Unlock()
		for _, timer := range expiry {
			timer.Stop()
		}
		clear(expiry)
	}()
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	acknowledge := false
	first := true
	deadline := time.Now().Add(lease)
	for {
		followup := acknowledge
		acknowledge = false
		if !followup && !first {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		} else if ctx.Err() != nil {
			return
		}
		first = false
		peersMu.Lock()
		keys := make([]string, 0, len(applied))
		for k := range applied {
			keys = append(keys, k)
		}
		peersMu.Unlock()
		sort.Strings(keys)
		attempt, cancelRequest := context.WithTimeout(ctx, 5*time.Second)
		started := time.Now()
		policy, err := fetch(attempt, keys)
		if profile {
			result := "ok"
			switch {
			case errors.Is(err, controlplane.ErrAuthenticationRequired):
				result = "authorization_denied"
			case errors.Is(attempt.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
				result = "deadline"
			case err != nil:
				result = "fetch_error"
			}
			fmt.Fprintf(os.Stderr, "CONNECT_POLICY ms=%d result=%s elapsed_ms=%d lease_s=%d peers=%d\n", time.Now().UnixMilli(), result, time.Since(started).Milliseconds(), policy.LeaseSeconds, len(policy.AllowedClientKeys))
		}
		cancelRequest()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, controlplane.ErrAuthenticationRequired) {
				return
			}
			continue
		}
		if ctx.Err() != nil {
			return
		}
		// Count from request start, never extend a lease by response/network latency.
		policyLease := time.Duration(policy.LeaseSeconds) * time.Second
		if policy.LeaseSeconds <= 0 || !time.Now().Before(deadline) || policyLease <= 0 {
			return
		}
		if policyLease > lease {
			policyLease = lease
		}
		remaining := policyLease - time.Since(started)
		if remaining <= 0 {
			return
		}
		if !watchdog.Stop() {
			return
		}
		deadline = started.Add(policyLease)
		watchdog.Reset(time.Until(deadline))
		desired := map[string]key.NodePublic{}
		for _, value := range policy.AllowedClientKeys {
			var k key.NodePublic
			if k.UnmarshalText([]byte(value)) != nil || k.IsZero() {
				return
			}
			if seconds, ok := policy.PeerLeaseSeconds[value]; ok && !time.Now().Before(started.Add(time.Duration(seconds)*time.Second)) {
				continue
			}
			desired[value] = k
		}
		peersMu.Lock()
		for k, timer := range expiry {
			timer.Stop()
			delete(expiry, k)
		}
		for k, pub := range applied {
			if _, keep := desired[k]; !keep {
				transport.RemoveClient(pub)
				acknowledge = !followup
			}
		}
		for k, pub := range desired {
			if seconds, ok := policy.PeerLeaseSeconds[k]; ok {
				until := started.Add(time.Duration(seconds) * time.Second)
				if !time.Now().Before(until) {
					if _, exists := applied[k]; exists {
						transport.RemoveClient(pub)
					}
					delete(desired, k)
					continue
				}
				var timer *time.Timer
				timer = time.AfterFunc(time.Until(until), func() {
					peersMu.Lock()
					defer peersMu.Unlock()
					if expiry[k] != timer {
						return
					}
					transport.RemoveClient(pub)
					delete(applied, k)
					delete(expiry, k)
				})
				expiry[k] = timer
			}
			if _, alreadyApplied := applied[k]; !alreadyApplied {
				transport.AllowClient(pub)
				// Report the installed policy once without another full poll.
				// A change in that response waits for the regular schedule.
				acknowledge = !followup
			}
		}
		applied = desired
		peersMu.Unlock()

	}
}
