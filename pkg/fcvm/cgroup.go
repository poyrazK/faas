package fcvm

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// startupCPUProfile describes the temporary host-side CPU allowance used
// while an app microVM cold boots or restores and the sustained allowance
// restored before the instance can be published as ready. Both values are
// effective millicores; ConfiguredMillicores resolves the legacy zero value
// to the plan ceiling.
type startupCPUProfile struct {
	StartupMillicores    int
	ConfiguredMillicores int
}

// shouldApplyStartupCPUBoost centralizes the lifecycle and opt-out checks
// shared by cold boots and snapshot restores. An unset opt-out stays false so
// legacy and newly-created deployments retain the existing boost.
func shouldApplyStartupCPUBoost(lease Lease, eligible bool) bool {
	// An uncapped VM already has every CPU a boost could lend
	// (ADR-20261109172421).
	return eligible && !lease.IsBuilder && lease.Plan.Valid() && !lease.DisableStartupCPUBoost && !leaseUncappedAt(lease, lease.CPUMillicores)
}

// leaseUncappedAt reports whether an app lease runs without a CPU quota at a
// given ceiling. An uncapped lease (ADR-20261109172421) drops the quota only
// at the app default ceiling; an app that chose 250 or 500 millicores keeps
// that as its cap, at boot and after a live policy update.
func leaseUncappedAt(l Lease, cpuMillicores int) bool {
	return l.CPUUncapped && !l.Networkless && !l.IsBuilder &&
		(cpuMillicores <= 0 || cpuMillicores >= api.DefaultAppCPUMillicores)
}

// cpuMaxPeriodUS is the cpu.max period vmmd writes for every VM
// (ADR-20261109172421). It replaced the per-plan periods (100 ms to 1 s),
// whose quotas all granted one core per period.
const cpuMaxPeriodUS = 100_000

// wakeLeaseCPU is the cpu.weight and quota rule of a woken VM; nothing in it
// depends on the plan (ADR-20261109172421 step 6.3). Every VM but a builder
// gets the weight schedd sent, else its memory's. An app instance runs
// without a quota at the app default ceiling whatever its scheduler sent.
// Execution guests (agent runs, data repair, function executions) keep their
// quotas. Builders keep their own rules, as does a request without a memory
// size, which cannot boot.
func wakeLeaseCPU(req WakeRequest, builder bool) (weight int, uncapped bool) {
	if builder || req.MemSizeMiB <= 0 {
		return req.CPUWeight, req.CPUUncapped
	}
	weight = req.CPUWeight
	if weight <= 0 {
		weight = api.SizeCPUWeight(req.MemSizeMiB)
	}
	if req.ExecutionOnly {
		// A sandbox session yields CPU to the apps it shares the node with
		// (ADR-20261205174347 amendment 2).
		if req.sandboxID != "" && req.CPUWeight <= 0 {
			weight = api.SandboxCPUWeight(req.MemSizeMiB)
		}
		return weight, req.CPUUncapped
	}
	return weight, true
}

// liveAppCPUMax is the cpu.max an app lease runs with at a ceiling pushed by
// a live CPU policy update.
func liveAppCPUMax(l Lease, cpuMillicores int) (string, error) {
	if leaseUncappedAt(l, cpuMillicores) {
		return uncappedCPUMax(), nil
	}
	return appCPUMax(l.Plan, cpuMillicores)
}

// resolveStartupCPUProfile grants one host CPU while an app cold boots or
// restores. The customer-selected sustained quota (one core when unset) is
// returned separately so the caller can restore it after readiness and
// before routing. plan only bounds a whole-core ceiling above one core
// (ADR-20261101160231).
func resolveStartupCPUProfile(plan api.Plan, configuredMillicores int) (startupCPUProfile, error) {
	if configuredMillicores != 0 && !api.ValidAppCPUCeilingMillicores(plan, configuredMillicores) {
		return startupCPUProfile{}, fmt.Errorf("fcvm: cgroup: invalid cpu_millicores %d", configuredMillicores)
	}
	configured := configuredMillicores
	if configured == 0 {
		configured = api.DefaultAppCPUMillicores
	}
	// The startup boost never lowers an instance below its sustained ceiling.
	startup := max(api.DefaultAppCPUMillicores, configured)
	return startupCPUProfile{StartupMillicores: startup, ConfiguredMillicores: configured}, nil
}

