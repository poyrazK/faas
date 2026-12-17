//go:build linux

package storage

import (
	"bytes"
	"context"
	"os"

	"golang.org/x/sys/unix"
)

// sparsifyClonedDrive keeps data blocks shared and skips existing holes.
// Only release verified zero pages, coalescing runs across read boundaries.
func sparsifyClonedDrive(ctx context.Context, f *os.File) error {
	buf := make([]byte, 256<<10)
	zero := make([]byte, pageSize)
	return forEachDataExtent(f, func(start, end int64) error {
		hole := start
		for off := start; off < end; {
			if err := ctx.Err(); err != nil {
				return err
			}
			chunk := buf[:min(int64(len(buf)), end-off)]
			if _, err := f.ReadAt(chunk, off); err != nil {
				return err
			}
			for len(chunk) > 0 {
				n := min(pageSize, len(chunk))
				if !bytes.Equal(chunk[:n], zero[:n]) {
					if hole < off {
						if err := punchHole(f, hole, off-hole); err != nil {
							return err
						}
					}
					hole = off + int64(n)
				}
				off += int64(n)
				chunk = chunk[n:]
			}
		}
		if hole < end {
			return punchHole(f, hole, end-hole)
		}
		return nil
	})
}

func punchHole(f *os.File, off, length int64) error {
	return unix.Fallocate(int(f.Fd()), unix.FALLOC_FL_PUNCH_HOLE|unix.FALLOC_FL_KEEP_SIZE, off, length)
}

// punchHoles deallocates ranges CopySparse skipped. Every range is all zero in
// the source and was never written to f, so a reader sees the same zero bytes
// before and after; only blocks the filesystem allocated speculatively are
// released. It is best-effort: a filesystem without hole punching (or an
// error) leaves the file correct, merely larger.
func punchHoles(f *os.File, holes []fileRange) {
	for _, h := range holes {
		if err := punchHole(f, h.off, h.length); err != nil {
			return
		}
	}
}
