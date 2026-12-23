package vmmdgrpc

// Instance bridges as systemd units (connection-survival ADR §2, slice 1c).
//
// With FAAS_INSTANCE_BRIDGE_UNIT=1 an instance's persistent bridge is a
// transient service, faas-ibridge-<instance>-<gen>.service, that vmmd
// creates over D-Bus. PID 1 forks it, so it is never in vmmd's cgroup and
// needs no parent-death signal; systemd applies the sandbox, the netns, the
// bridge uid and the per-bridge limits (pkg/api InstanceBridge*). It runs in
// faas-tenant-ibridge.slice, under the tenant memory fence instead of
// vmmd's control-plane budget.
//
// The bridge lives as long as its instance: the wake starts it beside the
// boot or restore (the prewarm), the idle reaper leaves it, and park,
// destroy, a failed wake or a freeze stop it and wait until systemd has
// unloaded it, so a parked app keeps no process or cgroup (invariant 4).
//
// A planned stop whose successor adopts the guests leaves the units running,
// and the successor keeps the ones it can prove (bridge_unit_adopt.go); any
// other stop, and any unit it cannot prove, stops them. Only namespace
// bridges with a bridge uid (FAAS_BRIDGE_UNPRIVILEGED=1) run as units;
// public-target bridges keep the process path, and so does a bridge whose
// unit did not start (fallBackFromUnit).

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/bridgeproc"
	"github.com/onebox-faas/faas/pkg/bridgeregistry"
	"github.com/onebox-faas/faas/pkg/sdunit"
)

const (
	instanceBridgeUnitEnv     = "FAAS_INSTANCE_BRIDGE_UNIT"
	instanceBridgeUnitPrefix  = "faas-ibridge-"
	instanceBridgeUnitPattern = instanceBridgeUnitPrefix + "*.service"
	instanceBridgeSlice       = "faas-tenant-ibridge.slice"
	// instanceBridgeStopTimeout bounds a unit stop: TimeoutStopSec, then
	// SIGKILL, then systemd's unload.
	instanceBridgeStopTimeout = streamBridgeShutdownTimeout + 5*time.Second
	// instanceBridgeStartTimeout bounds the D-Bus start of one unit; the
	// socket readiness wait follows it.
	instanceBridgeStartTimeout = 10 * time.Second
)

// netnsRunDir holds the named network namespace bindings (ip netns).
var netnsRunDir = "/run/netns"

// InstanceBridgeUnitsEnabled reports whether instance bridges run as
// systemd units. It needs the v2 persistent bridge.
func InstanceBridgeUnitsEnabled() bool {
	return os.Getenv(instanceBridgeUnitEnv) == "1" && currentStreamBridgeVersion() == "v2" && persistentStreamBridgeEnabled()
}

var unitInstanceRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,200}$`)

// bridgeUnitName names a new run of an instance's bridge. The generation
// keeps a run whose stop is still settling from blocking the next start.
func bridgeUnitName(instance string) (string, error) {
	if !unitInstanceRe.MatchString(instance) {
		return "", fmt.Errorf("instance %q cannot name a unit", instance)
	}
	var gen [4]byte
	if _, err := rand.Read(gen[:]); err != nil {
		return "", fmt.Errorf("bridge unit generation: %w", err)
	}
	return instanceBridgeUnitPrefix + instance + "-" + hex.EncodeToString(gen[:]) + ".service", nil
}

// bridgeUnitInstance returns the instance a bridge unit name belongs to.
func bridgeUnitInstance(name string) (string, bool) {
	rest, ok := strings.CutPrefix(name, instanceBridgeUnitPrefix)
	if !ok {
		return "", false
	}
	rest, ok = strings.CutSuffix(rest, ".service")
	if !ok {
		return "", false
	}
	i := strings.LastIndexByte(rest, '-')
	if i <= 0 || len(rest)-i-1 != 8 || !unitInstanceRe.MatchString(rest[:i]) {
		return "", false
	}
	if _, err := hex.DecodeString(rest[i+1:]); err != nil {
		return "", false
	}
	return rest[:i], true
}

// bridgeUnit is the run of an instance's bridge that an entry uses.
type bridgeUnit struct {
	name string
	unit sdunit.Unit
	proc unitProcess
	// appProtocol is the app protocol the bridge was started for; adoption
	// restores the entry's start parameters from it.
	appProtocol string
	// recorded: the run is in the instance's adoption record. Guarded by
	// the manager's mu.
	recorded bool
}

// unitProcess is the bridge unit's main process, held by a pidfd so its
// liveness check cannot hit a reused pid.
type unitProcess interface {
	alive() bool
	close()
}

// unitProcessOpener opens the unit's main process and proves it is the
// unit's (its cgroup) and in the instance's namespace.
type unitProcessOpener func(u sdunit.Unit, netnsPath string) (unitProcess, error)

// useUnit reports whether entry's bridge runs as a unit: a namespace bridge
// with a bridge uid, with units switched on.
func (m *streamBridgeManager) useUnit(entry *streamBridgeEntry) bool {
	return m.unitsEnabled() && entry.identity.unprivileged() && entry.target == nil && entry.netns != ""
}

// unitManager returns the systemd connection, opening it on first use and
// again after the bus dropped it.
func (m *streamBridgeManager) unitManager(ctx context.Context) (sdunit.Manager, error) {
	m.unitMu.Lock()
	defer m.unitMu.Unlock()
	if c, ok := m.units.(interface{ Connected() bool }); ok && !c.Connected() {
		_ = m.units.Close()
		m.units = nil
	}
	if m.units == nil {
		units, err := m.connectUnits(ctx)
		if err != nil {
			return nil, err
		}
		m.units = units
	}
	return m.units, nil
}

func connectSystemd(ctx context.Context) (sdunit.Manager, error) { return sdunit.Connect(ctx) }

// bridgeService is the unit definition for entry's bridge.
func bridgeService(entry *streamBridgeEntry, bridgePath, netnsPath, guestIP string, port uint32, deadline string, env []string) sdunit.Service {
	// No parent pid: the unit must not die with vmmd. systemd's User=
	// refuses a uid with no account, and bridge uids have none, so the unit
	// starts the bridge as root holding only CAP_SETUID and CAP_SETGID; the
	// bridge drops to its uid before it reads anything and then verifies
	// every uid and that it holds no capability (pkg/bridgeproc).
	uid := strconv.Itoa(entry.identity.uid)
	base := []string{bridgeEnvPATH, bridgeproc.DropToUIDEnv + "=" + uid, bridgeproc.ExpectUIDEnv + "=" + uid}
	return sdunit.Service{
		Description:             "onebox-faas instance bridge " + entry.instance,
		ExecStart:               []string{bridgePath, entry.socket, guestIP, strconv.FormatUint(uint64(port), 10), deadline},
		Environment:             append(base, env...),
		Capabilities:            sdunit.CapSetUID | sdunit.CapSetGID,
		NetworkNamespacePath:    netnsPath,
		Slice:                   instanceBridgeSlice,
		MemoryMaxBytes:          api.InstanceBridgeMemoryMaxMB << 20,
		TasksMax:                api.InstanceBridgeTasksMax,
		LimitNOFILE:             2*api.InstanceBridgeMaxConnections + 64,
		ReadWritePaths:          []string{filepath.Dir(entry.socket)},
		IPAddressAllow:          []netip.Prefix{netip.PrefixFrom(netip.MustParseAddr(guestIP), 32)},
		RestrictAddressFamilies: []string{"AF_UNIX", "AF_INET"},
		TimeoutStop:             streamBridgeShutdownTimeout,
	}
}

// systemdNetnsPath names the namespace binding at path so that PID 1 can
// open it. faas-vmmd.service's sandbox (ProtectSystem=strict and the rest)
// gives vmmd its own mount namespace, a slave of the host's: the namespace
// `ip netns add` mounts at /run/netns/<name>, or adoption re-anchors there,
// never reaches PID 1, which opens the empty placeholder file and fails the
// unit (EINVAL, 225/NETWORK; the rc.305 canary). /proc/<vmmd>/root resolves
// the path in vmmd's mount namespace, where the binding is.
func systemdNetnsPath(path string) string {
	return filepath.Join("/proc", strconv.Itoa(os.Getpid()), "root", path)
}

// startUnitBridge starts entry's bridge as a unit and connects to it.
func (m *streamBridgeManager) startUnitBridge(ctx context.Context, entry *streamBridgeEntry, bridgePath, netnsName, guestIP string, port uint32, deadline string, env []string, appProtocol string) error {
	if err := m.startEntryUnit(ctx, entry, bridgePath, netnsName, guestIP, port, deadline, env, appProtocol); err != nil {
		return err
	}
	if err := m.waitSocket(entry.socket, streamBridgeSocketReadyTimeout); err != nil {
		return fmt.Errorf("stream bridge socket not ready: %w", err)
	}
	if !entry.alive() {
		return fmt.Errorf("instance bridge unit %s exited before becoming ready", entry.unit.name)
	}
	// Before the registry names the bridge. A socket left unshared only keeps
	// forwardd out: vmmd goes on forwarding.
	if err := entry.identity.shareDataSocket(entry.socket); err != nil {
		m.log.Warn("vmmd: instance bridge not shared with forwardd", "instance", entry.instance, "err", err)
	}
	if err := m.connectEntry(entry); err != nil {
		return err
	}
	m.connectControl(ctx, entry)
	m.recordUnit(entry)
	return nil
}

// fallBackFromUnit stops the unit of a bridge that failed to start and
// reports whether entry should start as a process instead. A failed unit
// start fails neither the wake nor the request (ADR §2 slice 1c,
// bridge_start_failed): the bridge runs as vmmd's child, as before units,
// and the instance's next bridge start tries a unit again. An entry closed
// meanwhile (park, shutdown) starts nothing.
func (m *streamBridgeManager) fallBackFromUnit(ctx context.Context, entry *streamBridgeEntry, err error) bool {
	if entry.unit != nil {
		m.stopEntryUnit(ctx, entry)
		entry.unit = nil
	}
	m.mu.Lock()
	closed := entry.closed || m.closed
	m.mu.Unlock()
	if closed || ctx.Err() != nil {
		return false
	}
	m.log.Warn("vmmd: instance bridge unit failed; starting the bridge as a process",
		"instance", entry.instance, "reason", "bridge_start_failed", "err", err)
	return true
}

// startEntryUnit starts entry's bridge as a unit in the namespace bound at
// netnsRunDir/netnsName.
func (m *streamBridgeManager) startEntryUnit(ctx context.Context, entry *streamBridgeEntry, bridgePath, netnsName, guestIP string, port uint32, deadline string, env []string, appProtocol string) error {
	if err := entry.identity.prepareSocketDir(entry.socket); err != nil {
		return fmt.Errorf("stream bridge socket: %w", err)
	}
	shared, err := entry.identity.shareSocketDir(entry.socket)
	if err != nil {
		return fmt.Errorf("stream bridge socket: %w", err)
	}
	env = append(env[:len(env):len(env)], shared...)
	netnsPath := filepath.Join(netnsRunDir, netnsName)
	info, err := os.Lstat(netnsPath)
	if err != nil {
		return fmt.Errorf("instance bridge netns: %w", err)
	}
	if info.Mode()&(os.ModeSymlink|os.ModeDir) != 0 {
		return fmt.Errorf("instance bridge netns %s is not a namespace binding", netnsPath)
	}
	name, err := bridgeUnitName(entry.instance)
	if err != nil {
		return err
	}
	units, err := m.unitManager(ctx)
	if err != nil {
		return fmt.Errorf("instance bridge unit: %w", err)
	}
	startCtx, cancel := context.WithTimeout(ctx, instanceBridgeStartTimeout)
	defer cancel()
	env = append(env[:len(env):len(env)], bridgeControlEnv(entry)...)
	u, err := units.StartService(startCtx, name, bridgeService(entry, bridgePath, systemdNetnsPath(netnsPath), guestIP, port, deadline, env))
	if err == nil {
		var proc unitProcess
		if proc, err = m.openUnitProcess(u, netnsPath); err == nil {
			entry.unit = &bridgeUnit{name: name, unit: u, proc: proc, appProtocol: appProtocol}
			return nil
		}
	}
	// A start cut short may still bring the unit up: never leave it.
	m.stopUnitName(context.WithoutCancel(ctx), name)
	return fmt.Errorf("instance bridge unit %s: %w", name, err)
}

func (m *streamBridgeManager) stopUnitName(ctx context.Context, name string) {
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), instanceBridgeStopTimeout)
	defer cancel()
	units, err := m.unitManager(stopCtx)
	if err == nil {
		err = units.Stop(stopCtx, name)
	}
	if err != nil {
		m.log.Warn("vmmd: instance bridge unit stop failed", "unit", name, "err", err)
	}
}

// stopEntryUnit stops entry's unit, waits until it is unloaded and drops
// its adoption record.
func (m *streamBridgeManager) stopEntryUnit(ctx context.Context, entry *streamBridgeEntry) {
	u := entry.unit
	m.stopUnitName(ctx, u.name)
	u.proc.close()
	if m.journal != nil {
		m.journal.ForgetInstanceBridge(entry.instance, u.name)
	}
}

// removeStaleSocketDirs removes the bridge socket directories no entry
// uses. Each bridge run has its own directory, so a unit stopped at startup
// leaves one behind. Call it only before serving: every unprivileged
// namespace bridge then is either an entry or stopped.
func (m *streamBridgeManager) removeStaleSocketDirs() {
	keep := map[string]bool{}
	m.mu.Lock()
	for _, entry := range m.entries {
		keep[filepath.Dir(entry.socket)] = true
	}
	m.mu.Unlock()
	if ensureBridgeRunRoot() != nil {
		return
	}
	dirs, err := os.ReadDir(bridgeRunRoot)
	if err != nil {
		return
	}
	for _, d := range dirs {
		dir := filepath.Join(bridgeRunRoot, d.Name())
		// Registry directories are vmmd's own; the registry pass prunes
		// them (bridge_registry.go).
		if !keep[dir] && !bridgeregistry.IsRegistryDir(dir) {
			// A bridge uid owned it; RemoveAll does not follow its symlinks.
			_ = os.RemoveAll(dir)
		}
	}
}

// sameNamespace reports whether the namespace binding at path is the one
// the process pid runs in.
func sameNamespace(path string, pid int) bool {
	var want, got syscall.Stat_t
	if syscall.Stat(path, &want) != nil || syscall.Stat(fmt.Sprintf("/proc/%d/ns/net", pid), &got) != nil {
		return false
	}
	return want.Dev == got.Dev && want.Ino == got.Ino
}

// instanceBridgeSliceDir is faas-tenant-ibridge.slice's cgroup. A variable
// so tests can point it at a temporary directory.
var instanceBridgeSliceDir = "/sys/fs/cgroup/faas.slice/faas-tenant.slice/" + instanceBridgeSlice

// instanceBridgeResidentBytes is the memory every bridge unit on the node
// holds (ADR §2 "Memory", the ADR-909 amendment). A slice systemd has not
// created yet holds no bridge.
func instanceBridgeResidentBytes() (int64, bool) {
	raw, err := os.ReadFile(filepath.Join(instanceBridgeSliceDir, "memory.current"))
	if errors.Is(err, os.ErrNotExist) {
		return 0, true
	}
	if err != nil {
		return 0, false
	}
	v, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	return v, err == nil && v >= 0
}
