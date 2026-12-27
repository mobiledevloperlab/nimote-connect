package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/mobiledevloperlab/nimote-connect/internal/auth"
	"github.com/mobiledevloperlab/nimote-connect/internal/thirdparty/tailcat"
	"tailscale.com/types/key"
)

type TransportPolicy struct {
	PeerRelays        json.RawMessage `json:"peerRelays"`
	PeerLeaseSeconds  map[string]int  `json:"peerLeaseSeconds"`
	AllowedClientKeys []string        `json:"allowedClientKeys"`
	LeaseSeconds      int             `json:"leaseSeconds"`
}

func (c *Client) PrepareTransport(ctx context.Context, binding auth.Binding, node key.NodePublic, disco key.DiscoPublic, hostKeys []string, discover bool) ([]tailcat.RelayNode, error) {
	var reply struct{ PeerRelays json.RawMessage }
	err := c.post(ctx, "devices/prepare-transport", map[string]any{"deviceId": binding.DeviceID, "nodePublicKey": node.String(), "sshHostKeys": hostKeys, "discoPublicKey": disco.String(), "discoverPeerRelays": discover}, binding.DeviceCredential, &reply)
	if err != nil || !discover || len(reply.PeerRelays) == 0 {
		return nil, err
	}
	return parseRelayCatalog(reply.PeerRelays, node, disco), nil
}

// nil denotes an absent or invalid update. An explicit empty array clears the catalog.
func parseRelayCatalog(raw json.RawMessage, node key.NodePublic, disco key.DiscoPublic) []tailcat.RelayNode {
	var relays []tailcat.RelayNode
	// A malformed optional catalog cannot grant an allocator or disable the two base paths.
	if json.Unmarshal(raw, &relays) != nil || !tailcat.ValidRelayNodes(relays, node, disco) {
		return nil
	}
	return relays
}
func (p TransportPolicy) RelayCatalog(node key.NodePublic, disco key.DiscoPublic) []tailcat.RelayNode {
	return parseRelayCatalog(p.PeerRelays, node, disco)
}

func (c *Client) TransportPolicy(ctx context.Context, binding auth.Binding, node string, applied []string, discover bool) (TransportPolicy, error) {
	var policy TransportPolicy
	if applied == nil {
		applied = []string{}
	}
	err := c.post(ctx, "devices/transport-policy", map[string]any{"deviceId": binding.DeviceID, "nodePublicKey": node, "appliedClientKeys": applied, "independentPeerLeases": true, "discoverPeerRelays": discover}, binding.DeviceCredential, &policy)
	if err != nil {
		return policy, err
	}
	if policy.AllowedClientKeys == nil || len(policy.AllowedClientKeys) > 32 || policy.LeaseSeconds < 1 || policy.LeaseSeconds > 90 {
		return TransportPolicy{}, errors.New("invalid transport authorization policy")
	}
	if policy.PeerLeaseSeconds != nil && len(policy.PeerLeaseSeconds) != len(policy.AllowedClientKeys) {
		return TransportPolicy{}, errors.New("incomplete peer lease policy")
	}
	seen := make(map[string]bool, len(policy.AllowedClientKeys))
	for _, value := range policy.AllowedClientKeys {
		if seen[value] {
			return TransportPolicy{}, errors.New("duplicate authorized node key")
		}
		seen[value] = true
		if policy.PeerLeaseSeconds != nil {
			seconds := policy.PeerLeaseSeconds[value]
			if seconds < 1 || seconds > policy.LeaseSeconds {
				return TransportPolicy{}, errors.New("invalid peer lease")
			}
		}
		var k key.NodePublic
		if k.UnmarshalText([]byte(value)) != nil || k.IsZero() {
			return TransportPolicy{}, errors.New("invalid authorized node key")
		}
	}
	return policy, nil
}
