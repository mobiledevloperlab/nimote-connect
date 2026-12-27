package tailcattransport

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/mobiledevloperlab/nimote-connect/config"
	"github.com/mobiledevloperlab/nimote-connect/internal/thirdparty/tailcat"

	"tailscale.com/tailcfg"
)

// RelayMapLoader returns the startup/refresh reader for a single daemon.
// Once the per-user file has supplied the map, a missing file is a refresh
// failure. An interrupted replacement must not switch back to bundled relays.
func RelayMapLoader(stateDir, controlPlane string) func() (*tailcfg.DERPMap, error) {
	path := os.Getenv("NIMOTE_CONNECT_DERP_MAP_FILE")
	requireFile := path != "" || strings.TrimRight(controlPlane, "/") != config.DefaultControlPlane()
	if path == "" {
		path = filepath.Join(stateDir, "derp-map.json")
	}
	var prior os.FileInfo
	var cached *tailcfg.DERPMap
	return func() (*tailcfg.DERPMap, error) {
		current, err := os.Stat(path)
		if err == nil {
			if prior != nil && os.SameFile(prior, current) && prior.ModTime() == current.ModTime() && prior.Size() == current.Size() {
				return cached, nil
			}
			dm, err := loadRelayMap(path)
			if err != nil {
				return nil, err
			}
			prior, cached = current, dm
			requireFile = true
			return dm, nil
		}
		if requireFile || !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if cached == nil {
			cached, err = parseRelayMap(config.DefaultDERPMap())
			return cached, err
		}
		return cached, nil
	}
}

// loadRelayMap loads an operator-managed map. No network fetch,
// stale cache or public relay fallback is used when this option is configured.
func loadRelayMap(path string) (*tailcfg.DERPMap, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("cannot open configured DERP map: %w", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil || len(data) > 1<<20 {
		return nil, errors.New("cannot read configured DERP map (maximum 1 MiB)")
	}
	return parseRelayMap(data)
}

// Node and discovery public keys have fixed-width encodings. Check the actual
// wire size before replacing a usable signed release or selecting a new home.
var sizingIdentity = sync.OnceValue(func() tailcat.ConnInfo { return tailcat.NewPrivateKey().Public })

const MaxRelayMetadataSize = 16384 // Firebase device registration field limit

func parseRelayMap(data []byte) (*tailcfg.DERPMap, error) {
	var dm tailcfg.DERPMap
	if err := json.Unmarshal(data, &dm); err != nil {
		return nil, fmt.Errorf("invalid DERP map JSON: %w", err)
	}
	if len(dm.Regions) == 0 {
		return nil, errors.New("DERP map must contain at least one region")
	}
	names := map[string]bool{}
	for id, region := range dm.Regions {
		if region == nil || id <= 0 || id > 65535 || region.RegionID != id {
			return nil, fmt.Errorf("invalid DERP region ID %d", id)
		}
		if err := validateRegion(region, true); err != nil {
			return nil, fmt.Errorf("region %d: %w", id, err)
		}
		for _, node := range region.Nodes {
			if names[node.Name] {
				return nil, fmt.Errorf("duplicate DERP node name %q", node.Name)
			}
			names[node.Name] = true
		}
	}
	ci := sizingIdentity()
	for _, id := range dm.RegionIDs() {
		ci.Region = append(ci.Region, dm.Regions[id])
	}
	if len(ci.ConnBlob()) > MaxRelayMetadataSize {
		return nil, errors.New("DERP map exceeds the device registration metadata limit")
	}
	return &dm, nil
}

func validateRegion(region *tailcfg.DERPRegion, production bool) error {
	if region == nil || len(region.Nodes) == 0 {
		return errors.New("DERP region has no nodes")
	}
	names := map[string]bool{}
	relay := false
	for _, node := range region.Nodes {
		if node == nil {
			return errors.New("DERP region contains a null node")
		}
		if !production {
			continue
		}
		if node.Name == "" || names[node.Name] || node.HostName == "" || node.RegionID != region.RegionID {
			return errors.New("invalid DERP node identity")
		}
		names[node.Name] = true
		if node.InsecureForTests || node.STUNTestIP != "" || node.DERPPort < 0 || node.DERPPort > 65535 || node.STUNPort < -1 || node.STUNPort > 65535 {
			return errors.New("invalid or insecure DERP node configuration")
		}
		relay = relay || !node.STUNOnly
	}
	if production && !relay {
		return errors.New("DERP region has no relay node")
	}
	return nil
}
