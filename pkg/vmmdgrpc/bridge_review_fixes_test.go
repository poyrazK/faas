package vmmdgrpc

// adr: 20261017 connection survival, P2 (registry, reported exchanges)

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/bridgeregistry"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/fcvm/activity"
	"github.com/onebox-faas/faas/pkg/instancebridge"
	"google.golang.org/grpc/status"
)

func registryBridge(t *testing.T, m *streamBridgeManager) *streamBridgeEntry {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.entries["inst-1"]
}

// Only a bridge that reports forwardd's exchanges to vmmd is published.
func TestBridgeRegistryPublishesOnlyReportingBridges(t *testing.T) {
	m, w, ids, root := registryFixture(t)
	ids.set("inst-1", "wake-a")
	entry := registryBridge(t, m)
	m.mu.Lock()
	entry.reports = false
	m.mu.Unlock()
	m.syncRegistry(t.Context(), w, ids)
	if _, err := bridgeregistry.Resolve(root, "inst-1", "wake-a"); !errors.Is(err, bridgeregistry.ErrNotFound) {
		t.Fatalf("a bridge that does not report resolved: %v", err)
	}
}

// A bridge is published only once the instance's HTTP cap is known and set.
func TestBridgeRegistryWaitsForTheHTTPCap(t *testing.T) {
	m, w, ids, root := registryFixture(t)
	ids.set("inst-1", "wake-a")
	known := false
	m.setEventHandler(func(*streamBridgeEntry, instancebridge.Event) {}, func(string) (int, bool) { return 2, known })
	m.syncRegistry(t.Context(), w, ids)
	if _, err := bridgeregistry.Resolve(root, "inst-1", "wake-a"); !errors.Is(err, bridgeregistry.ErrNotFound) {
		t.Fatalf("published before the cap was known: %v", err)
	}
	// The bridge already holds the cap (as the watcher set it): no dial.
	known = true
	entry := registryBridge(t, m)
	m.mu.Lock()
	entry.httpCap, entry.capSet = 2, true
	m.mu.Unlock()
	m.syncRegistry(t.Context(), w, ids)
	if _, err := bridgeregistry.Resolve(root, "inst-1", "wake-a"); err != nil {
		t.Fatalf("with the cap set: %v", err)
	}
}

// A bridge closed while a pass runs is not written back after its close
// unpublished it.
func TestBridgeRegistryPassSkipsABridgeClosedMeanwhile(t *testing.T) {
	m, w, ids, root := registryFixture(t)
	ids.set("inst-1", "wake-a")
	entry := registryBridge(t, m)
	ids.onLookup = func() {
		m.mu.Lock()
		delete(m.entries, entry.mapKey())
		entry.closed = true
		m.mu.Unlock()
	}
	m.syncRegistry(t.Context(), w, ids)
	if _, err := bridgeregistry.Resolve(root, "inst-1", "wake-a"); !errors.Is(err, bridgeregistry.ErrNotFound) {
		t.Fatalf("a closed bridge was published: %v", err)
	}
}

// Closing a published bridge for any reason unpublishes it; closing an older
// bridge of the instance leaves the published one.
func TestBridgeRegistryUnpublishOnClose(t *testing.T) {
	m, w, ids, root := registryFixture(t)
	ids.set("inst-1", "wake-a")
	m.syncRegistry(t.Context(), w, ids)
	entry := registryBridge(t, m)
	stale := &streamBridgeEntry{key: entry.key, instance: entry.instance, socket: entry.socket + ".old", unit: entry.unit}
	m.unpublish(stale)
	if _, err := bridgeregistry.Resolve(root, "inst-1", "wake-a"); err != nil {
		t.Fatalf("closing an older bridge unpublished the current one: %v", err)
	}
	m.unpublish(entry)
	if _, err := bridgeregistry.Resolve(root, "inst-1", "wake-a"); !errors.Is(err, bridgeregistry.ErrNotFound) {
		t.Fatalf("a closed bridge still resolves: %v", err)
	}
}

type admissionStatusVMM struct {
	VmmdAPI
	state fcvm.HTTPAdmissionStatus
}

