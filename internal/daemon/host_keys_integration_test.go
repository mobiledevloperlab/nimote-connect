package daemon

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/auth"
	"github.com/mobiledevloperlab/nimote-connect/internal/tailcattransport"
	"github.com/mobiledevloperlab/nimote-connect/internal/thirdparty/tailcat"
	"golang.org/x/crypto/ssh"
	"tailscale.com/types/key"
)

const (
	ed25519HostPublicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIIXhQ79HVWCqKXMl78UJOVblfDHQ5cx4A6NtwbKJZYPc"
	// Public half only, generated with OpenSSH 9.6 ssh-keygen -t dsa.
	dsaHostPublicKey = "ssh-dss AAAAB3NzaC1kc3MAAACBAM7ZdMT1Bb6OHZlY1ok2hJl54KOImvgoEIr3rGrFAYqIQROAcSsAgZHucbeORn3kt0ao8hPXAbjHk9rVf4sqpFUNsMy6ziMa5jz+P+AWcMrjGPwAEgRu6curNzd/WTFiBZbVmLd0Gb72tYLD2JnZ3JdEQr48m0mvKxZdZeoaKNQ1AAAAFQDsuYUr720/n7l1hwKck510z4aScQAAAIEAoy/3MnSYWoyFcoH8PZN9TKFRUti6eGgtPK9ew6c2wJk83ukS9ckGf5gqJE4NOifUuD3KZdpfofauPbCnEmiEz5yVMzYB5l6z3uwTa2ggtqgwJYPcTpMcJ/nyuKjIEm5+ANtcz2eUOkb/K8zjbpAyaBUH91gstPM2F6zHaI42fx8AAACBAMjRUdp4z5fTfu3eNFHzLBfs7Cx4femRKo9kKFV5Mm1THe0qLbx/iCGjn6gHLeHSuPt4DfSvtjizUmMsaTZEv3b83oHOTwLgVACkPeD8L7Gyy2QgPZaR6KO7Ct7oXmfeh6xQH8SYjkSlGMxjii2V9DObWxEd3/xea2fvEStYbZZ/"
)

