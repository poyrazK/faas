package fcvm

// adr: 20261228093500 §3 — the named volume versions this node's apps and
// jobs read. A version is made a file once, whole, and stays after its last
// reader ends, so an app that scaled to zero wakes without downloading it
// again. The cache has a byte budget: a new version drops the least recently
// used ones no VM reads. It is part of the node's volume budget
// (sandbox_volume_budget.go), whose claims drop idle copies too. A sandbox
// session's read copies are apart from these
// (ADR-20261209094558 §2.4).

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

const (
	// DefaultVolumeReadCacheRoot is where vmmd keeps the copies, beside the
	// sandbox volumes on the node's XFS.
	DefaultVolumeReadCacheRoot = "/srv/fc/volume-read-cache"
	// volumeReadCachePart ends a copy's name until it is whole.
	volumeReadCachePart = ".part"
	// volumeReadCacheFillMax ends a download that makes no end.
	volumeReadCacheFillMax = time.Hour
	// volumeReadCacheFreeShare is the part of the disk the cache leaves
	// free: one in this many bytes.
	volumeReadCacheFreeShare = 10
)

// ErrVolumeReadCacheFull reports a version that does not fit beside the
// copies VMs are reading. The caller waits or boots on another node.
var ErrVolumeReadCacheFull = errors.New("fcvm: the volume read cache has no room")

// VolumeReadCache keeps versions as <root>/<account>/<version>.ext4.
type VolumeReadCache struct {
	root     string
	maxBytes int64
	// check replays a whole copy's journal; tests replace it.
	check func(ctx context.Context, path string) error
	now   func() time.Time
	proc  string
	disk  func(path string) (size, free int64, err error)
	// bytesOf is the disk a copy takes; tests replace it.
	bytesOf func(info os.FileInfo) int64
	// shared has the node's volume budget (ShareBudget); nil leaves the
	// cache its own limits alone.
	shared *SandboxVolumes

	mu sync.Mutex
	// readers holds, per copy, the VMs that read it.
	readers map[string]map[string]bool
	// reserved is what each download in progress will take.
	reserved map[string]int64
	filling  map[string]*volumeFill
}

// volumeFill is one copy's download. err is set before done closes.
type volumeFill struct {
	done chan struct{}
	err  error
}

// NewVolumeReadCache keeps copies under root, at most maxBytes of them, and
// checks them with volumes' e2fsck.
func NewVolumeReadCache(root string, maxBytes int64, volumes *SandboxVolumes) *VolumeReadCache {
	return &VolumeReadCache{root: root, maxBytes: maxBytes, now: time.Now, proc: "/proc", disk: diskSpace, bytesOf: diskBytes, check: volumes.checkWhole,
		readers: map[string]map[string]bool{}, reserved: map[string]int64{}, filling: map[string]*volumeFill{}}
}

func (c *VolumeReadCache) path(accountID, versionID string) (string, error) {
	if c == nil || c.root == "" {
		return "", errors.New("fcvm: the volume read cache is not configured")
	}
	if !safeVolumeSegment(accountID) || !safeVolumeSegment(versionID) {
		return "", fmt.Errorf("fcvm: volume version %q/%q: invalid id", accountID, versionID)
	}
	return filepath.Join(c.root, accountID, versionID+".ext4"), nil
}

