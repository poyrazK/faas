package executor

import (
	"errors"
	"io"

	"golang.org/x/sys/unix"

	"github.com/onebox-faas/faas/pkg/executionproto"
)

// scratchFullBytes is the free space below which a failed Run's disk counts
// as full. A write that met ENOSPC first fills what was left.
const scratchFullBytes = 64 << 10

func diskFull(err error) bool { return errors.Is(err, unix.ENOSPC) }

// scratchFailure is the failure code of a Run that failed with code: a full
// disk is reported by name, because the program's own error only reaches the
// caller when its stderr does.
func scratchFailure(dir, code string) string {
	if free, err := freeBytes(dir); err == nil && free < scratchFullBytes {
		return executionproto.FailureDiskFull
	}
	return code
}

// freeBytes is a variable so tests can fill a disk without filling one.
var freeBytes = func(dir string) (uint64, error) {
	var fs unix.Statfs_t
	if err := unix.Statfs(dir, &fs); err != nil {
		return 0, err
	}
	return uint64(fs.Bavail) * uint64(fs.Bsize), nil //nolint:gosec // block counts and sizes are never negative
}

// spillWriter writes to dst until its disk is full and drops the rest. The
// host reads the guest's result only after it has sent every input file, so
// an early return would lose the reason.
type spillWriter struct {
	dst  io.Writer
	full error
}

func (w *spillWriter) Write(p []byte) (int, error) {
	if w.full != nil {
		return len(p), nil //nolint:nilerr // kept in w.full, which the caller reports once the transfer is over
	}
	n, err := w.dst.Write(p)
	if diskFull(err) {
		w.full = err
		return len(p), nil
	}
	return n, err
}
