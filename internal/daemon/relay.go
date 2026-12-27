package daemon

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"sort"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/controlplane"
	"github.com/mobiledevloperlab/nimote-connect/internal/tailcattransport"

	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

var errRelayRegistration = errors.New("relay registration failed")

type relayServer interface {
	Transport
	CheckRelay(context.Context) error
	CheckRegion(context.Context, tailcfg.DERPRegionID) error
	SetRelayMap(*tailcfg.DERPMap, tailcfg.DERPRegionID)
	AllowClient(key.NodePublic)
	RemoveClient(key.NodePublic)
}

// Only the daemon's registration loop selects and publishes regions.
// The independent policy watchdog can revoke peers or close the transport during I/O.
type relaySelection struct {
	// Measured with the authenticated DERP echo; STUN RTT can differ from HTTPS.
	relayRTT   time.Duration
	load       func() (*tailcfg.DERPMap, error)
	measure    func(context.Context, *tailcfg.DERPMap) (map[tailcfg.DERPRegionID]time.Duration, error)
	start      func(*tailcfg.DERPRegion) (relayServer, error)
	dm         *tailcfg.DERPMap
	current    *tailcfg.DERPRegion
	latencies  map[tailcfg.DERPRegionID]time.Duration
	measuredAt time.Time
	pending    <-chan map[tailcfg.DERPRegionID]time.Duration
	better     tailcfg.DERPRegionID
	failures   int
	retryAt    time.Time
	backoff    time.Duration
}

func checkRelay(ctx context.Context, s relayServer) error {
	probe, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	return s.CheckRelay(probe)
}

func (r *relaySelection) selectRegion(ctx context.Context, skip tailcfg.DERPRegionID) (relayServer, *tailcfg.DERPRegion, error) {
	if r.measuredAt.IsZero() {
		r.startMeasurement(ctx, r.dm)
	}
	r.collectMeasurement()
	ids := r.rank(r.dm)
	var failures []error
	for region := range relayCandidates(r.dm, ids, nil) {
		id := region.RegionID
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if id == skip {
			continue
		}
		server, err := r.start(region)
		if err == nil {
			started := time.Now()
			err = checkRelay(ctx, server)
			if err == nil {
				r.relayRTT = time.Since(started)
				log.Printf("DERP ready region=%d", id)
				return server, region, nil
			}
			server.Close()
		}
		reason := fmt.Errorf("region %d startup or authenticated DERP round trip: %w", id, err)
		log.Print(reason)
		failures = append(failures, reason)
	}
	return nil, nil, fmt.Errorf("no reachable DERP candidate (excluded region %d): %v", skip, errors.Join(failures...))
}

// The initial authorization and an already reachable HTTPS relay may complete
// before STUN. Apply a completed report on the daemon loop that owns selection.
func (r *relaySelection) startMeasurement(ctx context.Context, dm *tailcfg.DERPMap) {
	r.measuredAt = time.Now()
	if len(dm.Regions) < 2 || r.pending != nil {
		return
	}
	result := make(chan map[tailcfg.DERPRegionID]time.Duration, 1)
	r.pending = result
	go func() {
		measurement, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		latency, err := r.measure(measurement, dm)
		if err != nil && ctx.Err() == nil {
			log.Printf("DERP latency measurement: %v", err)
		}
		result <- latency
	}()
}

func (r *relaySelection) collectMeasurement() bool {
	select {
	case latency := <-r.pending:
		r.pending = nil
		r.latencies = latency
		return true
	default:
		return false
	}
}

func (r *relaySelection) rank(dm *tailcfg.DERPMap) []tailcfg.DERPRegionID {
	ids := dm.RegionIDs()
	latency := r.latencies
	sort.SliceStable(ids, func(i, j int) bool {
		a, okA := latency[ids[i]]
		b, okB := latency[ids[j]]
		if okA != okB {
			return okA
		}
		return a < b
	})
	return ids
}

// A TCP-accepting node can still fail TLS or DERP admission. In that
// case derphttp may retry the same first node on every new connection.
func relayCandidates(dm *tailcfg.DERPMap, ids []tailcfg.DERPRegionID, failed *tailcfg.DERPRegion) iter.Seq[*tailcfg.DERPRegion] {
	return func(yield func(*tailcfg.DERPRegion) bool) {
		for _, id := range ids {
			region := dm.Regions[id]
			for i, node := range region.Nodes {
				if node.STUNOnly || (failed != nil && failed.RegionID == id && len(failed.Nodes) > 0 && failed.Nodes[0].Name == node.Name) {
					continue
				}
				candidate := region
				if i > 0 {
					candidate = region.Clone()
					candidate.Nodes = append([]*tailcfg.DERPNode{node}, region.Nodes[:i]...)
					candidate.Nodes = append(candidate.Nodes, region.Nodes[i+1:]...)
				}
				if !yield(candidate) {
					return
				}
			}
		}
	}
}