func writeHostKeyFixture(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestHostKeysDaemonStartup(t *testing.T) {
	for _, name := range []string{"supported-only", "mixed", "unsupported-only"} {
		t.Run(name, func(t *testing.T) {
			// Opt in only in an isolated network namespace or disposable runner:
			// the production tunnel targets TCP/22.
			withSSH := name == "mixed" && os.Getenv("NIMOTE_TEST_ISOLATED_SSH") == "1"
			edKey := ed25519HostPublicKey
			var hostSigner ssh.Signer
			var peer key.NodePrivate
			if withSSH {
				_, privateKey, err := ed25519.GenerateKey(rand.Reader)
				if err != nil {
					t.Fatal(err)
				}
				hostSigner, err = ssh.NewSignerFromKey(privateKey)
				if err != nil {
					t.Fatal(err)
				}
				edKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(hostSigner.PublicKey())))
				peer = key.NewNode()
			}
			contents := edKey
			switch name {
			case "mixed":
				contents = dsaHostPublicKey + "\n" + edKey
			case "unsupported-only":
				contents = dsaHostPublicKey
			}
			t.Setenv("NIMOTE_CONNECT_DERP_RELEASE_URL", "")
			t.Setenv("NIMOTE_CONNECT_DERP_RELEASE_KEY", "")
			t.Setenv("NIMOTE_CONNECT_DISCOVER_PEER_RELAYS", "")
			t.Setenv("NIMOTE_CONNECT_PEER_RELAY_NODE", "")
			t.Setenv("NIMOTE_CONNECT_PEER_RELAY_ENDPOINTS", "")
			dir := t.TempDir()
			if runtime.GOOS == "windows" {
				// Exercise the default Windows discovery path with separate public key files.
				programData := t.TempDir()
				keyDirectory := filepath.Join(programData, "ssh")
				if err := os.Mkdir(keyDirectory, 0o700); err != nil {
					t.Fatal(err)
				}
				for n, line := range strings.Split(contents, "\n") {
					writeHostKeyFixture(t, keyDirectory, fmt.Sprintf("ssh_host_fixture_%d_key.pub", n), line+"\n")
				}
				t.Setenv("ProgramData", programData)
				t.Setenv("NIMOTE_CONNECT_SSH_HOST_KEYS_FILE", "")
			} else {
				keyPath := writeHostKeyFixture(t, dir, "host-keys.pub", contents+"\n")
				t.Setenv("NIMOTE_CONNECT_SSH_HOST_KEYS_FILE", keyPath)
			}

			dm, _ := relayFailureFixture(t, true)
			mapData, err := json.Marshal(dm)
			if err != nil {
				t.Fatal(err)
			}
			mapPath := filepath.Join(dir, "derp-map.json")
			if err := os.WriteFile(mapPath, mapData, 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("NIMOTE_CONNECT_DERP_MAP_FILE", mapPath)

			prepared := make(chan []string, 1)
			plane := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.Header.Get("X-Nimote-Device-Credential") != "test-credential" {
					http.Error(w, "unexpected request", http.StatusUnauthorized)
					return
				}
				switch r.URL.Path {
				case "/devices/prepare-transport":
					var body struct{ SSHHostKeys []string }
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						http.Error(w, "invalid request", http.StatusBadRequest)
						return
					}
					select {
					case prepared <- body.SSHHostKeys:
						fmt.Fprint(w, `{}`)
					default:
						http.Error(w, "duplicate preparation", http.StatusConflict)
					}
				case "/devices/transport-policy":
					if withSSH {
						node := peer.Public().String()
						fmt.Fprintf(w, `{"allowedClientKeys":[%q],"peerLeaseSeconds":{%q:60},"leaseSeconds":90}`, node, node)
					} else {
						fmt.Fprint(w, `{"allowedClientKeys":[],"leaseSeconds":90}`)
					}
				case "/devices/register", "/devices/heartbeat", "/devices/offline":
					w.WriteHeader(http.StatusNoContent)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(plane.Close)
			if err := auth.NewStore(dir).Save(auth.Binding{DeviceID: "test-device", DeviceCredential: "test-credential", ControlPlaneURL: plane.URL}); err != nil {
				t.Fatal(err)
			}
			listenAddress := "127.0.0.1:0"
			if withSSH {
				listenAddress = tailcattransport.SSHAddress
			}
			listener, err := net.Listen("tcp4", listenAddress)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { listener.Close() })
			if withSSH {
				go serveSSHFixture(listener, hostSigner)
			}
			service, err := New(Config{StateDir: dir, SSHAddress: listener.Addr().String(), NewReporter: defaultReporter(dir)})
			if err != nil {
				t.Fatal(err)
			}
			if err := service.SetRemoteAccess(t.Context(), true, func(context.Context) error { return nil }); err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			done := make(chan struct{})
			var startErr error
			go func() {
				defer close(done)
				startErr = service.Start(ctx, io.Discard)
			}()
			defer func() { cancel(); <-done }()
			if name == "unsupported-only" {
				select {
				case <-done:
				case <-ctx.Done():
					t.Fatal("daemon did not fail with only unsupported keys")
				}
				if startErr == nil || startErr.Error() != "SSH host public keys are required" {
					t.Fatalf("expected a host-key diagnostic, got %v", startErr)
				}
				if state := service.RemoteAccess(State{}); state.Phase != RemoteServiceError || state.Online {
					t.Fatalf("unexpected remote access state: %+v", state)
				}
				select {
				case <-prepared:
					t.Fatal("daemon tried to prepare transport without a supported key")
				default:
				}
				return
			}
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-done:
					state := service.RemoteAccess(State{})
					t.Fatalf("daemon exited before Online: %v (phase=%s)", startErr, state.Phase)
				case <-ctx.Done():
					t.Fatal("daemon did not become Online")
				case <-ticker.C:
					state, err := service.Status()
					if err != nil {
						t.Fatal(err)
					}
					if !service.RemoteAccess(state).Online {
						continue
					}
				}
				break
			}
			select {
			case keys := <-prepared:
				if !slices.Equal(keys, []string{edKey}) {
					t.Fatalf("prepare-transport published %d keys, want only the fixture Ed25519 key", len(keys))
				}
				if withSSH {
					verifySSHFixture(ctx, t, service, peer, keys[0])
				}
			default:
				t.Fatal("daemon registered without preparing host keys")
			}
			t.Log("remote access is Online; prepare-transport published only the fixture Ed25519 key")
			cancel()
			<-done
			if startErr != nil {
				t.Fatal(startErr)
			}
		})
	}
}

const sshFixturePassword = "fixture-only"

func serveSSHFixture(listener net.Listener, hostSigner ssh.Signer) {
	config := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
		if c.User() != "fixture" || string(password) != sshFixturePassword {
			return nil, fmt.Errorf("unexpected fixture credentials")
		}
		return nil, nil
	}}
	config.AddHostKey(hostSigner)
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		// Preflight opens and closes TCP without an SSH handshake.
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		server, _, _, err := ssh.NewServerConn(conn, config)
		if err == nil {
			server.Close()
		}
		conn.Close()
	}
}

func verifySSHFixture(ctx context.Context, t *testing.T, service *Service, peer key.NodePrivate, published string) {
	t.Helper()
	metadata, err := service.DebugAddress()
	if err != nil {
		t.Fatal(err)
	}
	client := tailcat.NewClient(tailcat.ConnBlob(metadata))
	client.Key = peer
	client.Logf = func(string, ...any) {}
	defer client.Close()
	for {
		probe, cancel := context.WithTimeout(ctx, time.Second)
		_, err := client.Ping(probe)
		cancel()
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			t.Fatalf("Tailcat handshake: %v", err)
		}
	}
	conn, err := client.DialTCPPort(ctx, 22)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	pinned, _, _, _, err := ssh.ParseAuthorizedKey([]byte(published))
	if err != nil {
		t.Fatal(err)
	}
	session, _, _, err := ssh.NewClientConn(conn, tailcattransport.SSHAddress, &ssh.ClientConfig{
		User: "fixture", Auth: []ssh.AuthMethod{ssh.Password(sshFixturePassword)}, HostKeyCallback: ssh.FixedHostKey(pinned),
	})
	if err != nil {
		t.Fatal(err)
	}
	session.Close()
	t.Log("authenticated SSH through the authorized tunnel with the published Ed25519 key pinned")
}
