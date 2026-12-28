package fcvm

// adr: 20261227150000 — a volume restored on demand. The volume's file is
// placed at once, sparse, and the session starts on it; each 4 MiB chunk is
// downloaded when something first touches it, and the rest in the
// background. A gate (fanotify pre-access events on Linux) holds every read
// or write of a part that is not there yet until it is.
//
// A chunk that is not loaded reads as zeros, so nothing may take the file at
// face value until the load ends:
//   - a backup clones it with the list of chunks it lacks (partialSuffix)
//     and names the store's chunks for them;
//   - <volume>.loading names the chunks the load started without and
//     <volume>.loaded logs those since written, so a restarted vmmd goes on
//     where the last one stopped. A chunk is logged before its access is let
//     through, so an unlogged one holds nothing the guest wrote;
//   - every file that only makes sense with that list has a name of its own
//     (.loading…): a vmmd from before on-demand loading, after a rollback,
//     then finds a volume without a backup and restores it whole, and
//     uploads no clone that lacks chunks;
//   - after a host restart the log may be ahead of the file, so the volume
//     is dropped and comes from its newest backup again.

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

const (
	volumeLoadingSuffix = ".loading"
	volumeLoadedSuffix  = ".loaded"
	// These stand for the .backup… files (sandbox_volume_backup.go) while
	// the volume loads, or for a clone taken then, whose missing chunks
	// volumeLoadingPartialInfix lists.
	volumeLoadingManifestSuffix = ".loading.json"
	volumeLoadingTakenSuffix    = ".loading-taken"
	volumeLoadingPendingInfix   = ".loading-pending-"
	volumeLoadingBaseInfix      = ".loading-base-"
	volumeLoadingPartialInfix   = ".loading-partial-"
	// volumeLoadWorkers is how many chunks a load downloads in the
	// background; one the guest waits for is downloaded beside them.
	volumeLoadWorkers = 4
	// volumeLoadDemandTimeout bounds how long an access waits for its chunk
	// before the guest gets an I/O error.
	volumeLoadDemandTimeout = 60 * time.Second
	volumeLoadRetryMax      = 5 * time.Second
	// volumeLoadAbsentWait is how long an absent chunk is looked for again:
	// a store may answer so for one that is there.
	volumeLoadAbsentWait = 10 * time.Second
)

// errVolumeReplaced is a load record left beside another file: an older vmmd
// restored the volume whole after a rollback.
var errVolumeReplaced = errors.New("fcvm: the volume was replaced since its load began")

// errVolumeLoadStopped answers a wait on a load whose volume was removed.
var errVolumeLoadStopped = errors.New("fcvm: the volume's load was stopped")

// volumeGate holds accesses to watched files until their data is there. An
// implementation calls ensure for each one, with the file it is of.
type volumeGate interface {
	// Watch gates every later open of path. Files opened before are not.
	Watch(path string) error
	// Unwatch ends Watch. An access it already holds is still answered.
	Unwatch(path string) error
	Close() error
}

// volumeGateEnsure makes bytes [off, off+n) of a watched file readable; n 0
// is the rest of the file.
type volumeGateEnsure func(id volumeFileID, off, n int64) error

// volumeFileID is a file's identity on this host.
type volumeFileID struct{ dev, ino uint64 }

// SandboxVolumeLoads configures loading on demand.
type SandboxVolumeLoads struct {
	Store storage.StorageBackend
	Log   *slog.Logger
	// Observe records a load ("SandboxVolumeLoad") and each chunk an access
	// waited for ("SandboxVolumeDemandChunk").
	Observe func(op string, d time.Duration, err error)
	// KeepGate keeps the gate's descriptor open past this process, so the
	// VMs of a vmmd that dies wait instead of reading zeros. Nil in tests.
	KeepGate func(*os.File) error
}

type volumeLoader struct {
	SandboxVolumeLoads
	gate   volumeGate
	bootID string
	// absentWait is volumeLoadAbsentWait, shorter in tests.
	absentWait time.Duration

	mu     sync.Mutex
	byPath map[string]*volumeLoad
	byFile map[volumeFileID]*volumeLoad
}

