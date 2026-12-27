package tailcattransport

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"tailscale.com/tailcfg"
	"testing"

	"github.com/mobiledevloperlab/nimote-connect/config"
)

func TestResolveRelayMapUsesDeploymentConfiguration(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NIMOTE_CONNECT_DERP_MAP_FILE", "")
	release := config.DefaultControlPlane()
	private := "https://private.example.invalid/connect"
	if region, err := RelayMapLoader(dir, release)(); err != nil || region == nil {
		t.Fatalf("release build default = %+v, %v", region, err)
	}
	if region, err := RelayMapLoader(dir, private)(); err == nil || region != nil {
		t.Fatalf("unconfigured private deployment = %+v, %v", region, err)
	}

	write := func(path, host string) {
		t.Helper()
		content := `{"Regions":{"404":{"RegionID":404,"Nodes":[{"Name":"private","RegionID":404,"HostName":"` + host + `"}]}}}`
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	assertHost := func(host string) {
		t.Helper()
		region, err := RelayMapLoader(dir, private)()
		if err != nil || region == nil || region.Regions[404].Nodes[0].HostName != host {
			t.Fatalf("configured host %q: region=%+v, err=%v", host, region, err)
		}
	}
	write(filepath.Join(dir, "derp-map.json"), "user.example.invalid")
	assertHost("user.example.invalid")

	read := RelayMapLoader(dir, release)
	if _, err := read(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "derp-map.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := read(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lost configured map: %v", err)
	}

	servicePath := filepath.Join(dir, "service-map.json")
	write(servicePath, "service.example.invalid")
	t.Setenv("NIMOTE_CONNECT_DERP_MAP_FILE", servicePath)
	assertHost("service.example.invalid")

	t.Setenv("NIMOTE_CONNECT_DERP_MAP_FILE", filepath.Join(dir, "missing.json"))
	if region, err := RelayMapLoader(dir, release)(); err == nil || region != nil {
		t.Fatalf("missing explicit Map must fail closed: region=%+v, err=%v", region, err)
	}
}

func TestBundledRegions(t *testing.T) {
	dm, err := parseRelayMap(config.DefaultDERPMap())
	if err != nil {
		t.Fatal(err)
	}
	for id, code := range map[tailcfg.DERPRegionID]string{901: "lax", 902: "sg", 903: "fra"} {
		r := dm.Regions[id]
		if r == nil || r.RegionCode != code || r.Nodes[0].RegionID != id || r.Nodes[0].Name == "" {
			t.Fatalf("region %d identity: %+v", id, r)
		}
	}
}

func TestMapExceedingRegistrationBudgetIsRejected(t *testing.T) {
	region := &tailcfg.DERPRegion{RegionID: 24}
	for i := 0; i < 128; i++ {
		region.Nodes = append(region.Nodes, &tailcfg.DERPNode{Name: fmt.Sprint(i), RegionID: 24, HostName: strings.Repeat("a", 60) + ".region.example.invalid"})
	}
	data, err := json.Marshal(tailcfg.DERPMap{Regions: map[tailcfg.DERPRegionID]*tailcfg.DERPRegion{24: region}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = parseRelayMap(data); err == nil || !strings.Contains(err.Error(), "metadata limit") {
		t.Fatalf("unexpected map validation: %v", err)
	}
}

// The release operator supplies the independently maintained relay deployment manifest.
func TestBundledMapUsesDeploymentNodeNames(t *testing.T) {
	path := os.Getenv("NIMOTE_TEST_DEPLOY_CONFIG")
	if path == "" {
		t.Skip("set NIMOTE_TEST_DEPLOY_CONFIG to the public deployment manifest")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Nodes []struct{ Name, Hostname string }
	}
	if err = json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	dm, err := parseRelayMap(config.DefaultDERPMap())
	if err != nil {
		t.Fatal(err)
	}
	nodes := map[string]string{}
	for _, region := range dm.Regions {
		for _, n := range region.Nodes {
			nodes[n.Name] = n.HostName
		}
	}
	if len(nodes) != len(manifest.Nodes) {
		t.Fatal("deployment and bundled Map have different node counts")
	}
	for _, n := range manifest.Nodes {
		if n.Name == "" || n.Hostname == "" || nodes[n.Name] != n.Hostname {
			t.Fatalf("bundled Map differs from deployment for node %q", n.Name)
		}
		delete(nodes, n.Name)
	}
}
