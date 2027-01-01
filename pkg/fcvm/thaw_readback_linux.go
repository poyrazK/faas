//go:build linux

package fcvm

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"golang.org/x/sys/unix"
)

// readBackSegment is the address range one worker takes at a time.
const readBackSegment = 2 << 20

// maxReadBackRuns is IOV_MAX: the page runs one process_vm_readv takes.
const maxReadBackRuns = 1024

// readBackSwapped faults the swapped pages of pid back in with workers
// threads, and returns the bytes it read. The guest faults pages in one vCPU
// and one page at a time; this decompresses ahead of it. Reading another
// process's memory maps the page there as the process's own read would, and
// works for anonymous guest memory and for private copies over a snapshot
// file alike, where MADV_WILLNEED ignores the latter. A page the guest wants
// meanwhile is either ready or waited for once. It stops when ctx ends.
func readBackSwapped(ctx context.Context, pid, workers int) (int64, error) {
	maps, err := os.ReadFile(fmt.Sprintf("/proc/%d/maps", pid))
	if err != nil {
		return 0, err
	}
	pagemap, err := os.Open(fmt.Sprintf("/proc/%d/pagemap", pid))
	if err != nil {
		return 0, err
	}
	defer func() { _ = pagemap.Close() }()
	var segments [][2]int64
	for _, line := range strings.Split(string(maps), "\n") {
		// parseMapsLine leaves out anonymous mappings, which these mostly are.
		addrs, _, _ := strings.Cut(line, " ")
		from, to, _ := strings.Cut(addrs, "-")
		start, ok := parseHexAddr(from)
		end, ok2 := parseHexAddr(to)
		if !ok || !ok2 {
			continue
		}
		for at := start; at < end; at += readBackSegment {
			segments = append(segments, [2]int64{at, min(at+readBackSegment, end)})
		}
	}
	var next, total atomic.Int64
	var wg sync.WaitGroup
	errs := make([]error, workers)
	for w := range workers {
		wg.Go(func() {
			r := segmentReader{pid: pid, pagemap: pagemap, page: int64(os.Getpagesize())}
			// No guest memory stays behind in vmmd's heap.
			defer func() { clear(r.scratch[:]) }()
			for ctx.Err() == nil {
				i := next.Add(1) - 1
				if i >= int64(len(segments)) {
					return
				}
				n, err := r.read(segments[i][0], segments[i][1])
				total.Add(n)
				if err != nil {
					errs[w] = err
					return
				}
			}
		})
	}
	wg.Wait()
	return total.Load(), errors.Join(errs...)
}

// segmentReader reads the swapped pages of one segment at a time into a
// scratch buffer it never looks at.
type segmentReader struct {
	pid     int
	pagemap *os.File
	page    int64
	entries [readBackSegment / 4096 * 8]byte
	scratch [readBackSegment]byte
	runs    []unix.RemoteIovec
}

func (r *segmentReader) read(start, end int64) (int64, error) {
	want := r.swappedRuns(start, end)
	if want == 0 || len(r.runs) > maxReadBackRuns {
		return 0, nil
	}
	n, err := unix.ProcessVMReadv(r.pid, []unix.Iovec{localIovec(r.scratch[:want])}, r.runs, 0)
	if err != nil && !errors.Is(err, unix.EFAULT) {
		return 0, fmt.Errorf("read back swapped memory: %w", err)
	}
	return int64(max(n, 0)), nil
}

// swappedRuns collects the segment's swapped pages in r.runs, neighbours
// joined, and returns their bytes.
func (r *segmentReader) swappedRuns(start, end int64) (want int) {
	r.runs = r.runs[:0]
	b := r.entries[:(end-start)/r.page*8]
	if _, err := r.pagemap.ReadAt(b, start/r.page*8); err != nil {
		// vsyscall and mappings that went away meanwhile have no entries.
		return 0
	}
	open := false
	for i := range int64(len(b) / 8) {
		if binary.LittleEndian.Uint64(b[i*8:])&pagemapSwapped == 0 {
			open = false
			continue
		}
		if open {
			r.runs[len(r.runs)-1].Len += int(r.page)
		} else {
			r.runs = append(r.runs, unix.RemoteIovec{Base: uintptr(start + i*r.page), Len: int(r.page)})
			open = true
		}
		want += int(r.page)
	}
	return want
}

func localIovec(b []byte) unix.Iovec {
	v := unix.Iovec{Base: &b[0]}
	v.SetLen(len(b))
	return v
}
