package controlplane

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/mobiledevloperlab/nimote-connect/internal/auth"
	"github.com/mobiledevloperlab/nimote-connect/internal/personaltailscale"
)

func TestPersonalTailscaleSyncAndRetry(t *testing.T) {
	binding := auth.Binding{DeviceID: "bound-id", DeviceCredential: "device-only-credential"}
	config := personaltailscale.Config{IP: "100.101.102.103", Port: 2222}
	requests := []struct {
		body, response string
		status         int
	}{
		{`{"deviceId":"bound-id"}`, `{"tailscale":null}`, 200},
		{`{"deviceId":"bound-id","tailscale":{"ip":"100.101.102.103","port":2222}}`, "", 503},
		{`{"deviceId":"bound-id","tailscale":{"ip":"100.101.102.103","port":2222}}`, `{"tailscale":{"ip":"100.101.102.103","port":2222}}`, 200},
		{`{"deviceId":"bound-id","tailscale":null}`, `{"tailscale":null}`, 200},
		{`{"deviceId":"bound-id"}`, `{"ok":true}`, 200},
	}
	client := &Client{baseURL: "https://control-plane.invalid", http: &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		want := requests[0]
		requests = requests[1:]
		body, err := io.ReadAll(request.Body)
		if err != nil || string(body) != want.body || request.URL.Path != "/devices/personal-tailscale" ||
			request.Header.Get("X-Nimote-Device-Credential") != binding.DeviceCredential {
			t.Fatalf("unexpected request: %s %s", request.URL.Path, body)
		}
		return &http.Response{StatusCode: want.status, Body: io.NopCloser(strings.NewReader(want.response))}, nil
	})}}
	ctx := context.Background()
	if status, err := client.PersonalTailscale(ctx, binding); err != nil || status != nil {
		t.Fatalf("historical binding: %v %v", status, err)
	}
	if _, err := client.SetPersonalTailscale(ctx, binding, &config); err == nil {
		t.Fatal("failed sync acknowledged")
	}
	if status, err := client.SetPersonalTailscale(ctx, binding, &config); err != nil || status == nil || *status != config {
		t.Fatalf("retry: %v %v", status, err)
	}
	if status, err := client.SetPersonalTailscale(ctx, binding, nil); err != nil || status != nil {
		t.Fatalf("withdraw: %v %v", status, err)
	}
	if _, err := client.PersonalTailscale(ctx, binding); err == nil {
		t.Fatal("old control plane response accepted")
	}
}
