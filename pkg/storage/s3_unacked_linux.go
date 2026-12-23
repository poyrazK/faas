//go:build linux

package storage

import (
	"fmt"
	"net"
	"time"

	"golang.org/x/sys/unix"
)

// limitUnacked makes the kernel drop conn once data it sent stays
// unacknowledged for limit (TCP_USER_TIMEOUT). Without it a silent peer is
// noticed only after tcp_retries2 retransmits, about 15 minutes.
func limitUnacked(conn net.Conn, limit time.Duration) error {
	tcp, ok := conn.(*net.TCPConn)
	if !ok || limit <= 0 {
		return nil
	}
	raw, err := tcp.SyscallConn()
	if err != nil {
		return fmt.Errorf("storage: tcp user timeout: %w", err)
	}
	var setErr error
	if err := raw.Control(func(fd uintptr) {
		setErr = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_USER_TIMEOUT, int(limit.Milliseconds()))
	}); err != nil {
		return fmt.Errorf("storage: tcp user timeout: %w", err)
	}
	if setErr != nil {
		return fmt.Errorf("storage: tcp user timeout: %w", setErr)
	}
	return nil
}
