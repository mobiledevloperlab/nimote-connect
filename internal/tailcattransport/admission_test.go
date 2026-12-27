package tailcattransport

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"tailscale.com/derp/derphttp"
	"tailscale.com/derp/derpserver"
	"tailscale.com/net/netmon"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

// Exercises the locked official DERP implementation, with real TLS certificate
// verification and node-key handshake. This is not a deployed derper E2E test.
func TestOfficialDERPAdmissionAndTLS(t *testing.T) {
	for _, mode := range []string{"allow", "unknown-key", "denied", "unavailable", "upstream-error", "malformed", "untrusted-tls"} {
		t.Run(mode, func(t *testing.T) {
			clientKey := key.NewNode()
			registeredKey := clientKey.Public()
			if mode == "unknown-key" {
				registeredKey = key.NewNode().Public()
			}
			seen := make(chan tailcfg.DERPAdmitClientRequest, 1)
			verifier := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req tailcfg.DERPAdmitClientRequest
				if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&req) != nil {
					http.Error(w, "bad request", 400)
					return
				}
				select {
				case seen <- req:
				default:
				}
				switch mode {
				case "upstream-error":
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
				case "malformed":
					_, _ = w.Write([]byte("{"))
				default:
					allow := mode != "denied" && req.NodePublic == registeredKey
					_ = json.NewEncoder(w).Encode(tailcfg.DERPAdmitClientResponse{Allow: allow})
				}
			}))
			defer verifier.Close()
			server := derpserver.New(key.NewNode(), discardLogf)
			defer server.Close()
			server.SetVerifyClientURL(verifier.URL)
			server.SetVerifyClientURLFailOpen(false)
			if mode == "unavailable" {
				verifier.Close()
			}
			relay := httptest.NewTLSServer(derpserver.Handler(server))
			defer relay.Close()
			client, err := derphttp.NewClient(clientKey, relay.URL+"/derp", discardLogf, netmon.NewStatic())
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if mode != "untrusted-tls" {
				roots := x509.NewCertPool()
				roots.AddCert(relay.Certificate())
				client.TLSConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			stop := context.AfterFunc(ctx, func() { _ = client.Close() })
			defer stop()
			err = client.Connect(ctx)
			if err == nil {
				_, err = client.Recv()
			}
			if mode == "allow" {
				if err != nil {
					t.Fatal(err)
				}
				select {
				case req := <-seen:
					if req.NodePublic != clientKey.Public() || !req.Source.IsLoopback() {
						t.Fatal("incorrect verified identity")
					}
				default:
					t.Fatal("admission not called")
				}
			} else if err == nil {
				t.Fatal("unauthorized or untrusted connection accepted")
			}
		})
	}
}