// cgroupRoot is the canonical cgroup v2 unified mount (spec §3 ADR-008:
// cgroups v1 must be off). Package-level (not const) so cgroup_test.go
// can substitute t.TempDir() under a t.Cleanup. Production callers
// never touch this — they read /sys/fs/cgroup directly.
var cgroupRoot = "/sys/fs/cgroup"

// writePlanCgroup sets memory.max and cpu.max on the per-VM cgroup
// scope jailer creates during Boot/Restore (--parent-cgroup
// `faas-tenant.slice/<plan-slice>` with `jailer --cgroup cpu.weight=N`).
//
// Spec §4.4 line 137: "cgroup v2 scope faas-tenant.slice/{instance}
// with memory.max = plan_mb + 8 MB". Issue #301 / ADR-044 extends
// the hierarchy to 3 levels (`faas-tenant.slice/<plan-slice>/<instance>`)
// so the kernel can enforce per-plan cpu.weight + cpu.max quotas;
// the scope name still equals the Lease.Instance verbatim — see
// PerInstanceScope for the lockstep definition.
//
// The +8 MB is the per-VM overhead accounted for by
// api.PerVMOverheadMB (pkg/api/limits.go). The fence itself sits a further
// api.AppVMHeadroomMB above it (ADR-20261116191801): a cold-booting guest
// fills its RAM and Firecracker's own pages did not fit in 8 MB.
//
// Note: the original spec text used `vm-{instance}.scope`; jailer
// v1.7's --id validator rejects '.' (panic: "Invalid char (.) at
// position N"), so we use the bare instance name and rely on the
// filter in pkg/fcvm/leakcheck/residentbytes.go to exclude
// systemd-installed siblings (init.scope, user.slice, etc.).
//
// The scope MUST already exist by the time this runs: Manager.Wake
// calls writePlanCgroup only after bringUp returns successfully, and
// bringUp blocks on firecracker readiness (which means jailer has
// already joined the scope). If the scope is absent, the IsNotExist
// branch produces a clear diagnostic that names the missing scope —
// distinct from a generic permission failure, so on-metal diagnosis
// doesn't waste time guessing.
//
// Both writes are naturally idempotent: cgroupv2 accepts a new
// memory.max / cpu.max with the same value as a no-op. Snapshot-restore
// Wake can call this on every wake without a separate reset (unlike tc
// qdisc, which collides).
//
// cpu.max is a direct file write (not a jailer --cgroup arg) because
// jailer v1.7 only exposes cpu.weight and memory.max through --cgroup;
// the quota must land in cpu.max so the kernel enforces it.
//
// A zero CPU value is accepted for legacy callers and resolves to the plan
// quota. cpu.max comes from leaseCPUMax, the same value the lease's fence
// records, so an agent run's whole vCPUs (ADR-20261027090014 §3) are written as well
// as tracked.
func writeLeaseCgroup(l Lease, planMB int) error {
	if planMB < 1 {
		return fmt.Errorf("fcvm: cgroup: planMB %d < 1", planMB)
	}
	if !l.Plan.Valid() {
		return fmt.Errorf("fcvm: cgroup: invalid plan %q (issue #301 / ADR-044)", l.Plan)
	}
	cpuMax, err := leaseCPUMax(l)
	if err != nil {
		return err
	}
	return writeCgroupValuesAt(tenantCgroupParent(l), l.Instance, planMB, cpuMax)
}

// perInstanceControllers are the cgroup v2 controllers a per-VM scope needs.
//
// memory is the §11 ship-blocking fence (memory.max = plan + 8 MB), cpu
// carries the per-plan quota (ADR-044), and pids bounds fork storms.
var perInstanceControllers = []string{"memory", "cpu", "pids"}

