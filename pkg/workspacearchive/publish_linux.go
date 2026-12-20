package workspacearchive

import (
	"os"

	"golang.org/x/sys/unix"
)

func renameExclusive(parent *os.Root, stage string, target *os.Root, destination string) error {
	dir, err := parent.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	dst := dir
	if parent != target {
		dst, err = target.Open(".")
		if err != nil {
			return err
		}
		defer func() { _ = dst.Close() }()
	}
	return unix.Renameat2(int(dir.Fd()), stage, int(dst.Fd()), destination, unix.RENAME_NOREPLACE)
}
