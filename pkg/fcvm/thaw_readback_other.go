//go:build !linux

package fcvm

import "context"

// readBackSwapped does nothing: only Linux hosts compress frozen guests.
func readBackSwapped(context.Context, int, int) (int64, error) { return 0, nil }