func mapWithRegion(dm *tailcfg.DERPMap, region *tailcfg.DERPRegion) *tailcfg.DERPMap {
	if dm.Regions[region.RegionID] == region {
		return dm
	}
	result := *dm
	result.Regions = maps.Clone(dm.Regions)
	result.Regions[region.RegionID] = region
	return &result
}

func (t *authorizedTransport) refresh(ctx context.Context, register func(context.Context, string) error) (bool, error) {
	r := t.selection
	dm, err := r.load()
	if errors.Is(err, tailcattransport.ErrExpiredRelayMap) {
		_ = t.Close()
		return false, err
	}
	if time.Now().Before(r.retryAt) {
		return false, nil
	}
	if err != nil {
		log.Printf("DERP map refresh: %v; retaining trusted map", err)
		dm = r.dm
	}
	id := r.current.RegionID
	changed := !reflect.DeepEqual(dm, r.dm)
	freshMeasurement := r.collectMeasurement()
	ids := r.rank(dm)
	var failed *tailcfg.DERPRegion
	var healthyRTT time.Duration
	if !changed {
		budget := 1100 * time.Millisecond
		if r.relayRTT > 0 {
			budget = min(2*time.Second, max(500*time.Millisecond, 4*r.relayRTT+150*time.Millisecond))
		}
		probe, cancel := context.WithTimeout(ctx, budget)
		started := time.Now()
		err := t.server.CheckRelay(probe)
		cancel()
		if err == nil {
			sample := time.Since(started)
			healthyRTT = sample
			if r.relayRTT > 0 {
				healthyRTT = min(sample, r.relayRTT)
			}
			if r.relayRTT == 0 || sample > r.relayRTT {
				r.relayRTT = sample
			} else {
				r.relayRTT = (7*r.relayRTT + sample) / 8
			}
			r.failures = 0
			r.backoff = 0
			if time.Since(r.measuredAt) >= 10*time.Minute {
				r.startMeasurement(ctx, dm)
			}
			if len(ids) < 2 || !freshMeasurement {
				return false, nil
			}
			best := ids[0]
			// Require two successive measurements and both an absolute
			// and a relative latency gain before moving a healthy home.
			if best == id || r.latencies[best] <= 0 || r.latencies[id]-r.latencies[best] < 20*time.Millisecond || r.latencies[best] > r.latencies[id]*7/10 {
				r.better = 0
				return false, nil
			}
			if r.better != best {
				r.better = best
				return false, nil
			}
			r.better = 0
		} else {
			r.failures++
			if r.failures < 2 {
				return false, nil
			}
			failed = r.current
			healthyRTT = 0
		}
	}
	if dm.Regions[id] != nil && (changed || failed != nil) {
		ids = append([]tailcfg.DERPRegionID{id}, slices.DeleteFunc(ids, func(i tailcfg.DERPRegionID) bool { return i == id })...)
	}
	var last error
	for region := range relayCandidates(dm, ids, failed) {
		next := region.RegionID
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if healthyRTT == 0 {
			t.server.SetRelayMap(mapWithRegion(dm, region), next)
		}
		probe, cancel := context.WithTimeout(ctx, 2*time.Second)
		started := time.Now()
		err := t.server.CheckRegion(probe, next)
		candidateRTT := time.Since(started)
		cancel()
		if healthyRTT > 0 {
			// The unchanged map already includes the candidate. Confirm the HTTPS
			// advantage before moving the working home or publishing new metadata.
			if err != nil || healthyRTT-candidateRTT < 20*time.Millisecond || candidateRTT > healthyRTT*7/10 {
				return false, ctx.Err()
			}
			t.server.SetRelayMap(mapWithRegion(dm, region), next)
		}
		if err != nil {
			last = fmt.Errorf("region %d: %w", next, err)
			continue
		}
		metadata := t.server.Address()
		if len(metadata) > tailcattransport.MaxRelayMetadataSize {
			last = errors.New("relay metadata exceeds control-plane limit")
			break
		}
		if err := register(ctx, metadata); err != nil {
			last = fmt.Errorf("%w for region %d: %w", errRelayRegistration, next, err)
			// Existing clients already know the alternates in the last
			// published map. Preserve a proven usable path during a transient
			// reporting outage, under the independent policy watchdog.
			if failed == nil || changed || errors.Is(err, controlplane.ErrAuthenticationRequired) || ctx.Err() != nil {
				break
			}
		} else {
			last = nil
		}
		t.mu.Lock()
		closed := t.closed
		t.mu.Unlock()
		if closed {
			return false, context.Canceled
		}
		r.dm, r.current, r.failures, r.backoff, r.relayRTT = dm, region, 0, 0, candidateRTT
		log.Printf("DERP map applied home=%d regions=%d", next, len(dm.Regions))
		return true, last
	}
	t.server.SetRelayMap(mapWithRegion(r.dm, r.current), id)
	r.backoff = min(time.Minute, max(2*time.Second, 2*r.backoff))
	r.retryAt = time.Now().Add(r.backoff/2 + rand.N(r.backoff/2))
	if last == nil {
		last = errors.New("no alternate relay region")
	}
	return false, last
}
