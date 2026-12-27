package controlplane

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/mobiledevloperlab/nimote-connect/internal/auth"
)

func TestRejectUnsafeControlPlaneURLs(t *testing.T) {
	for _, u := range []string{"http://example.com", "https://user:secret@example.com", "https://example.com?token=x", "https://example.com#x"} {
		if _, err := New(u); err == nil {
			t.Fatalf("accepted unsafe URL")
		}
	}
	for _, u := range []string{"https://example.com/api", "http://127.0.0.1:1234", "http://[::1]:1234"} {
		if _, err := New(u); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCredentialRequestRejectsRedirect(t *testing.T) {
	var calls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(200) }))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer source.Close()
	c, err := New(source.URL)
	if err != nil {
		t.Fatal(err)
	}
	err = c.Heartbeat(context.Background(), auth.Binding{DeviceID: "test", DeviceCredential: "test-secret"})
	if err == nil || calls.Load() != 0 {
		t.Fatal("redirect accepted or credential forwarded")
	}
}
