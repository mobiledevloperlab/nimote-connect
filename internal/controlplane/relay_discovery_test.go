package controlplane

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mobiledevloperlab/nimote-connect/internal/auth"
	"github.com/mobiledevloperlab/nimote-connect/internal/thirdparty/tailcat"
	"tailscale.com/types/key"
)

func TestPrepareTransportDiscoversOnlyValidRelays(t *testing.T) {
	host, worker := key.NewNode(), key.NewNode()
	disco := tailcat.DiscoPublicForNode(worker)
	valid := map[string]any{"Node": worker.Public().String(), "Disco": disco.String(), "RegionID": 1}
	for _, tc := range []struct {
		name     string
		catalog  any
		discover bool
		want     int
	}{
		{"catalog", []any{valid}, true, 1},
		{"disabled", []any{valid}, false, 0},
		{"duplicate", []any{valid, valid}, true, 0},
		{"bad type", "malformed", true, 0},
		{"host collision", []any{map[string]any{"Node": host.Public().String(), "Disco": disco.String(), "RegionID": 1}}, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct{ DiscoverPeerRelays bool }
				if r.URL.Path != "/devices/prepare-transport" || r.Header.Get("X-Nimote-Device-Credential") != "test-device" || json.NewDecoder(r.Body).Decode(&req) != nil || req.DiscoverPeerRelays != tc.discover {
					t.Error("invalid authenticated preparation request")
				}
				json.NewEncoder(w).Encode(map[string]any{"ok": true, "peerRelays": tc.catalog})
			}))
			defer server.Close()
			client, err := New(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			got, err := client.PrepareTransport(context.Background(), auth.Binding{DeviceCredential: "test-device"}, host.Public(), tailcat.DiscoPublicForNode(host).DiscoPublic, nil, tc.discover)
			if err != nil || len(got) != tc.want || len(got) > 0 && (got[0].Disco != disco || got[0].Node.NodePublic != worker.Public()) {
				t.Fatalf("unexpected catalog: %v %v", got, err)
			}
		})
	}
}

func TestRenewalDistinguishesEmptyAndInvalidCatalog(t *testing.T) {
	host := key.NewNode()
	for _, raw := range []string{"", "null", "{}", "[]", "[{}]"} {
		policy := TransportPolicy{PeerRelays: json.RawMessage(raw)}
		nodes := policy.RelayCatalog(host.Public(), tailcat.DiscoPublicForNode(host).DiscoPublic)
		if (nodes != nil) != (raw == "[]") {
			t.Fatalf("unexpected catalog for %q: %v", raw, nodes)
		}
	}
}
