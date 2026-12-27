package tailcattransport

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/config"
	"github.com/mobiledevloperlab/nimote-connect/internal/thirdparty/tailcat"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

func TestSignedReleaseHTTPSAndRestart(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	const plane = "https://control.example/connect"
	seal := func(version uint64, scope string, dm []byte) []byte {
		payload, err := json.Marshal(mapRelease{ExpiresAt: time.Now().Add(time.Hour).Unix(), Version: version, ControlPlane: scope, Map: dm})
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(map[string][]byte{"Payload": payload, "Signature": ed25519.Sign(private, payload)})
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	good := seal(42, plane, config.DefaultDERPMap())
	var response = good
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(response) }))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "cached.json")
	feed := &signedFeed{url: server.URL, plane: plane, cache: path, key: public, client: server.Client()}
	ctx := context.Background()
	if err := feed.fetch(ctx); err != nil {
		t.Fatal(err)
	}
	active := feed.active.Load()
	for _, bad := range [][]byte{[]byte("broken"), seal(41, plane, config.DefaultDERPMap()), seal(43, plane+"/other", config.DefaultDERPMap()), seal(42, plane, []byte("{}")), seal(43, plane, []byte("{}")), bytes.Repeat([]byte{'x'}, envelopeLimit+1)} {
		response = bad
		if err := feed.fetch(ctx); err == nil || feed.active.Load() != active {
			t.Fatal("invalid release replaced live data")
		}
		cache, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(cache, good) {
			t.Fatal("invalid release changed persisted map")
		}
	}
	server.Close()
	if err := feed.fetch(ctx); err == nil || feed.active.Load() != active {
		t.Fatal("offline refresh lost map")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	restarted := &signedFeed{key: public, plane: plane}
	if err := restarted.accept(data, false); err != nil || restarted.version != 42 {
		t.Fatal("restart failed", err)
	}
	var tampered map[string][]byte
	if err := json.Unmarshal(data, &tampered); err != nil {
		t.Fatal(err)
	}
	tampered["Payload"][0] ^= 1
	data, err = json.Marshal(tampered)
	if err != nil || restarted.accept(data, false) == nil {
		t.Fatal("tampered release accepted")
	}
}