// ensureSubtreeControllers enables the controllers a per-VM scope needs in the
// PARENT slice's cgroup.subtree_control.
//
// In cgroup v2 a child cgroup only gets a controller's interface files when
// its parent lists that controller in cgroup.subtree_control. jailer creates
// the per-instance cgroup directory, but nothing enabled the controllers on
// the per-plan tenant slices: `systemd_slices` deliberately sets only
// CPUWeight on faas-tenant-<plan>.slice, and systemd only propagates a
// controller when a child *unit* needs it — the per-VM scopes are created by
// jailer, not by systemd, so it never does.
//
// Observed on the production fleet:
//
//	faas-tenant-scale.slice  controllers=[cpu memory pids] subtree_control=[]
//
// Every per-instance cgroup therefore contained only cgroup.* and *.pressure
// files. No memory.max existed at all, so the §11 per-VM fence was silently
// absent, and vmmd's write failed with a misleading "permission denied"
// (open(2) on a nonexistent cgroupfs file cannot create it). That broke
// migration's snapshot widen, so a graceful drain never emptied a node and no
// rolling compute rollout could complete.
//
// Enabling a controller is idempotent and only legal for controllers the
// parent itself has available, so intersect with cgroup.controllers first. A
// newly enabled controller immediately materialises its files in existing
// children, so this also repairs scopes that jailer already created.
func ensureSubtreeControllers(parentAbs string, want []string) error {
	available, err := readCgroupSet(filepath.Join(parentAbs, "cgroup.controllers"))
	if err != nil {
		if os.IsNotExist(err) {
			// Not a cgroup2 hierarchy: the pure-Go test tier and the Lima
			// shim point cgroupRoot at a plain directory. Enabling nothing is
			// correct there. Do NOT soften the caller's own write — if a real
			// host is missing memory.max, that write still fails loudly and
			// names the exact path.
			return nil
		}
		return fmt.Errorf("fcvm: cgroup: read controllers for %s: %w", parentAbs, err)
	}
	enabled, err := readCgroupSet(filepath.Join(parentAbs, "cgroup.subtree_control"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("fcvm: cgroup: read subtree_control for %s: %w", parentAbs, err)
	}
	path := filepath.Join(parentAbs, "cgroup.subtree_control")
	for _, c := range want {
		if enabled[c] || !available[c] {
			continue
		}
		// One controller per write: the kernel applies a multi-token body
		// atomically, so a single unsupported token would reject the whole
		// batch and leave the usable ones disabled.
		if err := os.WriteFile(path, []byte("+"+c+"\n"), 0o644); err != nil {
			return fmt.Errorf("fcvm: cgroup: enable %s in %s: %w", c, path, err)
		}
	}
	return nil
}

// EnsureCgroupParentControllers enables the per-VM controllers (memory, cpu,
// pids) on parent, a path relative to the cgroup v2 mount, so the scopes
// jailer creates under it get memory.max. Database VMs use their own parent
// slice and call this before their first boot (ADR-1027).
func EnsureCgroupParentControllers(parent string) error {
	return ensureSubtreeControllers(filepath.Join(cgroupRoot, parent), perInstanceControllers)
}

// readCgroupSet reads a whitespace-separated cgroup pseudo-file into a set.
// A missing file is reported as an error by the callers above, which is the
// honest outcome: the parent slice must exist before a VM lands under it.
func readCgroupSet(path string) (map[string]bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, 4)
	for _, f := range strings.Fields(string(raw)) {
		out[f] = true
	}
	return out, nil
}

func writeCgroupValuesAt(parent, instance string, planMB int, cpuMax string) error {
	scope := filepath.Join(cgroupRoot, parent, PerInstanceScope(instance))
	if err := ensureSubtreeControllers(filepath.Join(cgroupRoot, parent), perInstanceControllers); err != nil {
		return err
	}
	if err := writeMemoryMaxTo(scope, planMB); err != nil {
		return err
	}
	if err := writeCPUMaxValueTo(scope, cpuMax); err != nil {
		return err
	}
	// A running guest never swaps (ADR-906 decision 6); only a frozen one
	// may, and only to memory-only swap (frozen_swap.go).
	if swapMaxSupported(scope) {
		if err := writeSwapMax(scope, swapClosed); err != nil {
			return err
		}
	}
	return nil
}

// builderCPUMax is the builder VM cpu.max: two full CPUs.
const builderCPUMax = "200000 100000"