// volumeLoadRecord is the <volume>.loading file.
type volumeLoadRecord struct {
	BootID string `json:"boot_id"`
	// SizeBytes is the volume's size as the load began.
	SizeBytes int64  `json:"size_bytes"`
	AccountID string `json:"account_id"`
	// Inode is the volume file's.
	Inode uint64 `json:"inode"`
	// Missing are the chunks the file lacked, by index.
	Missing map[int]string `json:"missing"`
}

// volumeLoad is one volume being loaded.
type volumeLoad struct {
	l      *volumeLoader
	path   string
	id     volumeFileID
	size   int64
	file   *os.File // opened before the gate watched the path
	log    *os.File
	reader *volbackup.ChunkReader
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{} // the background load ended

	// writes: a chunk is written and logged under its read side; a clone is
	// taken under its write side, so it holds whole chunks.
	writes sync.RWMutex

	mu       sync.Mutex
	missing  map[int]string
	inFlight map[int]*chunkFetch
}

type chunkFetch struct {
	done chan struct{}
	err  error
}

// EnableLoads turns loading on demand on. It fails where the host cannot
// gate file accesses; volumes are then restored whole, as before.
func (v *SandboxVolumes) EnableLoads(c SandboxVolumeLoads) error {
	boot, err := hostBootID()
	if err != nil {
		return err
	}
	l := &volumeLoader{SandboxVolumeLoads: c, bootID: boot, absentWait: volumeLoadAbsentWait, byPath: map[string]*volumeLoad{}, byFile: map[volumeFileID]*volumeLoad{}}
	gate, err := openVolumeGate(l.ensure, c.KeepGate)
	if err != nil {
		return err
	}
	l.gate = gate
	v.loader = l
	return nil
}

func (l *volumeLoader) observe(op string, started time.Time, err error) {
	if l.Observe != nil {
		l.Observe(op, time.Since(started), err)
	}
}

func (l *volumeLoader) logger() *slog.Logger {
	if l.Log != nil {
		return l.Log
	}
	return slog.New(slog.DiscardHandler)
}

// ensure is the gate's: it waits until the access's chunks are loaded.
func (l *volumeLoader) ensure(id volumeFileID, off, n int64) error {
	l.mu.Lock()
	load := l.byFile[id]
	l.mu.Unlock()
	if load == nil {
		// A watched file without a load is one being removed.
		return errVolumeLoadStopped
	}
	return load.ensureRange(off, n)
}

func (ld *volumeLoad) ensureRange(off, n int64) error {
	end := ld.size
	if n > 0 && off+n < end {
		end = off + n
	}
	if off >= end {
		return nil
	}
	first, last := int(off/volbackup.ChunkBytes), int((end-1)/volbackup.ChunkBytes)
	ctx, cancel := context.WithTimeout(ld.ctx, volumeLoadDemandTimeout)
	defer cancel()
	// Mostly one chunk, or two for an access across a boundary.
	for i := first; i <= last; i++ {
		if !ld.lacks(i) {
			continue
		}
		started := time.Now()
		err := ld.fetch(ctx, i)
		ld.l.observe("SandboxVolumeDemandChunk", started, err)
		if err != nil {
			ld.l.logger().Warn("sandbox: a volume chunk an access waits for could not be loaded", "volume", ld.path, "chunk", i, "err", err)
			return err
		}
	}
	return nil
}

func (ld *volumeLoad) lacks(i int) bool {
	ld.mu.Lock()
	defer ld.mu.Unlock()
	return ld.missing[i] != ""
}

