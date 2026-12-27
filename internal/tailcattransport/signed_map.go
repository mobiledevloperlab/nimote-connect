package tailcattransport

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"tailscale.com/atomicfile"
	"tailscale.com/tailcfg"
)

var ErrExpiredRelayMap = errors.New("active signed DERP release expired")

const envelopeLimit = 2 << 20

// Production builds set these together at link time. Deployment overrides
// remain available in builds without production pins.
var releaseURL, releaseKey, releasePlane string

type mapRelease struct {
	ExpiresAt    int64
	Version      uint64
	ControlPlane string
	Map          json.RawMessage
}

type signedFeed struct {
	url, plane, cache string
	key               ed25519.PublicKey
	client            *http.Client
	version           uint64
	digest            [32]byte
	active            atomic.Pointer[trustedMap]
}

type trustedMap struct {
	*tailcfg.DERPMap
	expiresAt int64
}

func readEnvelope(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, envelopeLimit+1))
	if err != nil || len(data) > envelopeLimit {
		return nil, errors.New("cannot read bounded DERP release")
	}
	return data, nil
}

// accept runs serially, first on the cached envelope, then on network replies.
func (f *signedFeed) accept(data []byte, persist bool) error {
	var envelope struct{ Payload, Signature []byte }
	if json.Unmarshal(data, &envelope) != nil || !ed25519.Verify(f.key, envelope.Payload, envelope.Signature) {
		return errors.New("invalid DERP release signature")
	}
	var release mapRelease
	if json.Unmarshal(envelope.Payload, &release) != nil || release.ControlPlane != f.plane || release.Version == 0 {
		return errors.New("invalid DERP release scope or version")
	}
	digest := sha256.Sum256(envelope.Payload)
	if release.Version < f.version || (release.Version == f.version && digest != f.digest) {
		return errors.New("stale or conflicting DERP release")
	}
	if release.ExpiresAt <= time.Now().Unix() {
		// A verified historical cache still establishes the anti-rollback floor.
		if !persist {
			f.version, f.digest = release.Version, digest
			return nil
		}
		return errors.New("expired DERP release")
	}
	if release.Version == f.version {
		return nil
	}
	if len(release.Map) > 1<<20 {
		return errors.New("oversized DERP map")
	}
	dm, err := parseRelayMap(release.Map)
	if err != nil {
		return errors.New("invalid signed DERP map")
	}
	if persist {
		if err := atomicfile.WriteFile(f.cache, data, 0600); err != nil {
			return fmt.Errorf("persist signed DERP map: %w", err)
		}
	}
	f.version, f.digest = release.Version, digest
	f.active.Store(&trustedMap{dm, release.ExpiresAt})
	return nil
}

func (f *signedFeed) fetch(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.url, nil)
	if err != nil {
		return errors.New("invalid release request")
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return errors.New("DERP release request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("DERP release HTTP status %d", resp.StatusCode)
	}
	data, err := readEnvelope(resp.Body)
	if err != nil {
		return err
	}
	return f.accept(data, true)
}

// RelayMapSource optionally consumes a deployment-pinned signed HTTPS release.
// Loading the current map performs no network I/O during policy checks.
func RelayMapSource(ctx context.Context, stateDir, plane string) (func() (*tailcfg.DERPMap, error), error) {
	fallback := RelayMapLoader(stateDir, plane)
	raw, encoded := releaseURL, releaseKey
	plane = strings.TrimRight(plane, "/")
	if raw != "" || encoded != "" || releasePlane != "" {
		if releasePlane == "" || plane != releasePlane {
			return nil, errors.New("signed DERP release is pinned to a different control plane")
		}
	} else {
		raw, encoded = os.Getenv("NIMOTE_CONNECT_DERP_RELEASE_URL"), os.Getenv("NIMOTE_CONNECT_DERP_RELEASE_KEY")
	}
	if raw == "" && encoded == "" {
		if releasePlane != "" {
			return nil, errors.New("incomplete signed DERP release pins")
		}
		return fallback, nil
	}
	u, err := url.Parse(raw)
	key, decodeErr := base64.StdEncoding.DecodeString(encoded)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || decodeErr != nil || len(key) != ed25519.PublicKeySize {
		return nil, errors.New("signed DERP updates require an HTTPS URL and a base64 Ed25519 public key")
	}
	scope := sha256.Sum256(bytes.Join([][]byte{[]byte(plane), key}, []byte{0}))
	f := &signedFeed{url: raw, plane: plane, key: key, cache: filepath.Join(stateDir, fmt.Sprintf("derp-release-%x.json", scope[:])), client: &http.Client{
		Timeout: 5 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" || len(via) > 5 {
				return errors.New("invalid release redirect")
			}
			return nil
		},
	}}
	file, err := os.Open(f.cache)
	if err == nil {
		data, readErr := readEnvelope(file)
		file.Close()
		if readErr == nil {
			readErr = f.accept(data, false)
		}
		if readErr != nil {
			// The cached version floor is unreadable. Keep the trusted
			// deployment bootstrap, and require repair before remote updates.
			if _, err := fallback(); err != nil {
				return nil, errors.Join(readErr, err)
			}
			log.Printf("signed DERP cache rejected; using deployment bootstrap until cache repair: %v", readErr)
			return fallback, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if f.active.Load() == nil {
		if dm, err := fallback(); err == nil {
			f.active.Store(&trustedMap{dm, 0})
		} else if err := f.fetch(ctx); err != nil {
			return nil, err
		}
	}
	go func() {
		backoff := time.Minute
		for ctx.Err() == nil {
			delay := 15 * time.Minute
			if err := f.fetch(ctx); err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Printf("signed DERP refresh: %v; retaining trusted map", err)
				delay = backoff
				backoff = min(2*backoff, 15*time.Minute)
			} else {
				backoff = time.Minute
			}
			timer := time.NewTimer(delay/2 + rand.N(delay/2))
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
	return func() (*tailcfg.DERPMap, error) {
		m := f.active.Load()
		if m.expiresAt != 0 && m.expiresAt <= time.Now().Unix() {
			return nil, ErrExpiredRelayMap
		}
		return m.DERPMap, nil
	}, nil
}
