//go:build linux

package fcvm

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// prefetchMinMapping skips the VMM's own small mappings: guest memory
	// is one large writable mapping per memory region.
	prefetchMinMapping = 32 << 20
	// prefetchRangeMax is the most one worker takes at a time.
	prefetchRangeMax = 2 << 20
	// prefetchJoinGapPages joins swapped runs a few resident pages apart
	// into one read.
	prefetchJoinGapPages = 8
	pagemapChunkPages    = 64 << 10
)

// prefetchSwappedMemory reads back the swapped-out memory of the processes
// in a VM's cgroup scope (its Firecracker), with workers readers at once,
// until ctx ends. A thawed guest otherwise takes one fault and one
// decompression per page it touches, on its own vCPUs, one page at a time.
//
// It reads through /proc/<pid>/mem, which faults each page into the VMM's
// address space as the guest's own access would. vmmd holds CAP_SYS_PTRACE
// for it; process_madvise(MADV_WILLNEED) would need CAP_SYS_NICE and does
// nothing for the private file mapping of a VM restored from a snapshot.
// What is read goes to a scratch buffer that is cleared before returning.
func prefetchSwappedMemory(ctx context.Context, scope string, workers int) (PrefetchReport, error) {
	started := time.Now()
	raw, err := os.ReadFile(filepath.Join(scope, "cgroup.procs")) //nolint:forbidigo // the VM's own cgroup
	if err != nil {
		return PrefetchReport{}, fmt.Errorf("prefetch: list processes: %w", err)
	}
	var total atomic.Int64
	var firstErr error
	for _, field := range strings.Fields(string(raw)) {
		pid, err := strconv.Atoi(field)
		if err != nil {
			continue
		}
		if err := prefetchProcess(ctx, pid, max(workers, 1), &total); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return PrefetchReport{Bytes: total.Load(), Took: time.Since(started)}, firstErr
}

func prefetchProcess(ctx context.Context, pid, workers int, total *atomic.Int64) error {
	proc := "/proc/" + strconv.Itoa(pid)
	mappings, err := largeWritableMappings(proc + "/maps")
	if err != nil {
		return fmt.Errorf("prefetch: read maps of %d: %w", pid, err)
	}
	pagemap, err := os.Open(proc + "/pagemap") //nolint:forbidigo // procfs of the VM's own VMM
	if err != nil {
		return fmt.Errorf("prefetch: open pagemap of %d: %w", pid, err)
	}
	defer func() { _ = pagemap.Close() }()
	mem, err := os.Open(proc + "/mem") //nolint:forbidigo // procfs of the VM's own VMM
	if err != nil {
		return fmt.Errorf("prefetch: open mem of %d: %w", pid, err)
	}
	defer func() { _ = mem.Close() }()

	pageSize := uint64(os.Getpagesize())
	ranges := make(chan memRange, 4*workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, prefetchRangeMax)
			defer clear(buf)
			for r := range ranges {
				if ctx.Err() != nil {
					continue
				}
				// A range that went away (the guest freed it, the VM
				// ended) reads short or fails: nothing to bring back.
				n, _ := mem.ReadAt(buf[:r.End-r.Start], int64(r.Start)) //nolint:gosec // user-space addresses fit int64
				total.Add(int64(n))
			}
		}()
	}
	var scanErr error
	swapped := make([]bool, pagemapChunkPages)
	raw := make([]byte, 8*pagemapChunkPages)
scan:
	for _, m := range mappings {
		for addr := m.Start; addr < m.End; addr += pagemapChunkPages * pageSize {
			if ctx.Err() != nil {
				break scan
			}
			pages := min((m.End-addr)/pageSize, pagemapChunkPages)
			n, err := pagemap.ReadAt(raw[:8*pages], int64(addr/pageSize*8)) //nolint:gosec // as above
			if err != nil && !errors.Is(err, io.EOF) {
				scanErr = fmt.Errorf("prefetch: read pagemap of %d: %w", pid, err)
				break scan
			}
			for i := range n / 8 {
				swapped[i] = binary.LittleEndian.Uint64(raw[8*i:])&pagemapSwapped != 0
			}
			for _, r := range swappedRuns(swapped[:n/8], addr, pageSize, prefetchJoinGapPages, prefetchRangeMax) {
				ranges <- r
			}
		}
	}
	close(ranges)
	wg.Wait()
	return scanErr
}

// largeWritableMappings lists the writable mappings of at least
// prefetchMinMapping bytes in a /proc/<pid>/maps file.
func largeWritableMappings(path string) ([]memRange, error) {
	f, err := os.Open(path) //nolint:forbidigo // procfs of the VM's own VMM
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var out []memRange
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 || !strings.HasPrefix(fields[1], "rw") {
			continue
		}
		lo, hi, ok := strings.Cut(fields[0], "-")
		if !ok {
			continue
		}
		start, err1 := strconv.ParseUint(lo, 16, 64)
		end, err2 := strconv.ParseUint(hi, 16, 64)
		if err1 != nil || err2 != nil || end-start < prefetchMinMapping {
			continue
		}
		out = append(out, memRange{Start: start, End: end})
	}
	return out, sc.Err()
}
