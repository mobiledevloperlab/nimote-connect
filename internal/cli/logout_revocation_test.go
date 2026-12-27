package cli

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mobiledevloperlab/nimote-connect/internal/auth"
)

func TestLogoutClearsRevokedCredentialsButRetainsThemOnNetworkFailure(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusUnauthorized, http.StatusForbidden, http.StatusServiceUnavailable} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
		stateDir := t.TempDir()
		store := auth.NewStore(stateDir)
		if err := store.Save(auth.Binding{DeviceID: "test-device", DeviceCredential: "test-credential", ControlPlaneURL: server.URL}); err != nil {
			t.Fatal(err)
		}
		runtime := &fakeRuntime{}
		err := logout(context.Background(), &bytes.Buffer{}, stateDir, runtime)
		server.Close()
		_, loadErr := store.Load()
		if status == http.StatusServiceUnavailable {
			if DesktopErrorCode(err) != "revoke_unconfirmed" || loadErr != nil || !runtime.stopped {
				t.Fatal("temporary failure must preserve binding for retry")
			}
		} else if err != nil || loadErr == nil || !runtime.stopped {
			t.Fatalf("logout did not clean revoked binding: %v", err)
		}
	}
}