// fetch loads chunk i, or waits for the caller already loading it. It
// retries until ctx ends; a corrupt chunk fails at once, an absent one soon.
func (ld *volumeLoad) fetch(ctx context.Context, i int) error {
	for {
		ld.mu.Lock()
		hash := ld.missing[i]
		if hash == "" {
			ld.mu.Unlock()
			return nil
		}
		f := ld.inFlight[i]
		mine := f == nil
		if mine {
			f = &chunkFetch{done: make(chan struct{})}
			ld.inFlight[i] = f
		}
		ld.mu.Unlock()
		if !mine {
			select {
			case <-f.done:
			case <-ctx.Done():
				return ctx.Err()
			}
			if f.err != nil && permanentChunkError(f.err) {
				return f.err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			continue // loaded, or the other caller gave up: look again
		}
		f.err = ld.load(ctx, i, hash)
		ld.mu.Lock()
		delete(ld.inFlight, i)
		ld.mu.Unlock()
		close(f.done)
		return f.err
	}
}

func permanentChunkError(err error) bool {
	return errors.Is(err, volbackup.ErrChunkCorrupt) || errors.Is(err, storage.ErrNotFound)
}

func (ld *volumeLoad) load(ctx context.Context, i int, hash string) error {
	started := time.Now()
	start := int64(i) * volbackup.ChunkBytes
	want := min(int64(volbackup.ChunkBytes), ld.size-start)
	wait := 50 * time.Millisecond
	for {
		data, err := ld.reader.Read(ctx, hash, want)
		if err == nil {
			return ld.place(i, start, data)
		}
		if errors.Is(err, volbackup.ErrChunkCorrupt) || errors.Is(err, storage.ErrNotFound) && time.Since(started) >= ld.l.absentWait {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("fcvm: load volume chunk %d: %w", i, errors.Join(ctx.Err(), err))
		case <-time.After(wait):
		}
		wait = min(2*wait, volumeLoadRetryMax)
	}
}

// place writes a chunk and logs it, and only then counts it as loaded.
func (ld *volumeLoad) place(i int, start int64, data []byte) error {
	ld.writes.RLock()
	defer ld.writes.RUnlock()
	if _, err := ld.file.WriteAt(data, start); err != nil {
		return fmt.Errorf("fcvm: write volume chunk %d: %w", i, err)
	}
	ld.mu.Lock()
	defer ld.mu.Unlock()
	var rec [4]byte
	binary.LittleEndian.PutUint32(rec[:], uint32(i)) //nolint:gosec // G115: a volume has far fewer chunks.
	if _, err := ld.log.Write(rec[:]); err != nil {
		return fmt.Errorf("fcvm: log volume chunk %d: %w", i, err)
	}
	delete(ld.missing, i)
	return nil
}

// run loads the rest in the background and ends the load.
func (ld *volumeLoad) run() {
	defer close(ld.done)
	started := time.Now()
	ld.mu.Lock()
	total := len(ld.missing)
	todo := make([]int, 0, total)
	for i := range ld.missing {
		todo = append(todo, i)
	}
	ld.mu.Unlock()
	slices.Sort(todo)
	next := make(chan int)
	var wg sync.WaitGroup
	var errMu sync.Mutex
	var failed error
	for range volumeLoadWorkers {
		wg.Go(func() {
			for i := range next {
				if err := ld.fetch(ld.ctx, i); err != nil {
					errMu.Lock()
					failed = errors.Join(failed, err)
					errMu.Unlock()
				}
			}
		})
	}
	for _, i := range todo {
		if ld.ctx.Err() != nil {
			break
		}
		next <- i
	}
	close(next)
	wg.Wait()
	if ld.ctx.Err() != nil {
		return // stopped: whoever stopped it removes its files
	}
	ld.l.observe("SandboxVolumeLoad", started, failed)
	if failed != nil {
		// Its gate stays: an access to a chunk that cannot be loaded gets
		// an I/O error, never zeros.
		ld.l.logger().Error("sandbox: a volume could not be loaded whole", "volume", ld.path, "err", failed)
		return
	}
	if err := ld.finish(); err != nil {
		ld.l.logger().Warn("sandbox: end a volume load", "volume", ld.path, "err", err)
		return
	}
	ld.l.logger().Info("sandbox: volume loaded", "volume", ld.path, "chunks", total, "ms", time.Since(started).Milliseconds())
}

// finish turns a whole volume into an ordinary one: its data reaches the
// disk before the record that says it may lack some goes.
func (ld *volumeLoad) finish() error {
	if err := ld.file.Sync(); err != nil {
		return err
	}
	ld.writes.Lock()
	defer ld.writes.Unlock()
	if ld.ctx.Err() != nil {
		return nil
	}
	for from, to := range map[string]string{volumeLoadingManifestSuffix: volumeBackupManifestSuffix, volumeLoadingTakenSuffix: volumeBackupTakenSuffix} {
		if err := os.Rename(ld.path+from, ld.path+to); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.Remove(ld.path + volumeLoadingSuffix); err != nil {
		return err
	}
	_ = os.Remove(ld.path + volumeLoadedSuffix)
	return ld.l.gate.Unwatch(ld.path)
	// The load stays in byFile, with nothing missing, to answer accesses
	// the gate held before Unwatch. Removing the volume forgets it.
}

// loadLazily places the volume at path, size bytes, with the missing chunks
// still to come, and starts loading them. base, when not "", is a local file
// holding the others, cloned; otherwise they are zeros.
func (l *volumeLoader) loadLazily(accountID, path, base string, size int64, missing map[int]string) (err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("fcvm: volume dir: %w", err)
	}
	tmp := path + ".restore"
	_ = os.Remove(tmp)
	defer func() {
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	if base != "" {
		if _, err := storage.CloneFile(tmp, base); err != nil {
			return fmt.Errorf("fcvm: clone volume: %w", err)
		}
	} else {
		f, err := os.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return fmt.Errorf("fcvm: create volume: %w", err)
		}
		err = f.Truncate(size)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return fmt.Errorf("fcvm: size volume: %w", err)
		}
	}
	info, err := os.Stat(tmp)
	if err != nil {
		return err
	}
	id, err := volumeFileIDOfInfo(info)
	if err != nil {
		return err
	}
	rec := volumeLoadRecord{BootID: l.bootID, SizeBytes: size, AccountID: accountID, Inode: id.ino, Missing: missing}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	_ = os.Remove(path + volumeLoadedSuffix)
	if err := writeFileSync(path+volumeLoadingSuffix, raw); err != nil {
		return fmt.Errorf("fcvm: record volume load: %w", err)
	}
	if err := l.start(tmp, path, rec); err != nil {
		_ = os.Remove(path + volumeLoadingSuffix)
		return err
	}
	return nil
}