func (v *admissionStatusVMM) HTTPAdmissionStatus(string) (fcvm.HTTPAdmissionStatus, bool) {
	return v.state, true
}

// vmmd counts the exchanges forwardd carries through the bridges (OPEN)
// against the instance's cap beside its own forwards.
func TestAdmissionCountsBridgeReportedExchanges(t *testing.T) {
	m := newStreamBridgeManager(nil)
	entry := &streamBridgeEntry{key: "inst-1", instance: "inst-1", reports: true}
	m.entries[entry.mapKey()] = entry
	s := &Server{streamBridges: m, vmm: &admissionStatusVMM{state: fcvm.HTTPAdmissionStatus{Enabled: true, Limit: 2, Inflight: 1}}}
	if err := s.admitBesideBridges("inst-1"); err != nil {
		t.Fatalf("no bridge work: %v", err)
	}
	m.setReportedOpen(entry, 1)
	if err := s.admitBesideBridges("inst-1"); err != nil {
		t.Fatalf("at the cap: %v", err)
	}
	m.setReportedOpen(entry, 2)
	if err, want := s.admitBesideBridges("inst-1"), instanceBusy(2, 3); err == nil || status.Convert(err).Message() != status.Convert(want).Message() {
		t.Fatalf("past the cap with bridge work: %v, want %v", err, want)
	}
	m.dropReportedOpen(entry)
	entry.closed = true
	m.setReportedOpen(entry, 5) // a late event of a closed bridge
	if n := m.bridgeReportedOpen("inst-1"); n != 0 {
		t.Fatalf("open after close = %d", n)
	}
}

// vmmd's one forward is not the instance's only work while a bridge carries
// forwardd's, or may (it has not said).
func TestInflightRequestTraceSeesBridgeWork(t *testing.T) {
	m := newStreamBridgeManager(nil)
	entry := &streamBridgeEntry{key: "i-1", instance: "i-1", reports: true}
	m.entries[entry.mapKey()] = entry
	s := &Server{activity: activity.New(nil), streamBridges: m, vmm: &tracingCallerVMM{callers: map[string]fcvm.ServiceCallerIdentity{
		"10.100.0.7": {InstanceID: "i-1", AppID: "caller"},
	}}}
	ask := func() string {
		t.Helper()
		resp, err := s.InflightRequestTrace(context.Background(), &vmmdpb.InflightRequestTraceRequest{SourceIp: "10.100.0.7"})
		if err != nil {
			t.Fatal(err)
		}
		return resp.GetTraceparent()
	}
	s.activity.Begin("i-1")
	end := s.inflightTraces.begin("i-1", inflightForward{traceparent: testTraceparent})
	defer end()
	if got := ask(); got != "" {
		t.Fatalf("a bridge that has not said linked: %q", got)
	}
	m.setReportedOpen(entry, 1)
	if got := ask(); got != "" {
		t.Fatalf("bridge work beside vmmd's linked: %q", got)
	}
	m.setReportedOpen(entry, 0)
	if got := ask(); got != testTraceparent {
		t.Fatalf("vmmd's only forward: %q", got)
	}
}

// A hold whose bridge cannot be read is released after a few passes.
func TestApplyBridgeActivityReleasesAfterFailedReads(t *testing.T) {
	tracker := activity.New(nil)
	s := &Server{activity: tracker, streamBridges: newStreamBridgeManager(nil), log: slog.Default()}
	s.applyBridgeActivity([]bridgeActivity{{instance: "inst-1", stats: instancebridge.Stats{Inflight: 1}}})
	failed := []bridgeActivity{{instance: "inst-1", err: errors.New("control read failed")}}
	for range bridgeActivityMaxFailedReads - 1 {
		s.applyBridgeActivity(failed)
	}
	if n, _ := tracker.Inflight("inst-1"); n != 1 {
		t.Fatalf("released early: %d", n)
	}
	s.applyBridgeActivity(failed)
	if n, _ := tracker.Inflight("inst-1"); n != 0 {
		t.Fatalf("hold kept after %d failed reads: %d", bridgeActivityMaxFailedReads, n)
	}
}
