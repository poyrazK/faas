//go:build linux

package wire

import (
	"context"
	"net"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// A machine that disappears must not hold calls until TCP gives up:
// connections to nodes carry TCP_USER_TIMEOUT, and a quiet one is probed often
// enough that one lost probe does not end it. The two-machine metal tests
// (pkg/fcvm) check the calls themselves.
func TestDialNodeFindsADeadNode(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	conn, err := dialNodeTCP(context.Background(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	raw, err := conn.(*net.TCPConn).SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	option := func(name int) time.Duration {
		t.Helper()
		var got int
		var optErr error
		if err := raw.Control(func(fd uintptr) { got, optErr = unix.GetsockoptInt(int(fd), unix.IPPROTO_TCP, name) }); err != nil || optErr != nil {
			t.Fatal(err, optErr)
		}
		return time.Duration(got)
	}
	limit := option(unix.TCP_USER_TIMEOUT) * time.Millisecond
	if limit != NodeUnackedLimit {
		t.Fatalf("TCP_USER_TIMEOUT = %s, want %s", limit, NodeUnackedLimit)
	}
	idle, interval := option(unix.TCP_KEEPIDLE)*time.Second, option(unix.TCP_KEEPINTVL)*time.Second
	if idle <= 0 || interval <= 0 || idle+2*interval >= limit {
		t.Fatalf("probes after %s and then every %s: fewer than 3 before %s", idle, interval, limit)
	}
}