// start opens the file at from, gates it, gives it the name path and loads
// it.
func (l *volumeLoader) start(from, path string, rec volumeLoadRecord) (err error) {
	ld := &volumeLoad{l: l, path: path, size: rec.SizeBytes, done: make(chan struct{}), missing: map[int]string{}, inFlight: map[int]*chunkFetch{}}
	for i, h := range rec.Missing {
		if h != "" {
			ld.missing[i] = h
		}
	}
	defer func() {
		if err != nil {
			ld.close()
		}
	}()
	if ld.file, err = os.OpenFile(from, os.O_RDWR, 0); err != nil {
		return fmt.Errorf("fcvm: open volume: %w", err)
	}
	if ld.id, err = volumeFileIDOf(ld.file); err != nil {
		return err
	}
	if ld.log, err = os.OpenFile(path+volumeLoadedSuffix, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600); err != nil {
		return fmt.Errorf("fcvm: volume load log: %w", err)
	}
	if ld.reader, err = volbackup.NewChunkReader(l.Store, rec.AccountID); err != nil {
		return err
	}
	ld.ctx, ld.cancel = context.WithCancel(context.Background())
	l.mu.Lock()
	l.byPath[path], l.byFile[ld.id] = ld, ld
	l.mu.Unlock()
	if err = l.gate.Watch(from); err == nil && from != path {
		err = os.Rename(from, path)
	}
	if err != nil {
		_ = l.gate.Unwatch(from)
		l.forget(ld)
		return fmt.Errorf("fcvm: gate volume: %w", err)
	}
	go ld.run()
	return nil
}

func (ld *volumeLoad) close() {
	if ld.cancel != nil {
		ld.cancel()
	}
	if ld.file != nil {
		_ = ld.file.Close()
	}
	if ld.log != nil {
		_ = ld.log.Close()
	}
	if ld.reader != nil {
		ld.reader.Close()
	}
}

func (l *volumeLoader) forget(ld *volumeLoad) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byPath[ld.path] == ld {
		delete(l.byPath, ld.path)
	}
	if l.byFile[ld.id] == ld {
		delete(l.byFile, ld.id)
	}
}

func (l *volumeLoader) at(path string) *volumeLoad {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.byPath[path]
}

// stop ends path's load, whose volume is about to be removed or replaced:
// no VM uses it.
func (l *volumeLoader) stop(path string) {
	if l == nil {
		return
	}
	ld := l.at(path)
	if ld == nil {
		return
	}
	ld.cancel()
	<-ld.done
	_ = l.gate.Unwatch(path)
	l.forget(ld)
	ld.close()
}

