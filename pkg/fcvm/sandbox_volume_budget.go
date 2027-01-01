package fcvm

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// ErrSandboxVolumeDiskFull refuses a session whose volumes the node has no
// disk to promise (ADR-20261230101742); vmmd answers it as a capacity refusal,
// so the session waits and is tried again.
var ErrSandboxVolumeDiskFull = errors.New("fcvm: the node has no disk left for the volumes")

// SandboxVolumeClaim is one volume a session is about to use at SizeGB.
type SandboxVolumeClaim struct {
	AccountID string
	// Key names the volume's file: the session or volume ID, or a reader's
	// version key.
	Key    string
	SizeGB int
}

// volumeBudget counts the disk promised to live sessions' volumes and to the
// copies jobs write. A volume's file is sparse, so neither its blocks nor the
// filesystem's free space show what its user may still write.
type volumeBudget struct {
	// claiming holds one claim's check and its count together. It is taken
	// before the read cache's own lock.
	claiming sync.Mutex
	// reads are the copies apps and jobs read, which take part of the budget
	// (ShareBudget); nil where the node keeps none.
	reads *VolumeReadCache

	mu    sync.Mutex
	held  map[string]*heldVolume
	set   bool
	limit int64
	// refused counts the claims refused since start.
	refused int64

	// free is the bytes free on the volumes' filesystem, and floor the ones
	// that stay free, with what is promised to live volumes and code runs;
	// a nil or zero floor checks the budget alone.
	free  func(dir string) (int64, error)
	floor func() int64
}

type heldVolume struct {
	bytes int64
	refs  int
}

func (b *volumeBudget) limitBytes() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.set {
		return int64(api.SandboxVolumeNodeBudgetGBDefault) << 30
	}
	return b.limit
}

// SetNodeBudgetGB applies sandbox_volume_node_budget_gb; 0 lifts the budget.
// Live sessions keep their volumes when it falls below what they hold.
func (v *SandboxVolumes) SetNodeBudgetGB(gb int) error {
	if !api.ValidSandboxVolumeNodeBudgetGB(gb) {
		return fmt.Errorf("fcvm: sandbox volume budget %d GB is neither 0 nor within %d..%d", gb,
			api.LargestSandboxVolumeSessionGB(), api.SandboxVolumeNodeBudgetGBMax)
	}
	v.budget.mu.Lock()
	defer v.budget.mu.Unlock()
	v.budget.set, v.budget.limit = true, int64(gb)<<30
	return nil
}

// KeepFreeDisk makes claims leave floor() bytes free on the volumes'
// filesystem. Set it before the first claim.
func (v *SandboxVolumes) KeepFreeDisk(floor func() int64) {
	v.budget.free, v.budget.floor = freeDiskBytes, floor
}

// ShareBudget makes the copies apps and jobs read, and the ones jobs write,
// part of this node's volume budget and free-disk floor (ADR-20270101200000).
// Call it before any of them is used.
func (v *SandboxVolumes) ShareBudget(reads *VolumeReadCache, jobs *SandboxVolumes) {
	v.budget.reads, reads.shared, jobs.budget = reads, v, v.budget
}

// Claim promises a session its volumes at full size, all or none, before any
// of them is restored or created. A volume another live session has claimed
// (a version two sessions read) counts once. release gives them back once no
// VM has them open; it may be called again.
func (v *SandboxVolumes) Claim(claims []SandboxVolumeClaim) (release func(), err error) {
	want, err := v.claimedPaths(claims)
	if err != nil {
		return nil, err
	}
	if len(want) == 0 {
		return func() {}, nil
	}
	b := v.budget
	b.claiming.Lock()
	defer b.claiming.Unlock()
	if err := v.roomFor(want, true); err != nil {
		b.refuse()
		return nil, err
	}
	return b.hold(want), nil
}

// Fits reports whether Claim would promise claims now: ErrSandboxVolumeDiskFull
// when not. It promises nothing and counts no refusal.
func (v *SandboxVolumes) Fits(claims []SandboxVolumeClaim) error {
	want, err := v.claimedPaths(claims)
	if err != nil || len(want) == 0 {
		return err
	}
	return v.roomFor(want, false)
}

func (b *volumeBudget) refuse() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.refused++
}

// claimedPaths is the volume files claims name, and their sizes in bytes.
func (v *SandboxVolumes) claimedPaths(claims []SandboxVolumeClaim) (map[string]int64, error) {
	want := make(map[string]int64, len(claims))
	for _, c := range claims {
		path, err := v.Path(c.AccountID, c.Key)
		if err != nil {
			return nil, err
		}
		want[path] = max(want[path], int64(c.SizeGB)<<30)
	}
	return want, nil
}

// ClaimRunning counts the volumes of a VM that already runs, without a check:
// a restarted vmmd adopted it with them open.
func (v *SandboxVolumes) ClaimRunning(paths []string) (release func()) {
	want := make(map[string]int64, len(paths))
	for _, path := range paths {
		if info, err := os.Stat(path); err == nil {
			want[path] = info.Size()
		}
	}
	return v.budget.hold(want)
}

