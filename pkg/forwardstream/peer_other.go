//go:build !linux

package forwardstream

import (
	"errors"
	"syscall"
)

// PeerUID needs SO_PEERCRED: unprivileged bridges run only on Linux.
func PeerUID(syscall.Conn) (int, error) {
	return 0, errors.New("bridge peer credentials are supported only on linux")
}