// Acquire makes the version a whole file on this node and counts reader, a
// VM's instance ID, as reading it until Release. Asking again for the same
// reader changes nothing.
func (c *VolumeReadCache) Acquire(ctx context.Context, store storage.StorageBackend, accountID, volumeID, versionID, reader string) (path string, err error) {
	path, err = c.path(accountID, versionID)
	if err != nil {
		return "", err
	}
	if reader == "" {
		return "", errors.New("fcvm: a volume reader needs an instance")
	}
	// Counted before the file is looked at: an eviction either saw the
	// reader or has already removed the copy.
	copyPath := path // an error return clears path
	added := c.addReader(copyPath, reader)
	defer func() {
		if err != nil && added {
			c.dropReader(copyPath, reader)
		}
	}()
	for {
		if _, err := os.Stat(path); err == nil {
			c.touch(path)
			return path, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("fcvm: volume copy: %w", err)
		}
		f := c.startFill(ctx, store, accountID, volumeID, versionID, path)
		select {
		case <-f.done:
			if f.err != nil {
				return "", f.err
			}
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

// startFill joins the copy's download, or starts it. The download outlives
// the caller: a wake gives up long before a large volume is here, and the
// next one finds what this one began.
func (c *VolumeReadCache) startFill(ctx context.Context, store storage.StorageBackend, accountID, volumeID, versionID, path string) *volumeFill {
	c.mu.Lock()
	defer c.mu.Unlock()
	if f := c.filling[path]; f != nil {
		return f
	}
	f := &volumeFill{done: make(chan struct{})}
	c.filling[path] = f
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), volumeReadCacheFillMax)
	go func() {
		defer cancel()
		if _, err := os.Stat(path); err != nil {
			f.err = c.fill(fctx, store, accountID, volumeID, versionID, path)
		}
		c.mu.Lock()
		delete(c.filling, path)
		c.mu.Unlock()
		close(f.done)
	}()
	return f
}

// fill downloads the version under a temporary name and renames it once it
// is whole, checked and on the disk.
func (c *VolumeReadCache) fill(ctx context.Context, store storage.StorageBackend, accountID, volumeID, versionID, path string) error {
	if store == nil {
		return errors.New("fcvm: a volume copy needs a store")
	}
	m, err := volbackup.ReadManifest(ctx, store, accountID, volumeID, versionID)
	if err != nil {
		return err
	}
	if err := c.reserve(path, int64(m.DataChunks())*volbackup.ChunkBytes); err != nil {
		return err
	}
	defer c.unreserve(path)
	part := path + volumeReadCachePart
	defer func() { _ = os.Remove(part) }()
	if err := volbackup.Restore(ctx, store, accountID, m, part); err != nil {
		return err
	}
	if err := c.check(ctx, part); err != nil {
		return err
	}
	if err := syncPath(part); err != nil {
		return fmt.Errorf("fcvm: sync volume copy: %w", err)
	}
	if err := os.Rename(part, path); err != nil {
		return fmt.Errorf("fcvm: place volume copy: %w", err)
	}
	if err := syncPath(filepath.Dir(path)); err != nil {
		return fmt.Errorf("fcvm: sync volume copies: %w", err)
	}
	return nil
}

// Release ends reader's reads of every version. The copies stay.
func (c *VolumeReadCache) Release(reader string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for path, readers := range c.readers {
		if !readers[reader] {
			continue
		}
		delete(readers, reader)
		if len(readers) == 0 {
			delete(c.readers, path)
		}
		// The end of a read is its last use.
		c.touch(path)
	}
}

// AdoptProcess counts a VM the previous vmmd left running as a reader of the
// copies its Firecracker process has open. Call it for every such VM before
// the first Acquire, which may evict: a removed copy stays readable to the
// VM, but its bytes stay on the disk unseen by the budget.
func (c *VolumeReadCache) AdoptProcess(reader string, pid int) error {
	if c == nil {
		return nil
	}
	copies, err := c.copies()
	if err != nil || len(copies) == 0 {
		return err
	}
	dir := filepath.Join(c.proc, strconv.Itoa(pid), "fd")
	fds, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("fcvm: files of process %d: %w", pid, err)
	}
	for _, fd := range fds {
		open, err := os.Stat(filepath.Join(dir, fd.Name()))
		if err != nil {
			continue // closed since, or not a file
		}
		for _, f := range copies {
			if os.SameFile(open, f.info) {
				c.addReader(f.path, reader)
			}
		}
	}
	return nil
}

// Has reports whether the node holds the whole version.
func (c *VolumeReadCache) Has(accountID, versionID string) bool {
	path, err := c.path(accountID, versionID)
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

// RemovePartial deletes the downloads a previous vmmd did not finish. Call
// it before serving.
func (c *VolumeReadCache) RemovePartial() (int, error) {
	if c == nil || c.root == "" {
		return 0, nil
	}
	parts, err := filepath.Glob(filepath.Join(c.root, "*", "*.ext4"+volumeReadCachePart+"*"))
	if err != nil {
		return 0, fmt.Errorf("fcvm: list volume copies: %w", err)
	}
	removed := 0
	var errs []error
	for _, p := range parts {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
			continue
		}
		removed++
	}
	return removed, errors.Join(errs...)
}

