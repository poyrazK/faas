package wire

import (
	"context"
	"net"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// A peer that is down is retried often: gRPC's default backoff would try it
// three times in this window, and ever more rarely after.
func TestFastReconnectKeepsTryingAPeerThatIsDown(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "s")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	var attempts atomic.Int32
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			attempts.Add(1)
			_ = conn.Close()
		}
	}()
	conn, err := DialContext(context.Background(), "unix://"+socket, nil, FastReconnect())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	for end := time.Now().Add(2500 * time.Millisecond); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		conn.Connect()
	}
	if got := attempts.Load(); got < 5 {
		t.Fatalf("%d connection attempts in 2.5 s, want at least 5", got)
	}
}