// Run against the independently shipped offline CLI when both checkouts are available.
func TestDeploymentSignatureInteroperability(t *testing.T) {
	cli := os.Getenv("NIMOTE_TEST_RELAY_CLI")
	if cli == "" {
		t.Skip("set NIMOTE_TEST_RELAY_CLI to the deployment checkout's relay executable")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	signing := filepath.Join(dir, "test.pem")
	if err := os.WriteFile(signing, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "deployment.json")
	if err := os.WriteFile(cfg, []byte(`{"firebase_project_id":"local-interop","nodes":[{"name":"west","hostname":"west.example.invalid","region_id":77,"ssh_host":"192.0.2.1","ssh_user":"fixture"},{"name":"east","hostname":"east.example.invalid","region_id":88,"ssh_host":"192.0.2.2","ssh_user":"fixture"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	asset := filepath.Join(dir, "release.json")
	// Exercise the deployed signer's serialization with fixture topology.
	// The operational CLI additionally probes live relays before signing.
	script := `import json, sys
from pathlib import Path
sys.path.insert(0, sys.argv[1])
from nimote_relay.controller import sign_map
sign_map(json.loads(Path(sys.argv[2]).read_text()), 101, Path(sys.argv[3]), Path(sys.argv[4]))
`
	if out, err := exec.Command("python3", "-c", script, filepath.Dir(cli), cfg, signing, asset).CombinedOutput(); err != nil {
		t.Fatalf("deployment signer: %v: %s", err, out)
	}
	envelope, err := os.ReadFile(asset)
	if err != nil {
		t.Fatal(err)
	}
	feed := signedFeed{plane: "https://us-central1-local-interop.cloudfunctions.net/nimoteConnect", key: pub, cache: filepath.Join(dir, "cache")}
	if err := feed.accept(envelope, true); err != nil {
		t.Fatal(err)
	}
	dm := feed.active.Load()
	if feed.version != 101 || dm.Regions[77] == nil || dm.Regions[88] == nil {
		t.Fatal("signed deployment regions did not survive the wire format")
	}
	if mobile := os.Getenv("NIMOTE_TEST_MOBILE_TAILCAT"); mobile != "" {
		ci := tailcat.ConnInfo{ServerPublic: tailcat.NodePublic{NodePublic: key.NewNode().Public()}, ServerDiscoPublic: tailcat.DiscoPublic{DiscoPublic: key.NewDisco().Public()}, Region: []*tailcfg.DERPRegion{dm.Regions[88], dm.Regions[77]}}
		check := exec.Command("go", "test", "-count=1", "-run", "^TestMobileDeploymentSignerInteroperability$", ".")
		check.Dir = mobile
		check.Env = append(os.Environ(), "NIMOTE_TEST_RELAY_ENVELOPE="+asset, "NIMOTE_TEST_RELAY_PUBLIC="+base64.StdEncoding.EncodeToString(pub), "NIMOTE_TEST_RELAY_PLANE="+feed.plane, "NIMOTE_TEST_HOST_BLOB="+string(ci.ConnBlob()))
		if out, err := check.CombinedOutput(); err != nil {
			t.Fatalf("mobile deployment interop: %v: %s", err, out)
		}
	}
}

func TestCorruptPinnedCacheUsesDeploymentMap(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	fallback := filepath.Join(dir, "bootstrap.json")
	if err := os.WriteFile(fallback, config.DefaultDERPMap(), 0600); err != nil {
		t.Fatal(err)
	}
	const plane = "https://control.example.invalid/connect"
	scope := sha256.Sum256(bytes.Join([][]byte{[]byte(plane), pub}, []byte{0}))
	cache := filepath.Join(dir, fmt.Sprintf("derp-release-%x.json", scope[:]))
	if err := os.WriteFile(cache, []byte("damaged cache"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NIMOTE_CONNECT_DERP_RELEASE_URL", "https://offline.example.invalid/release")
	t.Setenv("NIMOTE_CONNECT_DERP_RELEASE_KEY", base64.StdEncoding.EncodeToString(pub))
	t.Setenv("NIMOTE_CONNECT_DERP_MAP_FILE", fallback)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	load, err := RelayMapSource(ctx, dir, plane)
	if err != nil {
		t.Fatal(err)
	}
	got, err := load()
	if err != nil || got == nil || len(got.Regions) == 0 {
		t.Fatalf("missing trusted fallback: %v", err)
	}
	before, err := os.ReadFile(cache)
	if err != nil || string(before) != "damaged cache" {
		t.Fatal("lost evidence of an unreadable version floor")
	}
}

func TestLinkedDERPPinsKeepTheirScopeAndKey(t *testing.T) {
	prevURL, prevKey, prevPlane := releaseURL, releaseKey, releasePlane
	t.Cleanup(func() { releaseURL, releaseKey, releasePlane = prevURL, prevKey, prevPlane })
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	releaseURL = "https://offline.example.invalid/release"
	releaseKey = base64.StdEncoding.EncodeToString(public)
	releasePlane = "https://control.example.invalid/connect"
	t.Setenv("NIMOTE_CONNECT_DERP_RELEASE_KEY", "invalid environment override")
	t.Setenv("NIMOTE_CONNECT_DERP_RELEASE_URL", "http://invalid.example")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	state := t.TempDir()
	bootstrap := filepath.Join(state, "bootstrap.json")
	if err := os.WriteFile(bootstrap, config.DefaultDERPMap(), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NIMOTE_CONNECT_DERP_MAP_FILE", bootstrap)
	if _, err := RelayMapSource(ctx, state, releasePlane+"/"); err != nil {
		t.Fatal("linked pins were overridden", err)
	}
	if _, err := RelayMapSource(ctx, state, releasePlane+"-other"); err == nil {
		t.Fatal("linked pins accepted a different control plane")
	}
}

func TestExpiredCacheRetainsOnlyVersionFloor(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &signedFeed{plane: "test", key: pub, cache: filepath.Join(t.TempDir(), "release")}
	seal := func(version uint64, expiry int64) []byte {
		body, err := json.Marshal(mapRelease{ExpiresAt: expiry, Version: version, ControlPlane: f.plane, Map: config.DefaultDERPMap()})
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(map[string][]byte{"Payload": body, "Signature": ed25519.Sign(priv, body)})
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	for _, expiry := range []int64{0, time.Now().Add(-time.Minute).Unix()} {
		f.version = 0
		expired := seal(82, expiry)
		if f.accept(expired, true) == nil {
			t.Fatal("network supplied expired map")
		}
		if err := f.accept(expired, false); err != nil || f.active.Load() != nil || f.version != 82 {
			t.Fatal("historical floor", err)
		}
		if f.accept(seal(81, time.Now().Add(time.Hour).Unix()), true) == nil {
			t.Fatal("rollback")
		}
	}
	if err := f.accept(seal(83, time.Now().Add(time.Hour).Unix()), true); err != nil || f.active.Load() == nil {
		t.Fatal("fresh release", err)
	}
}
