package fcvm

// Balloon squeeze for idle sandbox sessions (ADR-20261205174347 §5).
//
// A worked sandbox guest keeps 300–450 MB of page cache after a build or a
// browser run, and free page reporting returns little of it once the guest
// drops it (measured on bhs-3, 2026-12-05). The squeeze asks the guest for
// that memory directly: vmmd inflates the balloon to what the guest reports
// as available, less a headroom, waits until the guest holds it, and deflates
// again. Firecracker discards each page the guest hands the balloon, and the
// deflated pages stay unbacked until the guest touches them. The squeeze runs
// on a running guest, before the idle freeze pauses it: a paused guest cannot
// inflate.
//
// The target is the guest's free memory plus its page cache, less a
// headroom. Asking for more than the guest can spare is safe: the guest's
// balloon driver allocates without retrying or invoking the OOM killer, and
// the guest has no swap, so the balloon takes only free and reclaimable
// pages. Linux's MemAvailable understates what a small guest can give (it
// subtracts its reserves); a 600 MiB target, below it, left 360 MB on the
// host in the bhs-3 runs where 850 MiB left 142 MB.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const (
	// sandboxBalloonStatsIntervalS is how often a sandbox guest reports its
	// memory to Firecracker. The squeeze sizes its target from the last
	// report, and a session is idle for SandboxIdleFreezeSec before one, so
	// a few seconds' staleness is harmless; a longer interval wakes the
	// guest less.
	sandboxBalloonStatsIntervalS = 5
	// squeezeMinMiB is the smallest target worth a squeeze.
	squeezeMinMiB = 64
	// squeezeSlackMiB counts a fill as complete within this many MiB.
	squeezeSlackMiB = 16
)

// squeezeHeadroomMiB stays with the guest beyond what it holds now, so
// processes left running in the session keep room to allocate while the
// balloon is inflated. A variable so the freeze bench can compare values.
var squeezeHeadroomMiB = 64

// The squeeze's waits; variables so tests can shorten them.
var (
	// squeezeInflateBudget bounds the wait for the guest to fill the
	// balloon; measured fills of 850 MiB took about a second.
	squeezeInflateBudget = 3 * time.Second
	// squeezeDeflateBudget bounds the wait for the guest to empty it.
	squeezeDeflateBudget = 2 * time.Second
	// squeezePoll is the balloon progress poll interval.
	squeezePoll = 100 * time.Millisecond
)

// ErrSqueezeUnavailable reports a VM whose balloon cannot be squeezed: it
// has no balloon, or its balloon does not report statistics (a VM booted, or
// captured, before sandbox balloon statistics were on).
var ErrSqueezeUnavailable = errors.New("balloon squeeze unavailable")

// ErrDropCachesUnavailable reports a VM whose guest cannot be asked to drop
// its page cache: only a sandbox session's guest takes operations from vmmd.
var ErrDropCachesUnavailable = errors.New("guest cache drop unavailable")

// dropGuestCachesBudget bounds the guest's cache drop before a freeze.
// Its sync takes at most two seconds of it; a guest that takes longer is
// frozen with its cache.
var dropGuestCachesBudget = 3 * time.Second

// dropGuestCachesScript syncs for at most two seconds and then drops the
// clean page cache. Only clean pages can be dropped, and a file written
// shortly before the session went idle is still dirty at the freeze (the
// guest's flusher writes pages 30 s old, every 5 s): without the sync a
// session that had written a 100 MB file kept 97 of its 121 MB (EC2 box,
// 2026-12-20). The sync is bounded because one over much dirty data could
// outlast the freeze; what it has not written by then stays cached.
const dropGuestCachesScript = `sync & s=$!; i=0
while kill -0 $s 2>/dev/null && [ $i -lt 20 ]; do sleep 0.1; i=$((i+1)); done
echo 1 > /proc/sys/vm/drop_caches`

