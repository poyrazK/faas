//go:build !linux

package storage

import (
	"context"
	"os"
)

// cloneInto always declines the clone on this platform.
func sparsifyClonedDrive(context.Context, *os.File) error { return nil }

func punchHoles(*os.File, []fileRange) {}
