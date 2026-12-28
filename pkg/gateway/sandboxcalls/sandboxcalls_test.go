package sandboxcalls_test

// adr: 20261223130000 — who a sandbox may call, decided per connection and request.

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxcalls"
	"github.com/onebox-faas/faas/pkg/sandboxprivate"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	callerID  = "6f3c0e0e-3f0a-4a51-9a63-4a8b4b6f0001"
	accountID = "6f3c0e0e-3f0a-4a51-9a63-4a8b4b6f0002"
)

// serve runs a server on a short socket path; change edits its defaults, and
// end, if given, is set to what ends its ctx.
func serve(t *testing.T, change func(*sandboxcalls.Server), end ...*context.CancelFunc) (dial func(name string, port int) net.Conn, stop func(), done <-chan error) {
	t.Helper()
	srv := &sandboxcalls.Server{
		Resolve: func(_ context.Context, d agentstore.SandboxPrivateDial) (agentstore.SandboxPrivateTarget, error) {
			if d.SandboxID != callerID || d.AccountID != accountID || d.NodeID != "node-a" || d.Instance != "vm-1" {
				return agentstore.SandboxPrivateTarget{}, agentstore.ErrNotFound
			}
			switch {
			case d.Peer == "db":
				return agentstore.SandboxPrivateTarget{PeerID: "peer", PeerState: agentstore.SandboxReady, PeerNode: "node-b", PeerInstance: "vm-2"}, nil
			case d.Peer == "asleep":
				return agentstore.SandboxPrivateTarget{PeerID: "peer", PeerState: "paused"}, nil
			case d.App == "billing" || d.App == "closed":
				return agentstore.SandboxPrivateTarget{AppID: d.App + "-id"}, nil
			case d.App == "tenanted" || d.App == "tenants-closed":
				return agentstore.SandboxPrivateTarget{AppID: d.App + "-id", TenantID: "tenant-1"}, nil
			}
			return agentstore.SandboxPrivateTarget{}, nil
		},
		App: func(_ context.Context, q sandboxcalls.AppQuery) (sandboxcalls.AppCall, error) {
			if q.AppID == "closed-id" || q.AppID == "tenants-closed-id" || q.AppID == "tenanted-id" && q.TenantID != "tenant-1" {
				return sandboxcalls.AppCall{}, sandboxcalls.ErrAppRefuses
			}
			return sandboxcalls.AppCall{Target: gateway.ServiceTarget{AppID: q.AppID, Scope: q.Environment}, DeploymentID: "dep-" + q.SandboxID}, nil
		},
		Call: func(w http.ResponseWriter, r *http.Request, caller gateway.SandboxServiceCaller, call sandboxcalls.AppCall) {
			for name := range r.Header {
				w.Header().Add("Seen", name)
			}
			w.Header().Set("Tenant", caller.TenantID)
			_, _ = io.WriteString(w, caller.SandboxID+" "+call.Target.AppID+" "+call.Target.Scope+" "+call.DeploymentID)
		},
		Peer: func(_ context.Context, c net.Conn, target gateway.Target) error {
			_, err := io.WriteString(c, target.AppID+" "+target.NodeID+" "+target.InstanceID)
			return err
		},
		PeerUID: func(net.Conn) (int, error) { return 0, nil },
		Log:     slog.New(slog.DiscardHandler),
	}
	if change != nil {
		change(srv)
	}
	path := filepath.Join(t.TempDir(), "s")
	if len(path) > 100 {
		t.Skipf("socket path too long: %s", path)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	for _, e := range end {
		*e = cancel
	}
	ended := make(chan error, 1)
	go func() { ended <- srv.Serve(ctx, ln) }()
	return func(name string, port int) net.Conn {
		c, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		if err := sandboxprivate.WriteHeader(c, sandboxprivate.Header{SandboxID: callerID, AccountID: accountID, NodeID: "node-a", Instance: "vm-1", Name: name, Port: port}); err != nil && !errors.Is(err, syscall.EPIPE) {
			t.Fatal(err) // EPIPE: the server refused the peer first.
		}
		return c
	}, func() { _ = ln.Close() }, ended
}

func get(t *testing.T, c net.Conn, headers string) (*http.Response, string) {
	t.Helper()
	if _, err := io.WriteString(c, "GET / HTTP/1.1\r\nHost: billing.internal\r\n"+headers+"\r\n"); err != nil {
		t.Fatal(err)
	}
	res, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, _ := io.ReadAll(res.Body)
	return res, string(body)
}

func TestAppCall(t *testing.T) {
	dial, _, _ := serve(t, nil)
	res, body := get(t, dial("billing.staging.internal", 80), "X-Faas-Caller-Sandbox: forged\r\nX-Gregale-Release: r\r\nX-Forwarded-For: 1.2.3.4\r\nX-Mine: yes\r\n") //nolint:bodyclose // get reads and closes it
	if res.StatusCode != http.StatusOK || body != callerID+" billing-id staging dep-"+callerID {
		t.Fatalf("got %d %q", res.StatusCode, body)
	}
	if seen := strings.Join(res.Header.Values("Seen"), ","); seen != "X-Mine" {
		t.Fatalf("the app call kept the headers %s", seen)
	}
}

// adr: 20261225075804 §2 — a tenant's session calls as its tenant.
func TestAppCallOfATenant(t *testing.T) {
	dial, _, _ := serve(t, nil)
	if res, body := get(t, dial("tenanted.internal", 80), ""); res.StatusCode != http.StatusOK || res.Header.Get("Tenant") != "tenant-1" { //nolint:bodyclose // get reads and closes it
		t.Fatalf("got %d %q %v", res.StatusCode, body, res.Header)
	}
}

func TestAppCallRefusals(t *testing.T) {
	dial, _, _ := serve(t, nil)
	for name, want := range map[string]string{
		"other.internal":          "was not given access to other.internal",
		"closed.internal":         "does not accept sandbox calls in production; add it to the app's sandbox_caller_environments",
		"tenants-closed.internal": "add it to the app's tenant_sandbox_caller_environments",
	} {
		if res, body := get(t, dial(name, 80), ""); res.StatusCode != http.StatusForbidden || !strings.Contains(body, want) { //nolint:bodyclose // get reads and closes it
			t.Errorf("%s: got %d %q", name, res.StatusCode, body)
		}
	}
}

// Access is read for each request, so a kept connection loses it at once.
func TestAppCallChecksEveryRequest(t *testing.T) {
	allowed := true
	dial, _, _ := serve(t, func(s *sandboxcalls.Server) {
		s.Resolve = func(context.Context, agentstore.SandboxPrivateDial) (agentstore.SandboxPrivateTarget, error) {
			if !allowed {
				return agentstore.SandboxPrivateTarget{}, agentstore.ErrNotFound
			}
			return agentstore.SandboxPrivateTarget{AppID: "billing-id"}, nil
		}
	})
	c := dial("billing.internal", 80)
	if res, _ := get(t, c, ""); res.StatusCode != http.StatusOK { //nolint:bodyclose // get reads and closes it
		t.Fatalf("first request: %d", res.StatusCode)
	}
	allowed = false
	if res, _ := get(t, c, ""); res.StatusCode != http.StatusForbidden { //nolint:bodyclose // get reads and closes it
		t.Fatalf("second request: %d", res.StatusCode)
	}
}

func TestConnectionsClosedWithoutAnAnswer(t *testing.T) {
	dial, _, _ := serve(t, nil)
	for name, c := range map[string]net.Conn{
		"app port":     dial("billing.internal", 5432),
		"paused peer":  dial("asleep.sandbox.internal", 80),
		"unknown peer": dial("nobody.sandbox.internal", 80),
	} {
		if b, _ := io.ReadAll(c); len(b) != 0 {
			t.Errorf("%s: got %q", name, b)
		}
	}
	refused, _, _ := serve(t, func(s *sandboxcalls.Server) { s.PeerUID = func(net.Conn) (int, error) { return 1000, nil } })
	if b, _ := io.ReadAll(refused("db.sandbox.internal", 80)); len(b) != 0 {
		t.Errorf("a caller other than vmmd got %q", b)
	}
}

func TestPeerConnection(t *testing.T) {
	dial, _, _ := serve(t, nil)
	if b, _ := io.ReadAll(dial("db.sandbox.internal", 5432)); string(b) != "peer node-b vm-2" {
		t.Fatalf("got %q", b)
	}
}

// Closing the listener, as a hand-off does, lets open connections finish.
func TestDrainWaitsForSessions(t *testing.T) {
	release, started := make(chan struct{}), make(chan struct{})
	dial, stop, done := serve(t, func(s *sandboxcalls.Server) {
		s.Peer = func(_ context.Context, c net.Conn, _ gateway.Target) error {
			close(started)
			<-release
			_, err := io.WriteString(c, "bye")
			return err
		}
	})
	c := dial("db.sandbox.internal", 80)
	<-started
	stop()
	select {
	case <-done:
		t.Fatal("ended with a session open")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if b, _ := io.ReadAll(c); string(b) != "bye" {
		t.Fatalf("got %q", b)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// The end of ctx, as at SIGTERM, leaves an open request its grace and ends
// peer connections at once.
func TestShutdownLetsAnOpenRequestFinish(t *testing.T) {
	release, started := make(chan struct{}), make(chan struct{}, 2)
	var end context.CancelFunc
	dial, _, done := serve(t, func(s *sandboxcalls.Server) {
		s.Grace = time.Minute
		s.Call = func(w http.ResponseWriter, r *http.Request, _ gateway.SandboxServiceCaller, _ sandboxcalls.AppCall) {
			started <- struct{}{}
			<-release
			if r.Context().Err() == nil {
				_, _ = io.WriteString(w, "whole")
			}
		}
		s.Peer = func(ctx context.Context, _ net.Conn, _ gateway.Target) error {
			started <- struct{}{}
			<-ctx.Done()
			return ctx.Err()
		}
	}, &end)
	peer, app := dial("db.sandbox.internal", 80), dial("billing.internal", 80)
	if _, err := io.WriteString(app, "GET / HTTP/1.1\r\nHost: billing.internal\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	<-started
	<-started
	end()
	if b, _ := io.ReadAll(peer); len(b) != 0 {
		t.Fatalf("peer got %q", b)
	}
	select {
	case <-done:
		t.Fatal("ended with a request open")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	res, err := http.ReadResponse(bufio.NewReader(app), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if b, _ := io.ReadAll(res.Body); string(b) != "whole" {
		t.Fatalf("got %q", b)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestShutdownEndsRequestsPastTheGrace(t *testing.T) {
	started := make(chan struct{})
	var end context.CancelFunc
	dial, _, done := serve(t, func(s *sandboxcalls.Server) {
		s.Grace = 20 * time.Millisecond
		s.Call = func(_ http.ResponseWriter, r *http.Request, _ gateway.SandboxServiceCaller, _ sandboxcalls.AppCall) {
			close(started)
			<-r.Context().Done()
		}
	}, &end)
	if _, err := io.WriteString(dial("billing.internal", 80), "GET / HTTP/1.1\r\nHost: billing.internal\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	<-started
	end()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a request held the shutdown past its grace")
	}
}

// After a hand-off a kept HTTP connection closes at once, so its client's next
// request reaches the successor, even while a peer connection stays open.
func TestDrainClosesKeptConnections(t *testing.T) {
	release, started := make(chan struct{}), make(chan struct{})
	dial, stop, done := serve(t, func(s *sandboxcalls.Server) {
		s.Peer = func(context.Context, net.Conn, gateway.Target) error {
			close(started)
			<-release
			return nil
		}
	})
	_ = dial("db.sandbox.internal", 80)
	<-started
	kept := dial("billing.internal", 80)
	if res, _ := get(t, kept, ""); res.StatusCode != http.StatusOK { //nolint:bodyclose // get reads and closes it
		t.Fatalf("got %d", res.StatusCode)
	}
	stop()
	if _, err := kept.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("the kept connection: %v, want EOF", err)
	}
	select {
	case <-done:
		t.Fatal("ended with a peer connection open")
	default:
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// A session past its rate is refused before anything reads the database.
func TestAppCallRate(t *testing.T) {
	var lookups atomic.Int64
	dial, _, _ := serve(t, func(s *sandboxcalls.Server) {
		resolve := s.Resolve
		s.Resolve = func(ctx context.Context, d agentstore.SandboxPrivateDial) (agentstore.SandboxPrivateTarget, error) {
			lookups.Add(1)
			return resolve(ctx, d)
		}
	})
	c := dial("billing.internal", 80)
	for sent := int64(1); sent <= 20*api.SandboxPrivateRequestBurst; sent++ {
		res, _ := get(t, c, "") //nolint:bodyclose // get reads and closes it
		if res.StatusCode != http.StatusTooManyRequests {
			continue
		}
		if sent <= api.SandboxPrivateRequestBurst || lookups.Load() != sent-1 || res.Header.Get("Retry-After") != "1" {
			t.Fatalf("refused request %d after %d lookups, Retry-After %q", sent, lookups.Load(), res.Header.Get("Retry-After"))
		}
		return
	}
	t.Fatal("no request was refused")
}

// Lookups never use more of the gateway's database connections than their share.
func TestLookupsAreBounded(t *testing.T) {
	var running, most atomic.Int64
	dial, _, _ := serve(t, func(s *sandboxcalls.Server) {
		s.Resolve = func(context.Context, agentstore.SandboxPrivateDial) (agentstore.SandboxPrivateTarget, error) {
			n := running.Add(1)
			defer running.Add(-1)
			for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
			}
			time.Sleep(10 * time.Millisecond)
			return agentstore.SandboxPrivateTarget{AppID: "billing-id"}, nil
		}
	})
	var answers sync.WaitGroup
	for i := range 6 * api.SandboxPrivateLookupsPerNode {
		c := dial("billing.internal", 80)
		if i%2 == 0 {
			c = dial("db.sandbox.internal", 80)
		} else if _, err := io.WriteString(c, "GET / HTTP/1.1\r\nHost: billing.internal\r\nConnection: close\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		answers.Go(func() { _, _ = io.ReadAll(c) })
	}
	answers.Wait()
	if got := most.Load(); got != api.SandboxPrivateLookupsPerNode {
		t.Fatalf("%d lookups at once, want %d", got, api.SandboxPrivateLookupsPerNode)
	}
}
