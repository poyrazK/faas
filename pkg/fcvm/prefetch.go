package fcvm

import "time"

// PrefetchReport says what one prefetch of a thawed VM's memory did.
type PrefetchReport struct {
	// Bytes is the swapped-out memory that was read back in.
	Bytes int64
	Took  time.Duration
}

// memRange is [Start, End) in a process's address space.
type memRange struct{ Start, End uint64 }

// swappedRuns turns "is this page swapped out" for the pages from base on
// into address ranges. Runs separated by at most joinGap
// pages are joined, and no range is longer than maxBytes, so several workers
// can share them.
func swappedRuns(swapped []bool, base, pageSize uint64, joinGap int, maxBytes uint64) []memRange {
	var out []memRange
	gap := joinGap + 1
	for i, isSwapped := range swapped {
		if !isSwapped {
			gap++
			continue
		}
		addr := base + uint64(i)*pageSize
		if n := len(out); n > 0 && gap <= joinGap && addr+pageSize-out[n-1].Start <= maxBytes {
			out[n-1].End = addr + pageSize
		} else {
			out = append(out, memRange{Start: addr, End: addr + pageSize})
		}
		gap = 0
	}
	return out
}
