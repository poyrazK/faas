//go:build !linux && !darwin && !windows

package workspacearchive

import (
	"errors"
	"os"
)

func renameExclusive(*os.Root, string, string) error { return errors.ErrUnsupported }