// DropGuestCaches syncs (bounded) and drops a sandbox session guest's clean
// page cache, as root inside the guest.
func (v *JailerVMM) DropGuestCaches(ctx context.Context, l Lease) error {
	if !IsSandboxSessionInstance(l.Instance) {
		return fmt.Errorf("drop caches %s: not a sandbox session: %w", l.Instance, ErrDropCachesUnavailable)
	}
	ctx, cancel := context.WithTimeout(ctx, dropGuestCachesBudget)
	defer cancel()
	conn, err := v.DialSandbox(ctx, l.Instance)
	if err != nil {
		return fmt.Errorf("drop caches %s: %w", l.Instance, err)
	}
	defer func() { _ = conn.Close() }()
	var res sandboxproto.ExecResult
	op := sandboxproto.Request{Op: sandboxproto.OpExec, Argv: []string{"/bin/sh", "-c", dropGuestCachesScript},
		RunAs: sandboxproto.RunAsRoot, TimeoutMillis: dropGuestCachesBudget.Milliseconds(), MaxOutputBytes: 4096}
	if err := sandboxproto.Do(ctx, conn, op, func(uint32, []byte) error { return nil }, &res); err != nil {
		return fmt.Errorf("drop caches %s: %w", l.Instance, err)
	}
	if res.ExitCode != 0 || res.TimedOut {
		return fmt.Errorf("drop caches %s: exited %d (timed out %v)", l.Instance, res.ExitCode, res.TimedOut)
	}
	return nil
}

// BalloonSqueeze describes one squeeze.
type BalloonSqueeze struct {
	// TargetMiB is the inflation asked for and ReachedMiB the most the guest
	// held; both are zero when the guest had too little to give.
	TargetMiB  int
	ReachedMiB int
	// BeforeAnonBytes and AfterAnonBytes are the VM cgroup's anonymous
	// memory around the squeeze, zero when it could not be read.
	BeforeAnonBytes int64
	AfterAnonBytes  int64
	Took            time.Duration
}

// balloonStats is the part of Firecracker's GET /balloon/statistics the
// squeeze reads. Memory figures are bytes and absent until the guest's first
// report.
type balloonStats struct {
	TargetMiB       int    `json:"target_mib"`
	ActualMiB       int    `json:"actual_mib"`
	AvailableMemory *int64 `json:"available_memory,omitempty"`
}

// squeezeTargetMiB is the balloon size a squeeze asks for: the guest's
// available memory (MemAvailable) less squeezeHeadroomMiB, or false before
// the guest's first statistics report. Not free memory + disk_caches: the
// balloon's cache figure counts shmem and tmpfs, which a guest without swap
// cannot free, and a target that includes them would make the guest reclaim
// a running process's pages (ADR-20261205174347 §5.1).
func (st balloonStats) squeezeTargetMiB() (int, bool) {
	if st.AvailableMemory == nil {
		return 0, false
	}
	return int(*st.AvailableMemory>>20) - squeezeHeadroomMiB, true
}

// WithSandboxBalloonSqueeze turns on balloon statistics for sandbox session
// VMs this VMM cold boots, which SqueezeGuestMemory needs. It has no effect
// without free page reporting, which attaches the balloon.
func (v *JailerVMM) WithSandboxBalloonSqueeze(enabled bool) *JailerVMM {
	v.sandboxBalloonSqueeze = enabled
	return v
}

// IsSandboxSessionInstance reports a sandbox session VM by its instance name
// (sched.SandboxInstanceID).
func IsSandboxSessionInstance(instance string) bool {
	return strings.HasPrefix(instance, "sandbox-")
}

// IsAgentRunInstance reports a hosted agent run's VM by its instance name
// (sched.AgentRunInstanceID).
func IsAgentRunInstance(instance string) bool {
	return strings.HasPrefix(instance, "agent-")
}

// withSandboxBalloonStats returns cfg with balloon statistics on for a
// sandbox session VM when the squeeze is enabled. Firecracker accepts a
// statistics interval change at runtime only on a balloon that booted with
// one, so the interval is set at boot.
func (v *JailerVMM) withSandboxBalloonStats(l Lease, cfg VMConfig) VMConfig {
	if !v.sandboxBalloonSqueeze || cfg.Balloon == nil || cfg.Balloon.StatsPollingIntervalS != 0 ||
		!IsSandboxSessionInstance(l.Instance) {
		return cfg
	}
	b := *cfg.Balloon
	b.StatsPollingIntervalS = sandboxBalloonStatsIntervalS
	cfg.Balloon = &b
	return cfg
}

