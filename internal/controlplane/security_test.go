package controlplane

import (
	"context"
	"github.com/mobiledevloperlab/nimote-connect/internal/auth"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTransportPolicyRejectsMalformedAuthorization(t *testing.T) {
	for _, body := range []string{`{}`, `{"allowedClientKeys":null,"leaseSeconds":90}`, `{"allowedClientKeys":[],"leaseSeconds":91}`, `{"allowedClientKeys":["nodekey:0000000000000000000000000000000000000000000000000000000000000000"],"leaseSeconds":90}`, `{"allowedClientKeys":["bad"],"leaseSeconds":90}`, `{"allowedClientKeys":[],"leaseSeconds":90}`} {
		t.Run(body, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Write([]byte(body))
			}))
			defer server.Close()
			client, err := New(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			_, err = client.TransportPolicy(context.Background(), auth.Binding{DeviceID: "test", DeviceCredential: "secret"}, "host", nil, false)
			valid := body == `{"allowedClientKeys":[],"leaseSeconds":90}`
			if (err == nil) != valid {
				t.Fatalf("unexpected policy validation: %v", err)
			}
		})
	}
}