// clone clones a loading volume to dst and returns the chunks the clone
// lacks. ok is false when path is not loading.
func (l *volumeLoader) clone(dst, path string) (missing map[int]string, ok bool, err error) {
	ld := l.at(path)
	if ld == nil {
		return nil, false, nil
	}
	ld.writes.Lock()
	defer ld.writes.Unlock()
	ld.mu.Lock()
	missing = make(map[int]string, len(ld.missing))
	for i, h := range ld.missing {
		missing[i] = h
	}
	ld.mu.Unlock()
	if len(missing) == 0 {
		return nil, false, nil
	}
	if _, err := storage.CloneOpenFile(dst, ld.file); err != nil {
		return nil, true, err
	}
	// The clone outlives a host restart, which its volume does not: what the
	// list does not name must be on disk.
	return missing, true, syncFile(dst)
}

func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	err = f.Sync()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// Loading reports whether the session's volume on this node still lacks
// data, in this process or as a previous one left it.
func (v *SandboxVolumes) Loading(accountID, sandboxID string) bool {
	path, err := v.Path(accountID, sandboxID)
	if err != nil {
		return false
	}
	return volumeLoading(path)
}

func volumeLoading(path string) bool {
	_, err := os.Stat(path + volumeLoadingSuffix)
	return err == nil
}

// AnyLoading reports whether one of a VM's named volumes still lacks data.
func (v *SandboxVolumes) AnyLoading(drives []SandboxNamedVolumeDrive) bool {
	return slices.ContainsFunc(drives, func(d SandboxNamedVolumeDrive) bool { return volumeLoading(d.Path) })
}

// EndLoadingVolumeUsers kills every process that has a volume open which a
// previous vmmd was still loading, and waits for it to go. Call it before
// that vmmd's gate closes and before RecoverLoads.
func (v *SandboxVolumes) EndLoadingVolumeUsers() (killed int, err error) {
	if v == nil || v.Root == "" {
		return 0, nil
	}
	records, _ := filepath.Glob(filepath.Join(v.Root, "*", "*.ext4"+volumeLoadingSuffix))
	loading := map[volumeFileID]bool{}
	for _, record := range records {
		info, err := os.Stat(strings.TrimSuffix(record, volumeLoadingSuffix))
		if err != nil {
			continue // its volume is gone: nothing to read
		}
		id, err := volumeFileIDOfInfo(info)
		if err != nil {
			return 0, err
		}
		if rec, err := readLoadRecord(record); err == nil && rec.Inode != id.ino {
			continue // replaced by a whole one
		}
		loading[id] = true
	}
	if len(loading) == 0 {
		return 0, nil
	}
	ended := map[int]bool{}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		users := fileUsers("/proc", loading)
		if len(users) == 0 {
			return len(ended), nil
		}
		if time.Now().After(deadline) {
			return len(ended), fmt.Errorf("fcvm: processes %v still use volumes that were loading", users)
		}
		for _, pid := range users {
			if !ended[pid] {
				ended[pid] = true
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	}
}

// fileUsers lists the other processes with one of files open.
func fileUsers(proc string, files map[volumeFileID]bool) []int {
	fds, _ := filepath.Glob(filepath.Join(proc, "[0-9]*", "fd", "*"))
	var out []int
	for _, fd := range fds {
		pid, err := strconv.Atoi(filepath.Base(filepath.Dir(filepath.Dir(fd))))
		if err != nil || pid == os.Getpid() || slices.Contains(out, pid) {
			continue
		}
		info, err := os.Stat(fd)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if id, err := volumeFileIDOfInfo(info); err == nil && files[id] {
			out = append(out, pid)
		}
	}
	return out
}

func volumeFileIDOf(f *os.File) (volumeFileID, error) {
	info, err := f.Stat()
	if err != nil {
		return volumeFileID{}, err
	}
	return volumeFileIDOfInfo(info)
}

func volumeFileIDOfInfo(info os.FileInfo) (volumeFileID, error) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return volumeFileID{}, errors.New("fcvm: a volume file has no inode")
	}
	return volumeFileID{dev: uint64(st.Dev), ino: st.Ino}, nil //nolint:gosec,unconvert,nolintlint // the device's type differs by platform.
}