// SqueezeGuestMemory inflates a running guest's balloon to its free memory
// and page cache, less squeezeHeadroomMiB, waits until the guest
// holds it or squeezeInflateBudget passes, and deflates it again. The
// balloon is always deflated before it returns, also on error.
func (v *JailerVMM) SqueezeGuestMemory(ctx context.Context, l Lease) (BalloonSqueeze, error) {
	started := time.Now()
	var rep BalloonSqueeze
	st, err := v.balloonStatistics(ctx, l.Instance)
	if err != nil {
		return rep, err
	}
	target, ok := st.squeezeTargetMiB()
	if !ok {
		return rep, fmt.Errorf("squeeze %s: guest has not reported its memory yet: %w", l.Instance, ErrSqueezeUnavailable)
	}
	if target < squeezeMinMiB {
		rep.Took = time.Since(started)
		return rep, nil
	}
	rep.TargetMiB = target
	rep.BeforeAnonBytes = v.vmAnonBytes(l)
	if err := v.setBalloonTarget(ctx, l.Instance, target); err != nil {
		return rep, fmt.Errorf("squeeze %s: inflate: %w", l.Instance, err)
	}
	reached, waitErr := v.awaitBalloon(ctx, l.Instance, squeezeInflateBudget, func(actual int) bool {
		return actual >= target-squeezeSlackMiB
	})
	rep.ReachedMiB = reached
	// The deflate runs even when the caller's context ended: a balloon left
	// inflated would hold the guest's memory until the next squeeze.
	deflateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), squeezeDeflateBudget+time.Second)
	defer cancel()
	if err := v.setBalloonTarget(deflateCtx, l.Instance, 0); err != nil {
		return rep, fmt.Errorf("squeeze %s: deflate: %w", l.Instance, err)
	}
	// The guest gives the pages back on its own; a slow deflate is not an
	// error, the guest finishes it after it resumes.
	_, _ = v.awaitBalloon(deflateCtx, l.Instance, squeezeDeflateBudget, func(actual int) bool { return actual == 0 })
	rep.AfterAnonBytes = v.vmAnonBytes(l)
	rep.Took = time.Since(started)
	if waitErr != nil && !errors.Is(waitErr, context.DeadlineExceeded) {
		return rep, fmt.Errorf("squeeze %s: %w", l.Instance, waitErr)
	}
	return rep, nil
}

// awaitBalloon polls the balloon until done(actual MiB) holds or budget
// passes, and returns the largest size seen. Running out of budget is not an
// error.
func (v *JailerVMM) awaitBalloon(ctx context.Context, instance string, budget time.Duration, done func(int) bool) (int, error) {
	deadline := time.Now().Add(budget)
	most := 0
	for {
		st, err := v.balloonStatistics(ctx, instance)
		if err != nil {
			return most, err
		}
		most = max(most, st.ActualMiB)
		if done(st.ActualMiB) || !time.Now().Before(deadline) {
			return most, nil
		}
		select {
		case <-ctx.Done():
			return most, ctx.Err()
		case <-time.After(squeezePoll):
		}
	}
}

func (v *JailerVMM) setBalloonTarget(ctx context.Context, instance string, mib int) error {
	return v.apiPatch(ctx, instance, "/balloon", map[string]any{"amount_mib": mib})
}

// balloonStatistics reads GET /balloon/statistics. Firecracker answers 400
// for a VM without a balloon or without statistics; both are
// ErrSqueezeUnavailable.
func (v *JailerVMM) balloonStatistics(ctx context.Context, instance string) (balloonStats, error) {
	var st balloonStats
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/balloon/statistics", nil)
	if err != nil {
		return st, err
	}
	resp, err := v.fcClient(instance).Do(req)
	if err != nil {
		return st, fmt.Errorf("firecracker GET /balloon/statistics: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return st, fmt.Errorf("firecracker GET /balloon/statistics: read: %w", err)
	}
	if resp.StatusCode == http.StatusBadRequest {
		return st, fmt.Errorf("firecracker GET /balloon/statistics: %s: %w", strings.TrimSpace(string(body)), ErrSqueezeUnavailable)
	}
	if resp.StatusCode >= 300 {
		return st, &fcAPIError{method: http.MethodGet, path: "/balloon/statistics", statusCode: resp.StatusCode,
			statusText: resp.Status, body: strings.TrimSpace(string(body))}
	}
	if err := json.Unmarshal(body, &st); err != nil {
		return st, fmt.Errorf("firecracker GET /balloon/statistics: decode: %w", err)
	}
	return st, nil
}

// vmAnonBytes is the VM cgroup's anonymous memory, or zero when it cannot be
// read. Guest memory is anonymous on the host, so this is what a squeeze
// returns; memory.current also counts host page cache of the VM's drives.
func (v *JailerVMM) vmAnonBytes(l Lease) int64 {
	stat, err := readCgroupStat(vmCgroupScope(l))
	if err != nil {
		return 0
	}
	return stat["anon"]
}
