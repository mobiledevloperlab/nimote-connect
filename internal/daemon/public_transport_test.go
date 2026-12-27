package daemon

import (
	"strings"
	"testing"
)

func TestProductionTransportIsDisabledByDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("APPDATA", home)
	t.Setenv("NIMOTE_CONNECT_ENABLE_PUBLIC_TRANSPORT", "")
	config, err := DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	// Call the factory directly: this must fail before loading credentials,
	// consulting a control plane, initializing Tailcat or selecting a relay.
	if _, err := config.NewTransport(); err == nil || !strings.Contains(err.Error(), "public transport is disabled") {
		t.Fatal(err)
	}
	service, err := New(Config{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.config.NewTransport(); err == nil || !strings.Contains(err.Error(), "public transport is disabled") {
		t.Fatal(err)
	}
}
