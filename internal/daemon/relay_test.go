package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

type simulatedRelay struct {
	id      tailcfg.DERPRegionID
	err     error
	closed  bool
	allowed map[key.NodePublic]bool
}

func (s *simulatedRelay) Address() string                                         { return fmt.Sprint(s.id) }
func (s *simulatedRelay) Close() error                                            { s.closed = true; return nil }
func (s *simulatedRelay) CheckRelay(context.Context) error                        { return s.err }
func (s *simulatedRelay) SetRelayMap(_ *tailcfg.DERPMap, id tailcfg.DERPRegionID) { s.id = id }
func (s *simulatedRelay) CheckRegion(_ context.Context, id tailcfg.DERPRegionID) error {
	if id == 902 {
		return errors.New("simulated region outage")
	}
	return nil
}
func (s *simulatedRelay) AllowClient(k key.NodePublic)  { s.allowed[k] = true }
func (s *simulatedRelay) RemoveClient(k key.NodePublic) { delete(s.allowed, k) }

func TestThreeRegionHandoff(t *testing.T) {
	ctx := context.Background()
	dm := &tailcfg.DERPMap{Regions: map[tailcfg.DERPRegionID]*tailcfg.DERPRegion{}}
	for _, id := range []tailcfg.DERPRegionID{901, 902, 903} {
		dm.Regions[id] = &tailcfg.DERPRegion{RegionID: id, Nodes: []*tailcfg.DERPNode{{Name: "test"}}}
	}
	var last *simulatedRelay
	broken := errors.New("simulated DERP admission failure")
	var loadErr error
	denyPreferred := false
	sel := &relaySelection{dm: dm, load: func() (*tailcfg.DERPMap, error) {
		if loadErr != nil {
			return nil, loadErr
		}
		return dm, nil
	},
		measure: func(context.Context, *tailcfg.DERPMap) (map[tailcfg.DERPRegionID]time.Duration, error) {
			return map[tailcfg.DERPRegionID]time.Duration{902: time.Millisecond, 903: 2 * time.Millisecond, 901: time.Second}, nil
		},
		start: func(r *tailcfg.DERPRegion) (relayServer, error) {
			last = &simulatedRelay{id: r.RegionID, allowed: map[key.NodePublic]bool{}}
			if denyPreferred && r.RegionID == 902 {
				last.err = broken
			}
			return last, nil
		}}
	// Model netcheck finishing during authorization.
	sel.startMeasurement(ctx, dm)
	sel.latencies = <-sel.pending
	sel.pending = nil
	preferred, reg, err := sel.selectRegion(ctx, 0)
	if err != nil || reg.RegionID != 902 {
		t.Fatal("preferred relay not selected", err)
	}
	preferred.Close()
	denyPreferred = true
	first, current, err := sel.selectRegion(ctx, 0)
	if err != nil || current.RegionID != 903 {
		t.Fatalf("select: %v %v", current, err)
	}
	sel.current = current
	host := &authorizedTransport{server: first, selection: sel, peers: map[key.NodePublic]bool{}}
	revoked, renewed := key.NewNode().Public(), key.NewNode().Public()
	host.AllowClient(revoked)
	register := func(context.Context, string) error { t.Fatal("unexpected registration"); return nil }
	loadErr = errors.New("invalid JSON")
	last.err = broken
	if changed, err := host.refresh(ctx, register); changed || err != nil {
		t.Fatal(changed, err)
	}
	if changed, err := host.refresh(ctx, func(context.Context, string) error { return errors.New("registration failed") }); !changed || !errors.Is(err, errRelayRegistration) || host.server != first || last.closed || last.id != 901 {
		t.Fatal("reporting outage lost a verified alternate in the last published map", err)
	}
	// A later operator update with working registration removes the failed regions.
	dm = &tailcfg.DERPMap{Regions: map[tailcfg.DERPRegionID]*tailcfg.DERPRegion{901: dm.Regions[901], 903: dm.Regions[903]}}
	loadErr = nil
	sel.retryAt = time.Time{}
	if changed, err := host.refresh(ctx, func(_ context.Context, address string) error {
		if address != "901" || host.server != first || !last.allowed[revoked] {
			t.Fatal("engine or policy changed")
		}
		host.RemoveClient(revoked)
		host.AllowClient(renewed)
		return nil
	}); !changed || err != nil || !last.allowed[renewed] || last.allowed[revoked] || last.closed {
		t.Fatal("in-place failover lost policy", err)
	}
	loadErr = nil
	dm = &tailcfg.DERPMap{Regions: map[tailcfg.DERPRegionID]*tailcfg.DERPRegion{903: dm.Regions[903]}}
	if changed, err := host.refresh(ctx, func(context.Context, string) error { return nil }); !changed || err != nil || host.Address() != "903" {
		t.Fatal("removed region still active", err)
	}
	sel.start = func(*tailcfg.DERPRegion) (relayServer, error) { return nil, broken }
	if _, _, err := sel.selectRegion(ctx, 0); err == nil || !strings.Contains(err.Error(), "903") || !strings.Contains(err.Error(), broken.Error()) {
		t.Fatal("missing diagnosis", err)
	}
}

