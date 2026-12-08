package workspacearchive

import (
	"os"

	"golang.org/x/sys/unix"
)

func renameExclusive(parent *os.Root, stage, destination string) error {
	dir, err := parent.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	fd := int(dir.Fd())
	return unix.Renameat2(fd, stage, fd, destination, unix.RENAME_NOREPLACE)
}