// writeBuildCgroup applies the dedicated builder VM fence. Build VMs are
// fixed at 2 vCPU / 2048 MiB by the build contract, so their CPU quota is
// independent of the owning account's tenant plan quota.
func writeBuildCgroup(parent, instance string, planMB int) error {
	if planMB < 1 {
		return fmt.Errorf("fcvm: cgroup: builder planMB %d < 1", planMB)
	}
	if err := ensureSubtreeControllers(filepath.Join(cgroupRoot, parent), perInstanceControllers); err != nil {
		return err
	}
	scope := filepath.Join(cgroupRoot, parent, PerInstanceScope(instance))
	if err := writeMemoryMaxAt(scope, api.BuilderMemoryMaxMB(planMB)); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(scope, "cpu.max"), []byte(builderCPUMax+"\n"), 0o644); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("fcvm: cgroup: builder scope %s missing: %w", scope, err)
		}
		return fmt.Errorf("fcvm: cgroup: write builder cpu.max: %w", err)
	}
	return nil
}

func writeMemoryMaxAt(scope string, memoryMB int) error {
	if memoryMB < 1 {
		return fmt.Errorf("fcvm: cgroup: memoryMB %d < 1", memoryMB)
	}
	bytes := int64(memoryMB) << 20
	path := filepath.Join(scope, "memory.max")
	body := fmt.Sprintf("%d\n", bytes)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("fcvm: cgroup: scope %s missing (jailer did not create it): %w", scope, err)
		}
		return fmt.Errorf("fcvm: cgroup: write %s: %w", path, err)
	}
	return nil
}

// writeMemoryMaxTo writes memory.max (in bytes) into the given
// fully-resolved scope path. Idempotent. Public so the cgroup unit
// test can exercise it directly without spinning up a Manager.
func writeMemoryMaxTo(scope string, planMB int) error {
	return writeMemoryMaxAt(scope, api.AppVMMemoryMaxMB(planMB))
}

// snapshotMemoryLimits returns the VM scope with its ordinary memory.max and
// the widened limit used while a full snapshot is written, both in MiB.
func snapshotMemoryLimits(l Lease) (scope string, ordinaryMB, widenedMB int) {
	if l.IsBuilder {
		return filepath.Join(cgroupRoot, builderCgroupParent(l), PerInstanceScope(l.Instance)),
			api.BuilderMemoryMaxMB(l.MemoryMaxMiB), api.BuilderSnapshotMemoryMaxMB(l.MemoryMaxMiB)
	}
	return filepath.Join(cgroupRoot, tenantCgroupParent(l), PerInstanceScope(l.Instance)),
		api.AppVMMemoryMaxMB(l.MemoryMaxMiB), api.SnapshotMemoryMaxMB(l.MemoryMaxMiB)
}

// widenSnapshotMemoryCgroup temporarily raises the VM's host-side memory.max
// while Firecracker materialises a full snapshot. A normal app VM needs
// bookkeeping and copy-on-write headroom. A builder needs room for a second
// ramMB charge because Firecracker writes its full memory file into the jail
// tmpfs while the guest memory remains resident.
//
// The returned restore function is deliberately explicit: callers must keep
// the widened limit for the complete snapshot/export operation, then restore
// the ordinary per-VM fence before the VM resumes or is destroyed.
func widenSnapshotMemoryCgroup(l Lease) (func() error, error) {
	if l.MemoryMaxMiB < 1 {
		// Zero memory is the legacy lease shape used by older unit-only callers.
		return func() error { return nil }, nil
	}

	scope, original, snapshotLimit := snapshotMemoryLimits(l)
	// An instance created before the controllers were enabled has no
	// memory.max at all. Repair the parent first so a pre-existing VM can
	// still be migrated rather than pinning its node forever.
	if err := ensureSubtreeControllers(filepath.Dir(scope), perInstanceControllers); err != nil {
		return nil, fmt.Errorf("fcvm: widen snapshot memory.max for %s: %w", l.Instance, err)
	}
	if err := writeMemoryMaxAt(scope, snapshotLimit); err != nil {
		return nil, fmt.Errorf("fcvm: widen snapshot memory.max for %s: %w", l.Instance, err)
	}
	// A VM's memory.high sits just below memory.max (setVMMemoryHigh);
	// left there it would throttle the capture the widened max makes room
	// for, so it widens and comes back with it.
	high, highSet := readMemoryHigh(scope)
	if highSet {
		if err := writeMemoryHighAt(scope, (int64(snapshotLimit)-vmMemoryHighGapMB)<<20); err != nil {
			return nil, errors.Join(fmt.Errorf("fcvm: widen snapshot memory.high for %s: %w", l.Instance, err),
				writeMemoryMaxAt(scope, original))
		}
	}

	return func() error {
		if err := writeMemoryMaxAt(scope, original); err != nil {
			return fmt.Errorf("fcvm: restore snapshot memory.max for %s: %w", l.Instance, err)
		}
		if highSet {
			if err := writeMemoryHighAt(scope, high); err != nil {
				return fmt.Errorf("fcvm: restore snapshot memory.high for %s: %w", l.Instance, err)
			}
		}
		return nil
	}, nil
}