func (c *VolumeReadCache) addReader(path, reader string) (added bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.readers[path] == nil {
		c.readers[path] = map[string]bool{}
	}
	added = !c.readers[path][reader]
	c.readers[path][reader] = true
	return added
}

func (c *VolumeReadCache) dropReader(path, reader string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.readers[path], reader)
	if len(c.readers[path]) == 0 {
		delete(c.readers, path)
	}
}

// reserve makes room for need more bytes, dropping the least recently used
// copies nothing reads.
func (c *VolumeReadCache) reserve(path string, need int64) error {
	limit, keepFree := c.maxBytes, int64(0)
	if c.shared != nil {
		// No claim is made between this look and the reservation.
		b := c.shared.budget
		b.claiming.Lock()
		defer b.claiming.Unlock()
		if budget := b.limitBytes(); budget > 0 {
			limit = min(limit, budget-c.shared.ClaimedBytes())
		}
		if b.floor != nil {
			// The downloads are in the cache's own count.
			if floor := b.floor(); floor > 0 {
				keepFree = floor - c.pending()
			}
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	copies, err := c.copies()
	if err != nil {
		return err
	}
	budget, err := c.budget(copies, limit, keepFree)
	if err != nil {
		return err
	}
	idle, used := c.split(copies)
	total := used + need
	// Nothing is dropped for a version that will not fit anyway.
	if total > budget {
		if c.shared != nil {
			c.shared.budget.refuse()
		}
		return fmt.Errorf("%w: %d bytes needed, %d in use, %d allowed", ErrVolumeReadCacheFull, need, used, budget)
	}
	for _, f := range idle {
		total += f.bytes
	}
	if err := evictCopies(idle, total-budget); err != nil {
		return err
	}
	c.reserved[path] = need
	return nil
}

// split returns the copies nothing reads, the least recently used first, and
// the bytes of the others and the running downloads. The caller holds mu.
func (c *VolumeReadCache) split(copies []volumeCopy) (idle []volumeCopy, used int64) {
	for _, n := range c.reserved {
		used += n
	}
	for _, f := range copies {
		if len(c.readers[f.path]) == 0 {
			idle = append(idle, f)
		} else {
			used += f.bytes
		}
	}
	sort.Slice(idle, func(i, j int) bool { return idle[i].used.Before(idle[j].used) })
	return idle, used
}

// evictCopies deletes idle copies in order until excess bytes are gone.
func evictCopies(idle []volumeCopy, excess int64) error {
	for _, f := range idle {
		if excess <= 0 {
			break
		}
		if err := os.Remove(f.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("fcvm: evict volume copy: %w", err)
		}
		excess -= f.bytes
	}
	return nil
}

// volumeReadUsage is the disk the cache takes, running downloads whole. kept
// is the part no claim on the node's budget drops: what VMs read and what is
// downloading, and idle copies up to the share apps keep.
type volumeReadUsage struct{ total, kept int64 }

func (c *VolumeReadCache) usage(keep int64) (volumeReadUsage, error) {
	u, _, err := c.makeRoom(math.MaxInt64, 0, keep, false)
	return u, err
}

// makeRoom reports whether the cache can go down to most bytes and give up
// short bytes of disk without going below what it keeps, and with evict does
// so. No copy gets a reader in between.
func (c *VolumeReadCache) makeRoom(most, short, keep int64, evict bool) (u volumeReadUsage, ok bool, err error) {
	if c == nil {
		return u, most >= 0 && short <= 0, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	copies, err := c.copies()
	if err != nil {
		return u, false, err
	}
	idle, used := c.split(copies)
	u.total = used
	for _, f := range idle {
		u.total += f.bytes
	}
	u.kept = max(used, min(u.total, keep))
	excess := max(u.total-most, short)
	if excess > u.total-u.kept && excess > 0 {
		return u, false, nil
	}
	if !evict || excess <= 0 {
		return u, true, nil
	}
	// First the ones whose removal leaves what is kept whole.
	var first, last []volumeCopy
	left := u.total
	for _, f := range idle {
		if left-f.bytes >= u.kept {
			first, left = append(first, f), left-f.bytes
		} else {
			last = append(last, f)
		}
	}
	return u, true, evictCopies(append(first, last...), excess)
}

// pending is what the running downloads may still write.
func (c *VolumeReadCache) pending() int64 {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var bytes int64
	for _, n := range c.reserved {
		bytes += n
	}
	written, err := c.downloaded()
	if err != nil {
		return bytes
	}
	return max(bytes-written, 0)
}

// Bytes is the disk the cache takes, and the part VMs read or that is being
// downloaded.
func (c *VolumeReadCache) Bytes() (total, used int64) {
	u, err := c.usage(0)
	if err != nil {
		return 0, 0
	}
	return u.total, u.kept
}

// budget is what the cache may hold: limit, or less where that would leave
// the disk, which snapshots and layers share, short of a tenth of its size or
// of keepFree bytes.
func (c *VolumeReadCache) budget(copies []volumeCopy, limit, keepFree int64) (int64, error) {
	if err := os.MkdirAll(c.root, 0o700); err != nil { //nolint:forbidigo // a node-owned path.
		return 0, fmt.Errorf("fcvm: volume read cache: %w", err)
	}
	// What the reserved downloads have written is already gone from the free
	// space, and reserve counts each one whole.
	held, err := c.downloaded()
	if err != nil {
		return 0, err
	}
	size, free, err := c.disk(c.root)
	if err != nil {
		return 0, fmt.Errorf("fcvm: volume read cache: free space: %w", err)
	}
	for _, f := range copies {
		held += f.bytes
	}
	return min(limit, held+free-max(size/volumeReadCacheFreeShare, keepFree)), nil
}

// downloaded is the disk space of the running downloads' files.
func (c *VolumeReadCache) downloaded() (int64, error) {
	var bytes int64
	for path := range c.reserved {
		parts, err := filepath.Glob(path + volumeReadCachePart + "*")
		if err != nil {
			return 0, fmt.Errorf("fcvm: list volume downloads: %w", err)
		}
		for _, p := range parts {
			info, err := os.Stat(p)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return 0, fmt.Errorf("fcvm: volume download: %w", err)
			}
			bytes += diskBytes(info)
		}
	}
	return bytes, nil
}

// diskBytes is the disk space a file takes: a volume is sparse, so its length
// says nothing.
func diskBytes(info os.FileInfo) int64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return st.Blocks * 512
	}
	return info.Size()
}