func TestLeaseExpiryDuringRegistration(t *testing.T) {
	old := &simulatedRelay{id: 901}

	dm := &tailcfg.DERPMap{Regions: map[tailcfg.DERPRegionID]*tailcfg.DERPRegion{903: {RegionID: 903, Nodes: []*tailcfg.DERPNode{{Name: "test"}}}}}
	selection := &relaySelection{current: &tailcfg.DERPRegion{RegionID: 901}, load: func() (*tailcfg.DERPMap, error) { return dm, nil },
		measure: func(context.Context, *tailcfg.DERPMap) (map[tailcfg.DERPRegionID]time.Duration, error) {
			return nil, nil
		},
		start: func(*tailcfg.DERPRegion) (relayServer, error) {
			t.Fatal("started a replacement engine")
			return nil, nil
		}}
	ctx, cancel := context.WithCancel(context.Background())
	host := &authorizedTransport{server: old, selection: selection, done: make(chan struct{}), cancel: cancel}
	changed, err := host.refresh(ctx, func(context.Context, string) error {
		if err := host.Close(); err != nil {
			t.Fatal(err)
		}
		if !old.closed {
			t.Fatal("lease expiry left a running transport")
		}
		return nil
	})
	if changed || !errors.Is(err, context.Canceled) || host.server != old {
		t.Fatal("expired candidate committed", err)
	}
}

func TestStartupDoesNotWaitForUDP(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dm := &tailcfg.DERPMap{Regions: map[tailcfg.DERPRegionID]*tailcfg.DERPRegion{}}
	for _, id := range []tailcfg.DERPRegionID{17, 23} {
		dm.Regions[id] = &tailcfg.DERPRegion{RegionID: id, Nodes: []*tailcfg.DERPNode{{Name: "node"}}}
	}
	sel := &relaySelection{dm: dm, measure: func(ctx context.Context, _ *tailcfg.DERPMap) (map[tailcfg.DERPRegionID]time.Duration, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}, start: func(region *tailcfg.DERPRegion) (relayServer, error) {
		return &simulatedRelay{id: region.RegionID}, nil
	}}
	deadline, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	srv, _, err := sel.selectRegion(deadline, 0)
	if err != nil {
		t.Fatal(err)
	}
	srv.Close()
}

// STUN and authenticated HTTPS can take different routes to the same region.
type qualityRelay struct {
	simulatedRelay
	homeRTT, alternateRTT     time.Duration
	alternateChecks, switches int
}

func (s *qualityRelay) CheckRelay(context.Context) error { time.Sleep(s.homeRTT); return nil }
func (s *qualityRelay) CheckRegion(context.Context, tailcfg.DERPRegionID) error {
	s.alternateChecks++
	time.Sleep(s.alternateRTT)
	return nil
}
func (s *qualityRelay) SetRelayMap(dm *tailcfg.DERPMap, id tailcfg.DERPRegionID) {
	s.switches++
	s.simulatedRelay.SetRelayMap(dm, id)
}

func TestHealthyDERPUpgradeUsesAuthenticatedRTT(t *testing.T) {
	for _, tc := range []struct {
		name       string
		rtt        time.Duration
		wantSwitch bool
	}{{"slow HTTPS", 70 * time.Millisecond, false}, {"fast HTTPS", time.Millisecond, true}} {
		t.Run(tc.name, func(t *testing.T) {
			dm := &tailcfg.DERPMap{Regions: map[tailcfg.DERPRegionID]*tailcfg.DERPRegion{1: {RegionID: 1, Nodes: []*tailcfg.DERPNode{{Name: "home"}}}, 2: {RegionID: 2, Nodes: []*tailcfg.DERPNode{{Name: "candidate"}}}}}
			s := &qualityRelay{homeRTT: 40 * time.Millisecond, alternateRTT: tc.rtt}
			r := &relaySelection{dm: dm, current: dm.Regions[1], load: func() (*tailcfg.DERPMap, error) { return dm, nil }, measuredAt: time.Now()}
			host := &authorizedTransport{server: s, selection: r}
			published := 0
			for i := 0; i < 2; i++ {
				report := make(chan map[tailcfg.DERPRegionID]time.Duration, 1)
				report <- map[tailcfg.DERPRegionID]time.Duration{1: 100 * time.Millisecond, 2: time.Millisecond}
				r.pending = report
				changed, err := host.refresh(context.Background(), func(context.Context, string) error { published++; return nil })
				if err != nil || changed != (tc.wantSwitch && i == 1) {
					t.Fatalf("round %d changed=%v err=%v", i, changed, err)
				}
			}
			if s.alternateChecks != 1 || (s.switches != 0) != tc.wantSwitch || published != s.switches {
				t.Fatalf("checks=%d switches=%d publications=%d", s.alternateChecks, s.switches, published)
			}
		})
	}
}
