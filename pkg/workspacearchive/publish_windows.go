package workspacearchive

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func renameExclusive(parent *os.Root, stage string, target *os.Root, destination string) error {
	src, err := windows.UTF16PtrFromString(filepath.Join(parent.Name(), stage))
	if err != nil {
		return err
	}
	dst, err := windows.UTF16PtrFromString(filepath.Join(target.Name(), destination))
	if err != nil {
		return err
	}
	return windows.MoveFile(src, dst)
}
