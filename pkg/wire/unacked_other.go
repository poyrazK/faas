//go:build !linux

package wire

import (
	"net"
	"time"
)

// LimitUnacked needs TCP_USER_TIMEOUT, which only Linux has.
func LimitUnacked(net.Conn, time.Duration) error { return nil }
