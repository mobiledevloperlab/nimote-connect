package auth

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mobiledevloperlab/nimote-connect/internal/privatefile"
)

func TestStoreRoundTripUsesPrivateFile(t *testing.T) {
	store := NewStore(t.TempDir())
	want := Binding{DeviceID: "device_test", DeviceCredential: "credential_test", ControlPlaneURL: "control-plane"}
	if err := store.Save(want); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("Load = %+v; want %+v", got, want)
	}
	info, err := os.Stat(filepath.Join(store.stateDir, bindingFilename))
	if err != nil {
		t.Fatal(err)
	}
	if !privatefile.IsPrivate(store.path(), info) {
		t.Fatal("binding is not private")
	}
	if err := store.Save(want); err != nil {
		t.Fatalf("overwrite binding: %v", err)
	}
	if err := store.Delete(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(); err == nil {
		t.Fatal("Load after Delete succeeded")
	}
}

func TestStoreRejectsInsecureBindingFile(t *testing.T) {
	store := NewStore(t.TempDir())
	if err := os.WriteFile(filepath.Join(store.stateDir, bindingFilename), []byte(`{"deviceId":"a","deviceCredential":"b","controlPlaneUrl":"control-plane"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(); err == nil {
		t.Fatal("Load accepted world-readable binding")
	}
}
