package tailcattransport

import (
	"os"
	"path/filepath"
	"strings"
	"tailscale.com/tailcfg"
	"testing"
)

func TestMalformedRegionRejected(t *testing.T) {
	err := validateRegion(&tailcfg.DERPRegion{RegionID: 1, Nodes: []*tailcfg.DERPNode{nil}}, false)
	if err == nil {
		t.Fatal("malformed region accepted")
	}
}

func TestRelayMapValidation(t *testing.T) {
	valid := `{"Regions":{"302":{"RegionID":302,"Nodes":[{"Name":"n1","RegionID":302,"HostName":"relay.example.com"}]}}}`
	cases := []struct {
		name, data string
		valid      bool
	}{
		{"valid", valid, true},
		{"null", `{"Regions":{"302":null}}`, false},
		{"null-node", `{"Regions":{"302":{"RegionID":302,"Nodes":[null]}}}`, false},
		{"empty", `{"Regions":{}}`, false},
		{"trailing", valid + ` {}`, false},
		{"insecure", strings.Replace(valid, `"Name":"n1"`, `"InsecureForTests":true,"Name":"n1"`, 1), false},
		{"bad-port", strings.Replace(valid, `"Name":"n1"`, `"DERPPort":-1,"Name":"n1"`, 1), false},
		{"stun-only", strings.Replace(valid, `"Name":"n1"`, `"STUNOnly":true,"Name":"n1"`, 1), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "map.json")
			if err := os.WriteFile(path, []byte(tc.data), 0600); err != nil {
				t.Fatal(err)
			}
			dm, err := loadRelayMap(path)
			if (err == nil) != tc.valid {
				t.Fatalf("unexpected validation result: %v", err)
			}
			if tc.valid {
				region := dm.Regions[302]
				err := validateRegion(region, false)
				if err != nil || region.RegionID != 302 {
					t.Fatal("region ID changed or validation failed")
				}
			}
		})
	}
}

func TestConfiguredRelayFailureDoesNotFallback(t *testing.T) {
	t.Setenv("NIMOTE_CONNECT_DERP_MAP_FILE", filepath.Join(t.TempDir(), "absent.json"))
	if _, err := RelayMapLoader(t.TempDir(), "")(); err == nil {
		t.Fatal("missing explicit map accepted")
	}
}
