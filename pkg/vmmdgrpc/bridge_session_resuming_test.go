package vmmdgrpc

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/instancebridge"
)

// A session a quiet gate refused after its resume wait (vmmd restarting)
// is a retryable Unavailable naming instance_resuming, for every kind,
// never a guest dial failure.
func TestBridgeSessionRefusedWhileResuming(t *testing.T) {
	dir, err := os.MkdirTemp("", "ibr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "data.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	counters := &instancebridge.Counters{ResumeWait: 20 * time.Millisecond}
	counters.Quiesce(0)
	var d net.Dialer
	sessions := instancebridge.Split(ctx, ln, &instancebridge.Sessions{GuestIP: "127.0.0.1", Dial: d.DialContext, Counters: counters})
	go func() {
		for {
			c, err := sessions.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()

	for _, kind := range []string{instancebridge.KindRaw, instancebridge.KindTCP, instancebridge.KindUDP} {
		_, err := dialBridgeSession(t.Context(), path, bridgeIdentity{}, kind, 8080)
		if status.Code(err) != codes.Unavailable || !strings.Contains(err.Error(), instancebridge.ResumingPrefix) {
			t.Fatalf("%s session at a quiet gate = %v, want Unavailable naming %s", kind, err, instancebridge.ResumingPrefix)
		}
	}
}
