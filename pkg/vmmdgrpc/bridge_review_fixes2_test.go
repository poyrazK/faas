package vmmdgrpc

// adr: 20261017 connection survival, P2 (registry, second review)

import (
	"errors"
	"log/slog"
	"testing"

	"github.com/onebox-faas/faas/pkg/bridgeregistry"
	"github.com/onebox-faas/faas/pkg/fcvm/activity"
	"github.com/onebox-faas/faas/pkg/instancebridge"
	"github.com/onebox-faas/faas/pkg/netns"
)

// publicRegistryIdentity is a registry identity whose instance may have a
// public forward target.
type publicRegistryIdentity struct {
	*fakeRegistryIdentity
	target *netns.PublicForwardTarget
	err    error
}

func (p *publicRegistryIdentity) PublicForwardTarget(string) (*netns.PublicForwardTarget, error) {
	return p.target, p.err
}

// The entry says whether the instance has a public forward target, and an
// unknown answer publishes nothing.
func TestBridgeRegistryPublishesThePublicTarget(t *testing.T) {
	m, w, fake, root := registryFixture(t)
	fake.set("inst-1", "wake-a")
	ids := &publicRegistryIdentity{fakeRegistryIdentity: fake, err: errors.New("namespace gone")}
	m.syncRegistry(t.Context(), w, ids)
	if _, err := bridgeregistry.Resolve(root, "inst-1", "wake-a"); !errors.Is(err, bridgeregistry.ErrNotFound) {
		t.Fatalf("published with an unknown public target: %v", err)
	}
	ids.err = nil
	ids.target = &netns.PublicForwardTarget{IfIndex: 7}
	m.syncRegistry(t.Context(), w, ids)
	e, err := bridgeregistry.Resolve(root, "inst-1", "wake-a")
	if err != nil || !e.PublicTarget {
		t.Fatalf("entry %+v, %v: want PublicTarget", e, err)
	}
}

// vmmd's bridge framing override is published for forwardd.
func TestBridgeRegistryPublishesTheProtocolOverride(t *testing.T) {
	t.Setenv("FAAS_BRIDGE_PROTOCOL", "h1")
	m, w, ids, root := registryFixture(t)
	ids.set("inst-1", "wake-a")
	m.syncRegistry(t.Context(), w, ids)
	if e, err := bridgeregistry.Resolve(root, "inst-1", "wake-a"); err != nil || e.ProtocolOverride != "h1" {
		t.Fatalf("entry %+v, %v: want override h1", e, err)
	}
}

// A cap the bridge did not take keeps the bridge's entry as it was.
func TestBridgeRegistryKeepsTheEntryWhenTheCapFails(t *testing.T) {
	m, w, ids, root := registryFixture(t)
	ids.set("inst-1", "wake-a")
	limit := 2
	m.setEventHandler(func(*streamBridgeEntry, instancebridge.Event) {}, func(string) (int, bool) { return limit, true })
	entry := registryBridge(t, m)
	m.mu.Lock()
	entry.httpCap, entry.capSet = 2, true
	m.mu.Unlock()
	m.syncRegistry(t.Context(), w, ids)
	if _, err := bridgeregistry.Resolve(root, "inst-1", "wake-a"); err != nil {
		t.Fatal(err)
	}
	limit = 3 // the bridge has no control socket: setting it fails
	m.syncRegistry(t.Context(), w, ids)
	if _, err := bridgeregistry.Resolve(root, "inst-1", "wake-a"); err != nil {
		t.Fatalf("a failed cap removed the entry: %v", err)
	}
}

// A stopped instance's bridge hold ends with it, so the next wake of the
// same id keeps its own work.
func TestForgetForwardingReleasesTheBridgeHold(t *testing.T) {
	tracker := activity.New(nil)
	s := &Server{activity: tracker, streamBridges: newStreamBridgeManager(nil), log: slog.Default()}
	s.applyBridgeActivity([]bridgeActivity{{instance: "inst-1", stats: instancebridge.Stats{Inflight: 1}}})
	s.forgetForwarding(t.Context(), "inst-1")
	if n, _ := tracker.Inflight("inst-1"); n != 0 {
		t.Fatalf("hold outlived the instance: %d", n)
	}
	// The next wake serves a request of vmmd's; the pass must not end it.
	tracker.Begin("inst-1")
	s.applyBridgeActivity([]bridgeActivity{{instance: "inst-1"}})
	if n, _ := tracker.Inflight("inst-1"); n != 1 {
		t.Fatalf("the new wake's request was ended: %d", n)
	}
}