// leaseCPUMax returns the cpu.max value for a VM lease. An agent run's
// networkless VM, and a networked sandbox session VM, are sized in whole
// vCPUs (ADR-20261027090014 §3), beyond the app CPU tiers; every other lease
// keeps the app rules.
func leaseCPUMax(l Lease) (string, error) {
	if leaseUncappedAt(l, l.CPUMillicores) {
		return uncappedCPUMax(), nil
	}
	if !l.Networkless && !l.AgentSized || l.CPUMillicores <= api.DefaultAppCPUMillicores || !api.ValidAgentRunCPUMillicores(l.CPUMillicores) {
		return appCPUMax(l.Plan, l.CPUMillicores)
	}
	return fmt.Sprintf("%d %d", l.CPUMillicores*cpuMaxPeriodUS/1000, cpuMaxPeriodUS), nil
}

// uncappedCPUMax is the cpu.max of an app VM without a quota: it may use any
// idle host CPU up to its vCPUs (ADR-20261109172421).
func uncappedCPUMax() string {
	return fmt.Sprintf("max %d", cpuMaxPeriodUS)
}

// appCPUMax returns the cpu.max value ("<quota> <period>") for an app VM, a
// job or an execution guest: cpuMillicores, or one core when it is zero
// (ADR-20261109172421; the plan's cpu.max was one core on every plan). plan
// only bounds a whole-core ceiling above one core (ADR-20261101160231).
func appCPUMax(plan api.Plan, cpuMillicores int) (string, error) {
	quota := api.DefaultAppCPUMillicores * cpuMaxPeriodUS / 1000
	if cpuMillicores > 0 {
		if !api.ValidAppCPUCeilingMillicores(plan, cpuMillicores) {
			return "", fmt.Errorf("fcvm: cgroup: invalid cpu_millicores %d", cpuMillicores)
		}
		quota = cpuMillicores * cpuMaxPeriodUS / 1000
	}
	return fmt.Sprintf("%d %d", quota, cpuMaxPeriodUS), nil
}

// writeAppCPUMaxTo writes cpu.max (in microseconds) into the given
// fully-resolved scope path. Idempotent. Same Newline-terminated
// format as systemd-run — matches the kernel parser's expectation.
//
// cpu.max format is "<quota> <period>" microseconds. An empty plan
// row would write "0 100000" which the kernel treats as "no quota"
// (an unconstrained slice); we validate the plan above so this
// branch is unreachable in production.
func writeAppCPUMaxTo(scope string, plan api.Plan, cpuMillicores int) error {
	value, err := appCPUMax(plan, cpuMillicores)
	if err != nil {
		return err
	}
	return writeCPUMaxValueTo(scope, value)
}

func writeCPUMaxValueTo(scope, value string) error {
	path := filepath.Join(scope, "cpu.max")
	if err := os.WriteFile(path, []byte(value+"\n"), 0o644); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("fcvm: cgroup: scope %s missing (jailer did not create it): %w", scope, err)
		}
		return fmt.Errorf("fcvm: cgroup: write %s: %w", path, err)
	}
	return nil
}