func diskSpace(path string) (size, free int64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	block := int64(st.Bsize)                                       //nolint:unconvert // int64 on Linux, uint32 on macOS.
	return int64(st.Blocks) * block, int64(st.Bavail) * block, nil //nolint:gosec // G115: a disk's blocks.
}

func (c *VolumeReadCache) unreserve(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.reserved, path)
}

type volumeCopy struct {
	path  string
	bytes int64
	used  time.Time
	info  os.FileInfo
}

// copies lists the whole copies with the disk space they take.
func (c *VolumeReadCache) copies() ([]volumeCopy, error) {
	paths, err := filepath.Glob(filepath.Join(c.root, "*", "*.ext4"))
	if err != nil {
		return nil, fmt.Errorf("fcvm: list volume copies: %w", err)
	}
	out := make([]volumeCopy, 0, len(paths))
	for _, p := range paths {
		info, err := os.Stat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("fcvm: volume copy: %w", err)
		}
		out = append(out, volumeCopy{path: p, bytes: c.bytesOf(info), used: info.ModTime(), info: info})
	}
	return out, nil
}

// touch records a use in the file's modification time, which survives a
// restart. A failure only makes the copy look older.
func (c *VolumeReadCache) touch(path string) {
	now := c.now()
	_ = os.Chtimes(path, now, now)
}

func syncPath(path string) error {
	f, err := os.Open(path) //nolint:forbidigo // a node-owned volume path.
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// checkWhole replays the journal of a volume file no VM has open.
func (v *SandboxVolumes) checkWhole(ctx context.Context, path string) error {
	return v.replayJournal(ctx, "-p", "-f", path)
}
