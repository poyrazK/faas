package agentproxy

import (
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

// socketCounters reads the bytes conn's peer sent and acknowledged from the
// kernel's TCP_INFO, so an open connection's traffic is known while splice
// carries it.
func socketCounters(conn net.Conn) func() (up, down int64, ok bool) {
	sc, ok := conn.(syscall.Conn)
	if !ok {
		return nil
	}
	return func() (up, down int64, ok bool) {
		raw, err := sc.SyscallConn()
		if err != nil {
			return 0, 0, false
		}
		var info *unix.TCPInfo
		var infoErr error
		if err := raw.Control(func(fd uintptr) {
			info, infoErr = unix.GetsockoptTCPInfo(int(fd), unix.IPPROTO_TCP, unix.TCP_INFO)
		}); err != nil || infoErr != nil {
			return 0, 0, false
		}
		return int64(info.Bytes_received), int64(info.Bytes_acked), true
	}
}
