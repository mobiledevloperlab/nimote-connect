package daemon

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/tailcattransport"
	"github.com/mobiledevloperlab/nimote-connect/internal/thirdparty/tailcat"
	"tailscale.com/derp/derpserver"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

type captureRegistration chan string

func (r captureRegistration) Register(ctx context.Context, meta string) error {
	select {
	case r <- meta:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (captureRegistration) Heartbeat(context.Context) error { return nil }
func (captureRegistration) Offline(context.Context) error   { return nil }

func TestLiveDaemonRelayFailure(t *testing.T) {
	for _, sameRegion := range []bool{true, false} {
		t.Run(fmt.Sprintf("sameRegion=%t", sameRegion), func(t *testing.T) {
			dm, stopPrimary := relayFailureFixture(t, sameRegion)
			primary := dm.Regions[1001]
			s, err := tailcattransport.StartAuthorizedSSHServer(key.NewNode(), primary)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.Close() })
			s.SetRelayMap(dm, primary.RegionID)
			ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
			defer cancel()
			initialCheck := time.Now()
			if err := s.CheckRelay(ctx); err != nil {
				t.Fatal(err)
			}
			reporter := make(captureRegistration, 2)
			service := &Service{config: Config{StateDir: t.TempDir(), StopTimeout: time.Second, HeartbeatInterval: time.Minute, RetryInitial: time.Second, RetryMaximum: time.Minute}}
			host := &authorizedTransport{server: s, selection: &relaySelection{dm: dm, current: primary, relayRTT: time.Since(initialCheck), measuredAt: time.Now(), load: func() (*tailcfg.DERPMap, error) { return dm, nil }}}
			done := make(chan error, 1)
			go func() { done <- service.maintainControlPlane(ctx, reporter, host) }()
			defer func() {
				cancel()
				if err := <-done; err != nil {
					t.Error(err)
				}
			}()
			select {
			case <-reporter:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			began := time.Now()
			stopPrimary()
			if sameRegion {
				// Closing the TCP listener lets the upstream region client dial
				// the sibling without publishing new connection metadata.
				if err := s.CheckRelay(ctx); err != nil {
					t.Fatal(err)
				}
				t.Logf("failure_to_same_region_echo_ms=%d", time.Since(began).Milliseconds())
				return
			}
			select {
			case value := <-reporter:
				ci, err := tailcat.ParseConnBlob(tailcat.ConnBlob(value))
				if err != nil || ci.Region[0].Nodes[0].Name != "fixture1" {
					t.Fatalf("registered wrong route: %v", err)
				}
				t.Logf("failure_to_registration_ms=%d", time.Since(began).Milliseconds())
			case <-ctx.Done():
				t.Fatal("running daemon did not publish replacement")
			}
		})
	}
}

func relayFailureFixture(t *testing.T, sameRegion bool) (*tailcfg.DERPMap, func()) {
	t.Helper()
	dm := &tailcfg.DERPMap{Regions: map[tailcfg.DERPRegionID]*tailcfg.DERPRegion{}}
	var stopPrimary func()
	for i := 0; i < 2; i++ {
		id := tailcfg.DERPRegionID(1001)
		if i == 1 && !sameRegion {
			id++
		}
		name := fmt.Sprint("fixture", i)
		d := derpserver.New(key.NewNode(), func(string, ...any) {})
		h := httptest.NewTLSServer(derpserver.Handler(d))
		stop := sync.OnceFunc(func() { d.Close(); h.Close() })
		t.Cleanup(stop)
		if i == 0 {
			stopPrimary = stop
		}
		if dm.Regions[id] == nil {
			dm.Regions[id] = &tailcfg.DERPRegion{RegionID: id, RegionCode: fmt.Sprint(id)}
		}
		r := dm.Regions[id]
		r.Nodes = append(r.Nodes, &tailcfg.DERPNode{Name: name, RegionID: id, HostName: "127.0.0.1", IPv4: "127.0.0.1", IPv6: "none", STUNPort: -1, DERPPort: h.Listener.Addr().(*net.TCPAddr).Port, CertName: fmt.Sprintf("sha256-raw:%x", sha256.Sum256(h.Certificate().Raw))})
	}

	return dm, stopPrimary
}

type catalogReporter struct {
	captureRegistration
	updates chan string
}

func (r catalogReporter) UpdateConnection(ctx context.Context, node, metadata string) error {
	select {
	case r.updates <- metadata:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestRunningHostPublishesCatalogReplacements(t *testing.T) {
	dm, _ := relayFailureFixture(t, true)
	region := dm.Regions[1001]
	identity := key.NewNode()
	srv, err := tailcattransport.StartAuthorizedSSHServer(identity, region)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	host := &authorizedTransport{server: srv, catalog: make(chan []tailcat.RelayNode), selection: &relaySelection{dm: dm, current: region, load: func() (*tailcfg.DERPMap, error) { return dm, nil }}}
	service := &Service{config: Config{StateDir: t.TempDir(), StopTimeout: time.Second, HeartbeatInterval: time.Minute, RetryInitial: time.Second, RetryMaximum: time.Minute}}
	reporter := catalogReporter{make(captureRegistration, 2), make(chan string, 2)}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	done := make(chan error, 1)
	go func() { done <- service.maintainControlPlane(ctx, reporter, host) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-reporter.captureRegistration:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	worker := func() tailcat.RelayNode {
		k := key.NewNode()
		return tailcat.RelayNode{Node: tailcat.NodePublic{NodePublic: k.Public()}, Disco: tailcat.DiscoPublicForNode(k), RegionID: 1001}
	}
	for _, nodes := range [][]tailcat.RelayNode{{worker()}, {worker()}, {}} {
		select {
		case host.catalog <- nodes:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		select {
		case metadata := <-reporter.updates:
			ci, err := tailcat.ParseConnBlob(tailcat.ConnBlob(metadata))
			if err != nil || ci.ServerPublic.NodePublic != identity.Public() || !slices.Equal(nodes, ci.RelayNodes) {
				t.Fatalf("wrong catalog or host identity: %v", err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if len(reporter.captureRegistration) != 0 {
		t.Fatal("catalog change re-registered host")
	}
}
