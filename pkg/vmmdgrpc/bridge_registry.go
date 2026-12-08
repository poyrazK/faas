package vmmdgrpc

// The bridge registry (connection-survival ADR §2 "Registry", P1d slice 4).
// With FAAS_INSTANCE_BRIDGE_REGISTRY=1 (and bridge units) vmmd publishes each
// instance's bridge under /run/faas-ibridge/<instance>/ (pkg/bridgeregistry)
// for forwardd (P2), which resolves (instance, wake_id) there and never asks
// vmmd. Nothing reads it yet.
//
// One idempotent pass every bridgeRegistryTick writes an entry for each unit
// bridge whose instance is live (the prewarm starts the bridge before the
// wake finishes, so the first pass after the wake writes it), rewrites one
// that changed, and removes instances that have no bridge. A teardown
// removes the instance's entry at once, so forwardd never resolves a bridge
// vmmd is stopping. The pass also repairs a registry lost to anything else.

import (
	"context"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/bridgeregistry"
	"github.com/onebox-faas/faas/pkg/wire"
)

const (
	instanceBridgeRegistryEnv = "FAAS_INSTANCE_BRIDGE_REGISTRY"
	bridgeRegistryTick        = 5 * time.Second
	// bridgeRegistryGroup is forwardd's group (P2); until it exists the
	// registry stays root's alone.
	bridgeRegistryGroup = "faas-forward"
)

var instanceBridgeRegistryOps = prometheus.NewCounterVec(prometheus.CounterOpts{
	Name: "vmmd_instance_bridge_registry_total",
	Help: "Instance bridge registry writes by vmmd (connection-survival ADR P1d slice 4): put, remove, error.",
}, []string{"op"})

// instanceBridgeRegistryEnabled reports whether vmmd publishes the bridge
// registry. It needs bridge units.
func instanceBridgeRegistryEnabled() bool {
	return os.Getenv(instanceBridgeRegistryEnv) == "1" && InstanceBridgeUnitsEnabled()
}

// bridgeRegistryIdentity is the live instance identity fcvm.Manager reports.
type bridgeRegistryIdentity interface {
	InstanceTrafficIdentity(instance string) (appID, wakeID, nodeID string, err error)
	InstanceDeploymentIDAndAppID(instance string) (deploymentID, appID string, err error)
}

// RunInstanceBridgeRegistry publishes the bridge registry until ctx ends. It
// returns at once unless FAAS_INSTANCE_BRIDGE_REGISTRY=1.
func (s *Server) RunInstanceBridgeRegistry(ctx context.Context) {
	if !instanceBridgeRegistryEnabled() || s.streamBridges == nil {
		return
	}
	ids, ok := s.vmm.(bridgeRegistryIdentity)
	if !ok {
		s.log.Warn("vmmd: bridge registry needs instance identities; not published")
		return
	}
	w := bridgeregistry.NewWriter(bridgeRunRoot, registryGroup())
	s.streamBridges.setRegistry(w)
	ticker := time.NewTicker(bridgeRegistryTick)
	defer ticker.Stop()
	for {
		s.streamBridges.syncRegistry(w, ids)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// registryEntries lists the entries the registry should hold: one per live
// instance's unit bridge.
func (m *streamBridgeManager) registryEntries(ids bridgeRegistryIdentity) map[string]bridgeregistry.Entry {
	m.mu.Lock()
	var units []*streamBridgeEntry
	for _, entry := range m.entries {
		if entry.unit != nil && !entry.closed && !entry.starting && entry.mapKey() == entry.instance && entry.identity.unprivileged() {
			units = append(units, entry)
		}
	}
	m.mu.Unlock()
	out := make(map[string]bridgeregistry.Entry, len(units))
	for _, entry := range units {
		_, wakeID, _, err := ids.InstanceTrafficIdentity(entry.instance)
		if err != nil || wakeID == "" {
			continue // not live yet, or gone
		}
		deployment, app, _ := ids.InstanceDeploymentIDAndAppID(entry.instance)
		e := bridgeregistry.Entry{
			Format: bridgeregistry.FormatVersion, Instance: entry.instance, WakeID: wakeID,
			AppID: app, DeploymentID: deployment,
			Generation: bridgeGeneration(entry.socket), Socket: entry.socket,
			HTTPPort: entry.port, BridgeUID: entry.identity.uid,
			BridgeVersion: wire.Version, Protocol: bridgeregistry.Protocol,
			Unit: entry.unit.name, InvocationID: entry.unit.unit.InvocationID,
		}
		if instanceBridgeControlEnabled() {
			e.Control = bridgeControlSocket(entry.socket)
		}
		out[entry.instance] = e
	}
	return out
}

// syncRegistry makes the registry match the live unit bridges.
func (m *streamBridgeManager) syncRegistry(w *bridgeregistry.Writer, ids bridgeRegistryIdentity) {
	if ensureBridgeRunRoot() != nil {
		return
	}
	w.GID = bridgeRegistryGID()
	want := m.registryEntries(ids)
	for instance, e := range want {
		if cur, ok := w.Current(instance); ok && cur == e {
			continue
		}
		if err := w.Put(e); err != nil {
			instanceBridgeRegistryOps.WithLabelValues("error").Inc()
			m.log.Warn("vmmd: bridge registry write failed", "instance", instance, "err", err)
			continue
		}
		instanceBridgeRegistryOps.WithLabelValues("put").Inc()
	}
	have, err := w.Instances()
	if err != nil {
		instanceBridgeRegistryOps.WithLabelValues("error").Inc()
		return
	}
	for _, instance := range have {
		if _, ok := want[instance]; ok || m.hasStartingUnit(instance) {
			continue
		}
		m.removeRegistry(w, instance)
	}
}

// hasStartingUnit reports a unit bridge of instance still starting: its entry
// stays until the wake decides.
func (m *streamBridgeManager) hasStartingUnit(instance string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.entries[instance]
	return entry != nil && entry.starting && !entry.closed
}

func (m *streamBridgeManager) removeRegistry(w *bridgeregistry.Writer, instance string) {
	if err := w.Remove(instance); err != nil {
		instanceBridgeRegistryOps.WithLabelValues("error").Inc()
		m.log.Warn("vmmd: bridge registry remove failed", "instance", instance, "err", err)
		return
	}
	instanceBridgeRegistryOps.WithLabelValues("remove").Inc()
}

// forgetRegistry removes instance's entry at its teardown.
func (m *streamBridgeManager) forgetRegistry(instance string) {
	m.mu.Lock()
	w := m.registry
	m.mu.Unlock()
	if w != nil {
		m.removeRegistry(w, instance)
	}
}

func (m *streamBridgeManager) setRegistry(w *bridgeregistry.Writer) {
	m.mu.Lock()
	m.registry = w
	m.mu.Unlock()
}

// bridgeGeneration is a bridge run's generation: its socket directory name.
func bridgeGeneration(socket string) string {
	return filepath.Base(filepath.Dir(socket))
}

// bridgeRegistryGID is forwardd's group id, or -1 while the node has none.
// A variable so tests need no such group.
var bridgeRegistryGID = func() int {
	g, err := user.LookupGroup(bridgeRegistryGroup)
	if err != nil {
		return -1
	}
	gid, err := strconv.Atoi(g.Gid)
	if err != nil {
		return -1
	}
	return gid
}
