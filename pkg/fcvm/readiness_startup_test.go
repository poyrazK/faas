// adr: 057 — The runtime probe must succeed within its startup deadline.
// adr: 064 — Readiness completes the startup timeline.
package fcvm

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/test/bufconn"
)

// The guest rejects connections for its first 50ms. Use a real gRPC health
// server on an in-memory connection so the test needs no fixed host port.
func delayedHealthListener(t testing.TB) *bufconn.Listener {
	t.Helper()
	listener := bufconn.Listen(64 << 10)
	server := grpc.NewServer()
	healthpb.RegisterHealthServer(server, health.NewServer())
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})
	return listener
}

func checkDelayedHealth(t testing.TB, listener *bufconn.Listener, defaults bool, budget time.Duration) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), budget)
	defer cancel()
	// Start the delay at the first dial, even on a busy test host.
	listeningAt := sync.OnceValue(func() time.Time { return time.Now().Add(50 * time.Millisecond) })
	dial := grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
		if time.Now().Before(listeningAt()) {
			return nil, syscall.ECONNREFUSED
		}
		return listener.DialContext(ctx)
	})
	var conn *grpc.ClientConn
	var err error
	if defaults {
		conn, err = grpc.NewClient("passthrough:///guest:8080", grpc.WithTransportCredentials(insecure.NewCredentials()), dial)
	} else {
		conn, err = newReadinessGRPCClient("guest:8080", dial)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for attempts := 1; ; attempts++ {
		serving, err := grpcHealthcheckProbe(ctx, conn, "")
		if err == nil && serving {
			return attempts
		}
		select {
		case <-ctx.Done():
			t.Fatalf("health service never ready: %v", err)
		case <-time.After(readinessProbeMinDelay):
		}
	}
}

func TestGRPCReadinessWaitsForListener(t *testing.T) {
	if attempts := checkDelayedHealth(t, delayedHealthListener(t), false, 750*time.Millisecond); attempts != 1 {
		t.Fatalf("made %d health calls during listener startup, want one waiting call", attempts)
	}
}

func BenchmarkGRPCReadinessDelayedListener(b *testing.B) {
	for _, name := range []string{"default", "startup"} {
		b.Run(name, func(b *testing.B) {
			listener := delayedHealthListener(b)
			var attempts int
			for b.Loop() {
				attempts += checkDelayedHealth(b, listener, name == "default", 3*time.Second)
			}
			b.ReportMetric(float64(attempts)/float64(b.N), "calls/op")
		})
	}
}

type startupTransportFunc func(*http.Request) (*http.Response, error)

func (f startupTransportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestReadinessDeadlineInterruptsHTTPProbe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		v := &JailerVMM{readyTimeout: 75 * time.Millisecond}
		v.hcClient = &http.Client{Timeout: 2 * time.Second, Transport: startupTransportFunc(func(req *http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: http.NoBody}, nil
			}
			<-req.Context().Done()
			return nil, req.Context().Err()
		})}
		start := time.Now()
		err := v.waitReady(t.Context(), Lease{Instance: "slow", HostIP: netip.MustParseAddr("127.0.0.1")}, "/healthz")
		var p *api.Problem
		if !errors.As(err, &p) || p.Code != api.CodeAppStartupTimeout || !strings.Contains(p.Detail, "last status 503") {
			t.Fatalf("lost HTTP diagnosis: %v", err)
		}
		if elapsed := time.Since(start); calls != 2 || elapsed != v.readyTimeout {
			t.Fatalf("made %d calls and waited %v, want 2 calls in %v", calls, elapsed, v.readyTimeout)
		}
	})
}

func TestTCPReadinessDeadlineStopsRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := &JailerVMM{readyTimeout: 15 * time.Millisecond}
		calls := 0
		v.tcpReadinessDial = func(string, string, time.Duration) (net.Conn, error) {
			calls++
			if calls == 3 {
				t.Fatal("probe began after the readiness deadline")
			}
			return nil, syscall.ECONNREFUSED
		}
		start := time.Now()
		err := v.waitReady(t.Context(), Lease{Instance: "missing"}, "")
		var p *api.Problem
		if !errors.As(err, &p) || p.Code != api.CodeAppNotListening || calls != 2 || time.Since(start) != v.readyTimeout {
			t.Fatalf("after %v, %d dials: %v", time.Since(start), calls, err)
		}
	})
}

func TestTCPReadinessRejectsLateSuccess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := &JailerVMM{readyTimeout: 25 * time.Millisecond}
		v.tcpReadinessDial = func(string, string, time.Duration) (net.Conn, error) {
			time.Sleep(30 * time.Millisecond)
			client, peer := net.Pipe()
			_ = peer.Close()
			return client, nil
		}
		err := v.waitReady(t.Context(), Lease{Instance: "late"}, "")
		var p *api.Problem
		if !errors.As(err, &p) || p.Code != api.CodeAppStartupTimeout {
			t.Fatalf("late connection accepted: %v", err)
		}
	})
}
