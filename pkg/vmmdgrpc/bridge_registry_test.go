package vmmdgrpc

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/pkg/bridgeregistry"
	"github.com/onebox-faas/faas/pkg/sdunit"
)

type fakeRegistryIdentity struct {
	mu    sync.Mutex
	wakes map[string]string
	// onLookup runs at each deployment lookup, which the pass makes
	// outside the manager's lock.
	onLookup func()
}

func (f *fakeRegistryIdentity) InstanceTrafficIdentity(instance string) (string, string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	wake, ok := f.wakes[instance]
	if !ok {
		return "", "", "", errors.New("not live")
	}
	return "app-1", wake, "node-1", nil
}

func (f *fakeRegistryIdentity) InstanceDeploymentIDAndAppID(string) (string, string, error) {
	if f.onLookup != nil {
		f.onLookup()
	}
	return "dep-1", "app-1", nil
}

func (f *fakeRegistryIdentity) set(instance, wake string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if wake == "" {
		delete(f.wakes, instance)
		return
	}
	f.wakes[instance] = wake
}

// registryFixture is a manager with one unit bridge for inst-1 under a
// temporary bridge root.
func registryFixture(t *testing.T) (*streamBridgeManager, *bridgeregistry.Writer, *fakeRegistryIdentity, string) {
	t.Helper()
	saved := bridgeRunRoot
	bridgeRunRoot = filepath.Join(t.TempDir(), "ibridge")
	t.Cleanup(func() { bridgeRunRoot = saved })
	if err := ensureBridgeRunRoot(); err != nil {
		t.Fatal(err)
	}
	socketDir := filepath.Join(bridgeRunRoot, "inst-1-100-1")
	if err := os.Mkdir(socketDir, 0o700); err != nil {
		t.Fatal(err)
	}
	m := newStreamBridgeManager(nil)
	entry := &streamBridgeEntry{
		key: "inst-1", instance: "inst-1", socket: filepath.Join(socketDir, bridgeSocketName), port: 8080,
		identity: bridgeIdentity{uid: 30001, gid: 30001}, reports: true,
		unit: &bridgeUnit{name: "faas-ibridge-inst-1-0a0b0c0d.service", unit: sdunit.Unit{InvocationID: "abc"}},
	}
	m.entries[entry.mapKey()] = entry
	ids := &fakeRegistryIdentity{wakes: map[string]string{}}
	w := bridgeregistry.NewWriter(bridgeRunRoot, -1)
	m.setRegistry(w)
	return m, w, ids, bridgeRunRoot
}

func TestBridgeRegistryPublishesLiveUnitBridges(t *testing.T) {
	m, w, ids, root := registryFixture(t)

	m.syncRegistry(t.Context(), w, ids)
	if _, err := bridgeregistry.Resolve(root, "inst-1", "wake-a"); !errors.Is(err, bridgeregistry.ErrNotFound) {
		t.Fatalf("an instance not live yet resolved: %v", err)
	}

	ids.set("inst-1", "wake-a")
	m.syncRegistry(t.Context(), w, ids)
	e, err := bridgeregistry.Resolve(root, "inst-1", "wake-a")
	if err != nil {
		t.Fatal(err)
	}
	if e.Generation != "inst-1-100-1" || e.BridgeUID != 30001 || e.HTTPPort != 8080 || e.DeploymentID != "dep-1" || e.InvocationID != "abc" {
		t.Fatalf("entry %+v", e)
	}

	// A new wake of the same instance id is published as such.
	ids.set("inst-1", "wake-b")
	m.syncRegistry(t.Context(), w, ids)
	if _, err := bridgeregistry.Resolve(root, "inst-1", "wake-a"); !errors.Is(err, bridgeregistry.ErrNotFound) {
		t.Fatalf("the old wake still resolves: %v", err)
	}
	if _, err := bridgeregistry.Resolve(root, "inst-1", "wake-b"); err != nil {
		t.Fatalf("the new wake: %v", err)
	}

	// The stale socket cleanup keeps the registry directory.
	m.removeStaleSocketDirs()
	if _, err := bridgeregistry.Resolve(root, "inst-1", "wake-b"); err != nil {
		t.Fatalf("after the stale socket cleanup: %v", err)
	}

	// No bridge, no entry.
	m.mu.Lock()
	delete(m.entries, "inst-1")
	m.mu.Unlock()
	m.syncRegistry(t.Context(), w, ids)
	if _, err := os.Stat(filepath.Join(root, "inst-1")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("registry directory of an instance without a bridge: %v", err)
	}
}

// A teardown unpublishes the instance before it stops the bridge.
func TestBridgeRegistryTeardownRemovesTheEntry(t *testing.T) {
	m, w, ids, root := registryFixture(t)
	ids.set("inst-1", "wake-a")
	m.syncRegistry(t.Context(), w, ids)
	m.forgetRegistry("inst-1")
	if _, err := bridgeregistry.Resolve(root, "inst-1", "wake-a"); !errors.Is(err, bridgeregistry.ErrNotFound) {
		t.Fatalf("after teardown: %v", err)
	}
}

func TestBridgeRegistryNeedsTheSwitchUnitsAndGate(t *testing.T) {
	t.Setenv(instanceBridgeRegistryEnv, "1")
	t.Setenv(instanceBridgeUnitEnv, "")
	if instanceBridgeRegistryEnabled() {
		t.Fatal("registry enabled without bridge units")
	}
	enableBridgeControl(t) // turns units on
	if instanceBridgeRegistryEnabled() {
		t.Fatal("registry enabled without the gate, whose events report forwardd's exchanges")
	}
	enableBridgeGate(t)
	if !instanceBridgeRegistryEnabled() {
		t.Fatal("registry off with the switch, units and gate on")
	}
	t.Setenv(instanceBridgeRegistryEnv, "0")
	if instanceBridgeRegistryEnabled() {
		t.Fatal("registry on with the switch off")
	}
}
