//go:build !linux

package storage

import (
	"net"
	"time"
)

// limitUnacked needs TCP_USER_TIMEOUT, which only Linux has.
func limitUnacked(net.Conn, time.Duration) error { return nil }
