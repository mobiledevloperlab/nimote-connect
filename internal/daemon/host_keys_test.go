package daemon

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/mobiledevloperlab/nimote-connect/internal/diagnostic"
	"golang.org/x/crypto/ssh"
)

func TestHostPublicKeysMixedDirectory(t *testing.T) {
	dir := t.TempDir()
	writeHostKeyFixture(t, dir, "ssh_host_dsa_key.pub", dsaHostPublicKey+" do-not-log-this-comment\n")
	writeHostKeyFixture(t, dir, "ssh_host_ed25519_key.pub", ed25519HostPublicKey+" comment\n")
	writeHostKeyFixture(t, dir, "ssh_host_ed25519_key", "private files must not be read")
	writeHostKeyFixture(t, dir, "other.pub", "unrelated files must not be read")

	var logs bytes.Buffer
	output := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(output) })
	keys, err := readSSHHostKeysFromDirectory(dir)
	log.SetOutput(output)
	if err != nil || !slices.Equal(keys, []string{ed25519HostPublicKey}) {
		t.Fatalf("expected only the Ed25519 key, got %d keys, err=%v", len(keys), err)
	}
	if warning := logs.String(); !strings.Contains(warning, `WARNING: skipping unsupported SSH host public key type "ssh-dss"`) ||
		strings.Contains(warning, dsaHostPublicKey) || strings.Contains(warning, "do-not-log-this-comment") {
		t.Fatalf("missing or unsafe warning: %q", warning)
	}
}

func TestHostPublicKeysSupportedAndCanonical(t *testing.T) {
	canonical := func(key any) string {
		pub, err := ssh.NewPublicKey(key)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{ed25519HostPublicKey, canonical(&rsaKey.PublicKey)}
	for _, curve := range []elliptic.Curve{elliptic.P256(), elliptic.P384(), elliptic.P521()} {
		key, err := ecdsa.GenerateKey(curve, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, canonical(&key.PublicKey))
	}
	// Use an override bundle with comments, duplicates and Windows line endings.
	body := "# host keys\r\n" + strings.Join(want, " some comment\r\n") + "\r\n\r\n" + ed25519HostPublicKey + "\r\n# end\r\n"
	path := writeHostKeyFixture(t, t.TempDir(), "host.pub", body)
	t.Setenv("NIMOTE_CONNECT_SSH_HOST_KEYS_FILE", path)
	slices.Sort(want)
	if keys, err := readSSHHostKeys(); err != nil || !slices.Equal(keys, want) {
		t.Fatalf("supported public key canonicalization failed: got %d keys, err=%v", len(keys), err)
	}
}

func TestHostPublicKeysFailClosed(t *testing.T) {
	const required = "SSH host public keys are required"
	const invalid = "SSH host public key file is invalid"
	var distinct []string
	for i := range 9 {
		// Canonical public keys derived from distinct deterministic test seeds.
		seed := bytes.Repeat([]byte{byte(i)}, ed25519.SeedSize)
		pub, err := ssh.NewPublicKey(ed25519.NewKeyFromSeed(seed).Public())
		if err != nil {
			t.Fatal(err)
		}
		distinct = append(distinct, string(ssh.MarshalAuthorizedKey(pub)))
	}
	for _, tc := range []struct{ name, body, title string }{
		{"empty", "", required},
		{"unsupported-only", dsaHostPublicKey, required},
		{"malformed-first", "invalid\n" + ed25519HostPublicKey, invalid},
		{"malformed-last", ed25519HostPublicKey + "\ninvalid", invalid},
		{"malformed-dsa", "ssh-dss not-base64\n" + ed25519HostPublicKey, invalid},
		{"mismatched-type", strings.Replace(ed25519HostPublicKey, "ssh-ed25519", "ssh-dss", 1), invalid},
		{"private-key-text", "-----BEGIN OPENSSH PRIVATE KEY-----\n" + ed25519HostPublicKey, invalid},
		{"authorization-options", `command="bad" ` + ed25519HostPublicKey, invalid},
		{"oversized", strings.Repeat("x", 32769), invalid},
		{"too-many", strings.Join(distinct, ""), "too many SSH host public keys"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeHostKeyFixture(t, t.TempDir(), "host.pub", tc.body)
			t.Setenv("NIMOTE_CONNECT_SSH_HOST_KEYS_FILE", path)
			keys, err := readSSHHostKeys()
			if keys != nil || err == nil || err.Error() != tc.title {
				t.Fatalf("expected no keys and %q, got %d keys, err=%v", tc.title, len(keys), err)
			}
			if tc.title == required && !strings.Contains(diagnostic.String(err), "No valid, supported SSH host public keys") {
				t.Fatalf("missing fingerprint verification diagnostic: %v", err)
			}
		})
	}
}

func TestHostPublicKeysMissingOrUnreadable(t *testing.T) {
	const readError = "could not read SSH host public keys"
	dir := t.TempDir()
	if keys, err := readSSHHostKeysFromDirectory(dir); keys != nil || err == nil || err.Error() != "SSH host public keys are required" {
		t.Fatalf("empty key directory: got %d keys, err=%v", len(keys), err)
	}
	for _, name := range []string{"missing", "directory", "permission-denied"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, "host.pub")
			switch name {
			case "directory":
				path = t.TempDir()
			case "permission-denied":
				if runtime.GOOS == "windows" {
					t.Skip("POSIX file mode does not restrict Windows ACLs")
				}
				path = writeHostKeyFixture(t, t.TempDir(), "host.pub", ed25519HostPublicKey)
				if err := os.Chmod(path, 0); err != nil {
					t.Fatal(err)
				}
				if _, err := os.ReadFile(path); err == nil {
					t.Skip("test user can read a mode-000 file")
				} else if !errors.Is(err, os.ErrPermission) {
					t.Fatalf("expected permission denied, got %v", err)
				}
			}
			t.Setenv("NIMOTE_CONNECT_SSH_HOST_KEYS_FILE", path)
			if keys, err := readSSHHostKeys(); keys != nil || err == nil || err.Error() != readError {
				t.Fatalf("expected no keys and %q, got %d keys, err=%v", readError, len(keys), err)
			}
		})
	}
}
