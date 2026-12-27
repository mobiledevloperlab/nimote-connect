// Package auth stores the device-scoped Nimote Connect credential locally.
package auth

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/mobiledevloperlab/nimote-connect/internal/diagnostic"
	"github.com/mobiledevloperlab/nimote-connect/internal/privatefile"
)

const bindingFilename = "device-binding.json"

// ErrNoBinding indicates that this user has no local device binding.
var ErrNoBinding = errors.New("no device binding")

// Binding is the minimum local state needed for one daemon to authenticate.
// It deliberately contains no user Firebase credential or SSH credential.
type Binding struct {
	DeviceID         string `json:"deviceId"`
	DeviceCredential string `json:"deviceCredential"`
	ControlPlaneURL  string `json:"controlPlaneUrl"`
}

// Store keeps credentials in the existing per-user daemon state directory.
type Store struct{ stateDir string }

func NewStore(stateDir string) *Store { return &Store{stateDir: stateDir} }

func (s *Store) Load() (Binding, error) {
	info, err := os.Lstat(s.path())
	if errors.Is(err, os.ErrNotExist) {
		return Binding{}, diagnostic.Wrap(ErrNoBinding, "Nimote Connect is not logged in", "No device binding exists for this user.", "Run `nimoteconn login` and approve the displayed code in NimoteCode.")
	}
	if err != nil {
		return Binding{}, diagnostic.New("could not read the Nimote Connect device binding", "The local device-binding file could not be read.", "Check that your home directory and Nimote Connect configuration directory are accessible, then retry.")
	}
	if !privatefile.IsPrivate(s.path(), info) {
		return Binding{}, diagnostic.New("device binding file permissions are unsafe", "The device binding is not a private regular file, so Nimote Connect will not use it.", "Restore private access for your user, then log in again if needed.")
	}
	contents, err := os.ReadFile(s.path())
	if err != nil {
		return Binding{}, diagnostic.New("could not read the Nimote Connect device binding", "The local device-binding file could not be read.", "Check that your home directory and Nimote Connect configuration directory are accessible, then retry.")
	}
	var binding Binding
	if err := json.Unmarshal(contents, &binding); err != nil {
		return Binding{}, diagnostic.New("device binding is invalid", "The local device binding is not valid Nimote Connect data.", "Run `nimoteconn logout` if possible, then `nimoteconn login` to create a new binding.")
	}
	if binding.DeviceID == "" || binding.DeviceCredential == "" || binding.ControlPlaneURL == "" {
		return Binding{}, diagnostic.New("device binding is incomplete", "The local device binding lacks required authentication data.", "Run `nimoteconn logout` if possible, then `nimoteconn login` to create a new binding.")
	}
	return binding, nil
}

func (s *Store) Save(binding Binding) error {
	if binding.DeviceID == "" || binding.DeviceCredential == "" || binding.ControlPlaneURL == "" {
		return diagnostic.New("device binding is incomplete", "The control plane did not provide all required authentication data.", "Run `nimoteconn login` again. If this persists, update the client and control-plane deployment together.")
	}
	if err := os.MkdirAll(s.stateDir, 0o700); err != nil {
		return diagnostic.New("could not create the Nimote Connect configuration directory", "The local configuration directory could not be created.", "Check home-directory ownership, free disk space, and filesystem permissions, then retry.")
	}
	if info, err := os.Lstat(s.stateDir); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("Nimote Connect configuration path must be a regular directory")
	}
	if err := privatefile.Secure(s.stateDir, 0o700); err != nil {
		return diagnostic.New("could not secure the Nimote Connect configuration directory", "Nimote Connect could not set private permissions on its configuration directory.", "Restore ownership to your user and ensure the filesystem supports private permissions, then retry.")
	}
	contents, err := json.Marshal(binding)
	if err != nil {
		return diagnostic.New("could not prepare the device binding", "Nimote Connect could not encode its local binding data.", "Retry with the current release. If it persists, contact support with the timestamp.")
	}
	temporary, err := os.CreateTemp(s.stateDir, ".device-binding-*")
	if err != nil {
		return diagnostic.New("could not create the device binding", "Nimote Connect could not create its private local binding file.", "Check free disk space and write permission for the Nimote Connect configuration directory, then retry.")
	}
	temporaryName := temporary.Name()
	defer os.Remove(temporaryName)
	if err := privatefile.Secure(temporaryName, 0o600); err != nil {
		_ = temporary.Close()
		return diagnostic.New("could not secure the device binding", "Nimote Connect could not set private permissions on the local binding file.", "Ensure the filesystem supports private permissions and the file is owned by your user, then retry.")
	}
	if _, err := temporary.Write(contents); err != nil {
		_ = temporary.Close()
		return diagnostic.New("could not write the device binding", "Nimote Connect could not write its local binding file.", "Check free disk space and write permission, then retry.")
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return diagnostic.New("could not save the device binding safely", "The local binding file could not be synchronized to storage.", "Check filesystem health and free disk space, then retry.")
	}
	if err := temporary.Close(); err != nil {
		return diagnostic.New("could not finalize the device binding", "The local binding file could not be finalized safely.", "Check filesystem health and retry.")
	}
	if err := os.Rename(temporaryName, s.path()); err != nil {
		return diagnostic.New("could not publish the device binding", "Nimote Connect could not atomically install the local binding file.", "Check filesystem permissions and retry.")
	}
	return nil
}

func (s *Store) Delete() error {
	err := os.Remove(s.path())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return diagnostic.New("could not remove the device binding", "Nimote Connect could not delete the local binding file.", "Check file ownership and permissions, then retry.")
	}
	return nil
}

func (s *Store) path() string { return filepath.Join(s.stateDir, bindingFilename) }