// writeMemoryMax is the legacy single-field writer kept so the
// cgroup_test.go unit tests can call the old signature without
// routing through a plan. It writes ONLY memory.max — cpu.max is
// the per-plan enforcement (issue #301 / ADR-044) and the legacy
// callers never had a plan to pass. New callers must use
// writePlanCgroup for the production path; this legacy shim
// exists for the unit-test surface only. The scope path uses the
// legacy 2-level parent (ParentCgroupRoot directly, no plan slice)
// to match what the pre-issue-301 unit tests assert.
func writeMemoryMax(instance string, planMB int) error {
	if planMB < 1 {
		return fmt.Errorf("fcvm: cgroup: planMB %d < 1", planMB)
	}
	scope := filepath.Join(cgroupRoot, ParentCgroupRoot, PerInstanceScope(instance))
	return writeMemoryMaxTo(scope, planMB)
}

// writeWorkloadCgroup (issue #463 / ADR-069 / PR-B) creates a child
// cgroup scope under the per-instance scope with optional memory.max
// and cpu.max limits. The parent scope's limits stay at the plan
// ceiling (writePlanCgroup wrote them); the kernel evaluates the
// innermost effective limits, so a sidecar child that hits either
// cap is contained while the main workload's child stays untouched.
//
// The child scope is a leaf — no processes are fork'd into it (the
// firecracker process remains in the parent scope set by jailer,
// and the guest's in-VM processes run inside the guest's own
// cgroup namespace which is invisible to the host). The leaf
// exists to enforce a defense-in-depth cap on the host-side
// firecracker process and to track per-workload memory events
// (memory.failcnt, memory.events) for triage. The AC #4 "sidecar
// OOM doesn't kill main" guarantee is primarily enforced inside
// the guest by guest-init's per-workload cgroup partition
// (guest/init/cgroup_partition_linux.go — wires mountCgroup2,
// partitionInto, placeIntoLeaf, and the per-workload
// memory.max + cgroup.procs writes; see also
// docs/adr/069-sidecar-containers-init-metrics-hard-cap-2.md).
// The host-side leaf is a second line of defense that matters
// when the host-side firecracker process itself runs away.
//
// workloadName is the leaf directory name (e.g. "main",
// "metrics", "logger"); we don't allow "/" or ".." in the name
// because the path is constructed by filepath.Join and any
// traversal would escape the parent scope. The defense is a
// simple reject — there's no benign caller that needs a path
// separator in a workload name.
//
// cpu.max uses the standard 100ms cgroup period. A millicore value
// is converted to a quota against that period (250m = 25000us),
// preserving the requested fraction of one host CPU independently
// of the parent plan's period.
//
// Idempotent: the same workloadName + limits pair produces a
// no-op write. The scope path is removed by vmm.Kill's
// os.RemoveAll(scopePath) on the parent, which cascades to
// children (Parent's cgroup.procs is empty once firecracker is
// reaped, so the kernel allows the child leaves to be removed).
// The leaf may sit unattached for a few hundred ms during Kill;
// that's fine — leakcheck is gate-time, not real-time.
func writeWorkloadCgroup(parentScope, workloadName string, ramMB int, cpuMillicoresOpt ...int) error {
	if workloadName == "" {
		return fmt.Errorf("fcvm: cgroup: workload name empty")
	}
	if strings.ContainsAny(workloadName, "/\\") || workloadName == "." || workloadName == ".." {
		return fmt.Errorf("fcvm: cgroup: workload name %q contains path separator", workloadName)
	}
	if ramMB < 0 {
		return fmt.Errorf("fcvm: cgroup: workload %q ramMB %d < 0", workloadName, ramMB)
	}
	cpuMillicores := 0
	if len(cpuMillicoresOpt) > 0 {
		cpuMillicores = cpuMillicoresOpt[0]
	}
	if cpuMillicores < 0 || (cpuMillicores != 0 && !api.ValidAnyAppCPUCeilingMillicores(cpuMillicores)) {
		return fmt.Errorf("fcvm: cgroup: workload %q invalid cpu_millicores %d", workloadName, cpuMillicores)
	}
	if ramMB == 0 && cpuMillicores == 0 {
		return fmt.Errorf("fcvm: cgroup: workload %q has no memory or CPU limit", workloadName)
	}
	childScope := filepath.Join(parentScope, workloadName)
	if err := os.MkdirAll(childScope, 0o755); err != nil {
		return fmt.Errorf("fcvm: cgroup: mkdir %s: %w", childScope, err)
	}
	if ramMB > 0 {
		// Write memory.max directly (NOT via writeMemoryMaxTo). The
		// latter wraps input through BillableRAMMB which adds the
		// +8 MB per-VM overhead; that overhead is allocated ONLY on
		// the parent scope (it's the host-side firecracker process
		// overhead, not a per-workload surcharge).
		bytes := int64(ramMB) << 20
		path := filepath.Join(childScope, "memory.max")
		body := fmt.Sprintf("%d\n", bytes)
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			if os.IsNotExist(err) {
				return fmt.Errorf("fcvm: cgroup: child scope %s missing: %w", childScope, err)
			}
			return fmt.Errorf("fcvm: cgroup: write %s: %w", path, err)
		}
	} else {
		// A reused leaf may still carry a previous RAM override. Reset
		// it to the parent limit when the new workload inherits RAM.
		path := filepath.Join(childScope, "memory.max")
		if _, err := os.Stat(path); err == nil {
			if err := os.WriteFile(path, []byte("max\n"), 0o644); err != nil {
				return fmt.Errorf("fcvm: cgroup: reset %s: %w", path, err)
			}
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("fcvm: cgroup: stat %s: %w", path, err)
		}
	}
	cpuPath := filepath.Join(childScope, "cpu.max")
	if cpuMillicores > 0 {
		const periodUS = 100_000
		quotaUS := cpuMillicores * periodUS / 1000
		body := fmt.Sprintf("%d %d\n", quotaUS, periodUS)
		if err := os.WriteFile(cpuPath, []byte(body), 0o644); err != nil {
			if os.IsNotExist(err) {
				return fmt.Errorf("fcvm: cgroup: child scope %s missing: %w", childScope, err)
			}
			return fmt.Errorf("fcvm: cgroup: write %s: %w", cpuPath, err)
		}
	} else if _, err := os.Stat(cpuPath); err == nil {
		// Reset a reused leaf so a previous CPU override cannot survive
		// a later wake that inherits the parent app quota.
		if err := os.WriteFile(cpuPath, []byte("max 100000\n"), 0o644); err != nil {
			return fmt.Errorf("fcvm: cgroup: reset %s: %w", cpuPath, err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("fcvm: cgroup: stat %s: %w", cpuPath, err)
	}
	return nil
}

// removeWorkloadCgroups removes every workload child scope under
// the parent scope (issue #463 / ADR-069 / PR-B). Called by
// vmm.Kill AFTER the per-instance scope's cgroup.procs has been
// drained (the kernel cascade removes children automatically when
// the parent is removed via os.RemoveAll, but on a controller
// where the kernel hasn't yet flushed the parents's procs this
// explicit pre-remove shortens the leakage window for leakcheck).
//
// The function is best-effort: a missing child is fine (already
// removed by the kernel cascade), but a non-IsNotExist error is
// logged + swallowed so the teardown chain doesn't fail on a
// transient EBUSY. Returns the list of leaves that were
// successfully removed so the structured-log path can include
// the count without re-stat'ing the directory.
func removeWorkloadCgroups(parentScope string, workloadNames []string) []string {
	removed := make([]string, 0, len(workloadNames))
	for _, name := range workloadNames {
		if name == "" {
			continue
		}
		child := filepath.Join(parentScope, name)
		// Stat first so we can distinguish "was there, removed it"
		// from "already gone, no-op". The latter is the expected
		// shape on a second call (idempotent teardown) and on the
		// kernel-cascade path (parent removal already swept the
		// children). The structured-log "removed" list is reported
		// back to the caller for triage; including already-gone
		// names would inflate the count and obscure real signal.
		if _, err := os.Stat(child); err != nil {
			if !os.IsNotExist(err) {
				slog.Default().Warn("cgroup workload scope stat failed; continuing teardown",
					"path", child, "err", err)
			}
			continue
		}
		if err := os.RemoveAll(child); err != nil && !os.IsNotExist(err) {
			slog.Default().Warn("cgroup workload scope remove failed; continuing teardown",
				"path", child, "err", err)
			continue
		}
		removed = append(removed, name)
	}
	return removed
}