// RecoverLoads goes on with the loads a previous vmmd left. Call it once no
// VM of that vmmd's loading volumes runs. A load it cannot go on with drops
// the volume, whose newest backup is restored when it is next used; clones of
// it still to upload stay, as they may be that backup.
func (v *SandboxVolumes) RecoverLoads() (resumed, dropped int) {
	if v == nil || v.Root == "" {
		return 0, 0
	}
	records, _ := filepath.Glob(filepath.Join(v.Root, "*", "*.ext4"+volumeLoadingSuffix))
	for _, record := range records {
		path := strings.TrimSuffix(record, volumeLoadingSuffix)
		if err := v.recoverLoad(path, record); err != nil {
			if v.loader != nil {
				v.loader.logger().Warn("sandbox: a volume load cannot go on; its newest backup is used next", "volume", path, "err", err)
			}
			if errors.Is(err, errVolumeReplaced) {
				v.dropLoadRecord(path)
				continue
			}
			v.dropLoadingVolume(path)
			dropped++
			continue
		}
		resumed++
	}
	return resumed, dropped
}

func readLoadRecord(record string) (rec volumeLoadRecord, err error) {
	raw, err := os.ReadFile(record) //nolint:forbidigo // a node-owned file beside the volume.
	if err == nil {
		err = json.Unmarshal(raw, &rec)
	}
	return rec, err
}

// dropLoadingVolume deletes a volume that lacks data, and what the node keeps
// of it, except clones still to upload.
func (v *SandboxVolumes) dropLoadingVolume(path string) {
	v.loader.stop(path)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return // the record stays: it must not read as whole
	}
	for _, f := range volumeSideFiles(path) {
		rest := strings.TrimPrefix(f, path)
		if strings.HasPrefix(rest, volumeBackupPendingInfix) || strings.HasPrefix(rest, volumeLoadingPendingInfix) {
			continue
		}
		if id, ok := strings.CutPrefix(rest, volumeLoadingPartialInfix); ok {
			if _, err := os.Stat(path + volumeLoadingPendingInfix + id); err == nil {
				continue
			}
		}
		_ = os.Remove(f)
	}
	v.dropLoadRecord(path)
}

func (v *SandboxVolumes) recoverLoad(path, record string) error {
	rec, err := readLoadRecord(record)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if id, err := volumeFileIDOfInfo(info); err != nil {
		return err
	} else if id.ino != rec.Inode {
		return errVolumeReplaced
	}
	if v.loader == nil {
		return errors.New("loading on demand is off")
	}
	if rec.BootID != v.loader.bootID {
		return errors.New("the host restarted")
	}
	loaded, err := os.ReadFile(path + volumeLoadedSuffix) //nolint:forbidigo // as above.
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// A torn last entry is a chunk that was never let through.
	whole := len(loaded) / 4 * 4
	for ; len(loaded) >= 4; loaded = loaded[4:] {
		delete(rec.Missing, int(binary.LittleEndian.Uint32(loaded)))
	}
	if len(loaded) > 0 {
		if err := os.Truncate(path+volumeLoadedSuffix, int64(whole)); err != nil {
			return err
		}
	}
	return v.loader.start(path, path, rec)
}

// missingChunks lists a backup's chunks that hold data.
func missingChunks(m volbackup.Manifest) map[int]string {
	out := map[int]string{}
	for i, h := range m.Chunks {
		if h != "" {
			out[i] = h
		}
	}
	return out
}

func readPartial(path, id string) (map[int]string, error) {
	raw, err := os.ReadFile(path + volumeLoadingPartialInfix + id) //nolint:forbidigo // a node-owned file beside the volume.
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var missing map[int]string
	if err := json.Unmarshal(raw, &missing); err != nil {
		return nil, err
	}
	return missing, nil
}

func writePartial(path, id string, missing map[int]string) error {
	raw, err := json.Marshal(missing)
	if err != nil {
		return err
	}
	return writeFileSync(path+volumeLoadingPartialInfix+id, raw)
}

// writeFileSync places a file whole: what it says is on disk before its
// name is.
func writeFileSync(path string, raw []byte) (err error) {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

func hostBootID() (string, error) {
	f, err := os.Open("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", fmt.Errorf("fcvm: host boot id: %w", err)
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, 128))
	if err != nil {
		return "", fmt.Errorf("fcvm: host boot id: %w", err)
	}
	return strings.TrimSpace(string(raw)), nil
}