func (b *volumeBudget) hold(want map[string]int64) (release func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.held == nil {
		b.held = map[string]*heldVolume{}
	}
	for path, size := range want {
		h := b.held[path]
		if h == nil {
			h = &heldVolume{}
			b.held[path] = h
		}
		h.refs++
		h.bytes = max(h.bytes, size)
	}
	return sync.OnceFunc(func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		now := time.Now()
		for path := range want {
			h := b.held[path]
			if h.refs--; h.refs == 0 {
				// When it was last used, which reading it leaves no mark of
				// (ReclaimIdle).
				_ = os.Chtimes(path, now, now)
				delete(b.held, path)
			}
		}
	})
}

// holds reports whether a live session has claimed the volume at path.
func (b *volumeBudget) holds(path string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.held[path] != nil
}

// roomFor checks want against the node's budget and its free disk. Copies
// apps read that no VM has open count as room, and with evict they go.
func (v *SandboxVolumes) roomFor(want map[string]int64, evict bool) error {
	b := v.budget
	var added, unwritten int64
	b.mu.Lock()
	for path, size := range want {
		var held int64
		if h := b.held[path]; h != nil {
			held = h.bytes
		}
		grows := max(size-held, 0)
		added += grows
		// What an idle volume's file already takes is gone from the free
		// space; a held one's rest is in the floor.
		if held == 0 {
			grows = max(size-writtenBytes(path), 0)
		}
		unwritten += grows
	}
	b.mu.Unlock()
	// readsMax is what the budget leaves the copies apps read, and short what
	// the disk lacks: they make room for both.
	readsMax, short := int64(math.MaxInt64), int64(0)
	limit, held := b.limitBytes(), v.ClaimedBytes()
	if limit > 0 && added > 0 {
		readsMax = limit - held - added
	}
	var free, floor int64
	if b.floor != nil && unwritten > 0 {
		if floor = b.floor(); floor > 0 {
			var err error
			if free, err = b.free(v.Root); err != nil {
				return fmt.Errorf("fcvm: free space for sandbox volumes: %w", err)
			}
			short = floor + unwritten - free
		}
	}
	reads, ok, err := b.reads.makeRoom(readsMax, short, b.readsKept(), evict)
	switch {
	case err != nil || ok:
		return err
	case reads.kept > readsMax:
		return fmt.Errorf("%w: %d bytes promised, %d of copies apps read, %d more asked for, budget %d", ErrSandboxVolumeDiskFull, held, reads.kept, added, limit)
	}
	return fmt.Errorf("%w: %d bytes free, %d may be written, floor %d", ErrSandboxVolumeDiskFull, free, unwritten, floor)
}

// readsKept is how much of the copies apps read no claim drops, so an app
// that scaled to zero still wakes on a busy node. The largest session always
// fits beside it. Copies go whole, so the last one removed may take the rest
// below it.
func (b *volumeBudget) readsKept() int64 {
	kept := int64(api.VolumeReadCacheKeptGB) << 30
	if limit := b.limitBytes(); limit > 0 {
		kept = min(kept, limit-int64(api.LargestSandboxVolumeSessionGB())<<30)
	}
	return kept
}

// ClaimedBytes is the disk promised to live sessions' volumes and the copies
// jobs write, and
// BudgetBytes the most this node promises (0: no budget).
func (v *SandboxVolumes) ClaimedBytes() int64 {
	v.budget.mu.Lock()
	defer v.budget.mu.Unlock()
	var sum int64
	for _, h := range v.budget.held {
		sum += h.bytes
	}
	return sum
}

// BudgetBytes is sandbox_volume_node_budget_gb in bytes.
func (v *SandboxVolumes) BudgetBytes() int64 { return v.budget.limitBytes() }

// RefusedClaims counts what was refused for volume disk since start.
func (v *SandboxVolumes) RefusedClaims() int64 {
	v.budget.mu.Lock()
	defer v.budget.mu.Unlock()
	return v.budget.refused
}

// UnwrittenBytes is what may still be written to the claimed volumes and the
// copies being downloaded, beyond the blocks the files take now.
func (v *SandboxVolumes) UnwrittenBytes() int64 {
	return v.unwrittenClaims() + v.budget.reads.pending()
}

func (v *SandboxVolumes) unwrittenClaims() int64 {
	v.budget.mu.Lock()
	defer v.budget.mu.Unlock()
	var sum int64
	for path, h := range v.budget.held {
		sum += max(h.bytes-writtenBytes(path), 0)
	}
	return sum
}

// CountVolumeDisk makes the free-disk floor keep room for what live sessions
// may still write to their volumes, so a sandbox's own disk, a code run or the
// Docker Hub cache never takes it. Set it before the first session.
func (v *JailerVMM) CountVolumeDisk(unwritten func() int64) { v.sandboxMinFreeDisk.volumes = unwritten }

// writtenBytes is the disk a volume's file takes now; 0 before it exists.
func writtenBytes(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return allocatedBytes(info)
}

// nearestDir is dir or its closest parent that exists: the volumes' root is
// made with the first volume.
func nearestDir(dir string) string {
	for {
		if _, err := os.Stat(dir); err == nil || dir == filepath.Dir(dir) {
			return dir
		}
		dir = filepath.Dir(dir)
	}
}
