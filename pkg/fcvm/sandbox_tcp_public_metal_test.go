//go:build metal && linux

// adr: 20261027090013 item 17 slice 2 — a sandbox session's public TCP port
// end to end on a real VM: a client connects to gatewayd-public's tcpd
// listener, sandboxtcp admits the connection from the session's route and
// carries it over a vmmd port_connect SandboxCall (served over gRPC, as on a
// node) to a guest port. Bytes arrive intact both ways with half-close, in
// parallel; a guest port nothing listens on closes the connection; a session
// whose VM was paused takes no bytes, and once the store says paused the
// gateway refuses it without resuming the VM.
package fcvm_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxtcp"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/tcpd"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
	"github.com/onebox-faas/faas/pkg/wire"
)

const (
	tcpEchoPort = 7000 // the guest's echo server
	tcpDeadPort = 7001 // exposed, nothing listens
)

func TestMetalSandboxTCPPublicPort(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE")
	}
	fcvm.WithCgroupRootAtForTest(t, "/sys/fs/cgroup")
	m := tcpPublicManager(t, kernel, base)
	ctx := context.Background()
	const account, instance = "acct-tcp-public", "sbx-tcp-public-1"
	sandboxID := uuid.NewString()
	_, err := m.WakeSandbox(ctx, fcvm.SandboxWakeRequest{Instance: instance, SandboxID: sandboxID, AccountID: account,
		Plan: api.PlanPro, BaseKey: base, LayerKey: fcvm.SandboxRootLayerForTest(t), VcpuCount: 1,
		MemSizeMiB: fcvm.MetalSandboxMemMiBForTest(t), CPUMillicores: 1000, Network: api.SandboxNetworkRegistries})
	if err != nil {
		t.Fatalf("boot: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), instance) })
	startGuestEcho(t, m, instance, sandboxID)

	client := serveVmmdOverGRPC(t, m)
	echoPort, deadPort := freeTCPPort(t), freeTCPPort(t)
	store := &tcpPublicStore{sandboxID: sandboxID, route: agentstore.SandboxPreviewRoute{
		AccountID: account, Plan: string(api.PlanPro), State: agentstore.SandboxReady, NodeID: "node-1", InstanceID: instance,
		Ports:    map[int]string{tcpEchoPort: "private", tcpDeadPort: "private"},
		TCPPorts: map[int]int{tcpEchoPort: echoPort, tcpDeadPort: deadPort},
	}}
	startPublicTCP(t, store, client)
	echoAddr := "127.0.0.1:" + strconv.Itoa(echoPort)
	deadAddr := "127.0.0.1:" + strconv.Itoa(deadPort)
	waitDialable(t, echoAddr)

	t.Run("echo", func(t *testing.T) {
		got, err := tcpRoundTrip(echoAddr, []byte("hello"))
		if err != nil || string(got) != "hello" {
			t.Fatalf("echo: %q, %v", got, err)
		}
	})
	t.Run("8MiB both ways with half-close", func(t *testing.T) {
		payload := randomBytes(t, 8<<20)
		begun := time.Now()
		got, err := tcpRoundTrip(echoAddr, payload)
		if err != nil {
			t.Fatalf("round trip: %v (%d of %d bytes back)", err, len(got), len(payload))
		}
		if sha256.Sum256(got) != sha256.Sum256(payload) {
			t.Fatalf("payload changed: %d bytes back of %d", len(got), len(payload))
		}
		t.Logf("8 MiB echoed in %d ms", time.Since(begun).Milliseconds())
	})
	t.Run("parallel connections", func(t *testing.T) {
		var wg sync.WaitGroup
		errs := make(chan error, 4)
		for i := range 4 {
			wg.Go(func() {
				payload := randomBytes(t, 1<<20)
				got, err := tcpRoundTrip(echoAddr, payload)
				if err == nil && !bytes.Equal(got, payload) {
					err = fmt.Errorf("conn %d: payload changed (%d of %d bytes)", i, len(got), len(payload))
				}
				errs <- err
			})
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
	})
	t.Run("guest port nothing listens on closes", func(t *testing.T) {
		assertNoEcho(t, deadAddr)
	})
	t.Run("paused VM takes no bytes and is not resumed", func(t *testing.T) {
		// The VM pauses before the store row says so: vmmd has no session
		// to dial, so the connection ends with nothing echoed.
		_, kept, err := m.PauseSandbox(ctx, fcvm.SandboxPause{Instance: instance, SandboxID: sandboxID, AccountID: account, CaptureID: uuid.NewString()})
		if err != nil || kept {
			t.Fatalf("pause: %v (vm kept %v)", err, kept)
		}
		if m.LiveCount() != 0 {
			t.Fatalf("%d VMs live after the pause", m.LiveCount())
		}
		assertNoEcho(t, echoAddr)
		// The store says paused: Targets refuses before vmmd is called.
		store.setState(agentstore.SandboxPaused)
		time.Sleep(sandboxtcp.CacheTTL + 500*time.Millisecond)
		for range 3 {
			assertNoEcho(t, echoAddr)
		}
		if m.LiveCount() != 0 {
			t.Fatalf("a public TCP connection resumed the paused session: %d VMs live", m.LiveCount())
		}
		dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if conn, err := m.DialSandboxSession(dialCtx, instance, sandboxID); err == nil {
			_ = conn.Close()
			t.Fatal("the paused session's VM answers")
		}
	})
}

// tcpPublicManager is a manager with a store holding the base's clean scan,
// so a session can pause.
func tcpPublicManager(t *testing.T, kernel, base string) *fcvm.Manager {
	t.Helper()
	snapRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(snapRoot, "snap"), 0o2770); err != nil {
		t.Fatal(err)
	}
	shared, err := storage.NewLocalStorageBackend(snapRoot)
	if err != nil {
		t.Fatal(err)
	}
	cache, err := storage.NewLocalCacheBackend(shared, filepath.Join(t.TempDir(), "cache"), 0)
	if err != nil {
		t.Fatal(err)
	}
	clean := []byte(`{"image":"metal-sandbox-tcp-public","findings":{"CRITICAL":0}}`)
	if err := shared.Put(context.Background(), wire.ScanKeyForBaseKey(base), bytes.NewReader(clean)); err != nil {
		t.Fatal(err)
	}
	vmm := fcvm.NewMetalVMMForTest(t, 120*time.Second).WithStorage(cache)
	m := fcvm.NewManager(wire.ExecRunner{}, vmm, fcvm.Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	m.WithStorage(cache)
	return m
}

// startGuestEcho runs a threaded echo server on the guest's loopback that
// half-closes after the client does.
func startGuestEcho(t *testing.T, m *fcvm.Manager, instance, sandboxID string) {
	t.Helper()
	script := `cat > /tmp/echo.py <<'PY'
import socket, threading
s = socket.socket()
s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("127.0.0.1", ` + strconv.Itoa(tcpEchoPort) + `))
s.listen(64)
def echo(c):
    while True:
        b = c.recv(65536)
        if not b:
            break
        c.sendall(b)
    c.shutdown(socket.SHUT_WR)
    c.close()
while True:
    c, _ = s.accept()
    threading.Thread(target=echo, args=(c,), daemon=True).start()
PY
setsid python3 /tmp/echo.py >/dev/null 2>&1 < /dev/null &
for i in $(seq 50); do python3 -c 'import socket; socket.create_connection(("127.0.0.1", ` + strconv.Itoa(tcpEchoPort) + `), 1)' 2>/dev/null && echo listening && exit 0; sleep 0.1; done
exit 1`
	if out, code := fcvm.SandboxRootExecForTest(t, m, instance, sandboxID, script); code != 0 {
		t.Fatalf("guest echo server: %q exit %d", out, code)
	}
}

// serveVmmdOverGRPC serves the manager as vmmd does and returns a client.
func serveVmmdOverGRPC(t *testing.T, m *fcvm.Manager) vmmdpb.VmmdClient {
	t.Helper()
	// A unix socket path is at most 107 bytes; t.TempDir can be longer.
	dir, err := os.MkdirTemp("", "tcpv")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "v.sock")
	listener, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	vmmdpb.RegisterVmmdServer(server, vmmdgrpc.New(acceptanceSignalAdapter{m}, nil, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default()))
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("unix://"+sock, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return vmmdpb.NewVmmdClient(conn)
}

// startPublicTCP runs gatewayd-public's sandbox TCP supervisor on loopback.
func startPublicTCP(t *testing.T, store *tcpPublicStore, client vmmdpb.VmmdClient) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	listeners := &sandboxtcp.Listeners{Store: store}
	sup := &tcpd.Supervisor{
		BindHost: "127.0.0.1", Source: listeners, Routes: listeners,
		Targets:         &sandboxtcp.Targets{Store: store},
		Forwarder:       &sandboxtcp.Forwarder{Nodes: tcpPublicNodes{client}, Limits: sandboxtcp.Limits{IdleTimeout: time.Minute, MaxBytes: 64 << 20}},
		RefreshInterval: 500 * time.Millisecond, MaxConnections: 64,
		OnError: func(err error) { t.Logf("tcpd: %v", err) },
	}
	done := make(chan error, 1)
	go func() { done <- sup.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("the tcpd supervisor did not stop")
		}
	})
}

type tcpPublicStore struct {
	sandboxID string
	mu        sync.Mutex
	route     agentstore.SandboxPreviewRoute
}

func (s *tcpPublicStore) SandboxTCPListeners(context.Context) ([]agentstore.SandboxTCPListener, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []agentstore.SandboxTCPListener
	for port, public := range s.route.TCPPorts {
		out = append(out, agentstore.SandboxTCPListener{SandboxID: s.sandboxID, AccountID: s.route.AccountID, Port: port, PublicPort: public})
	}
	return out, nil
}

func (s *tcpPublicStore) PreviewRoute(_ context.Context, sandboxID string) (agentstore.SandboxPreviewRoute, error) {
	if sandboxID != s.sandboxID {
		return agentstore.SandboxPreviewRoute{}, agentstore.ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.route, nil
}

func (s *tcpPublicStore) setState(state string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.route.State = state
}

type tcpPublicNodes struct{ client vmmdpb.VmmdClient }

func (n tcpPublicNodes) ClientFor(context.Context, string) (vmmdpb.VmmdClient, io.Closer, bool) {
	return n.client, nopCloser{}, true
}

type nopCloser struct{}

func (nopCloser) Close() error { return nil }

func freeTCPPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

func waitDialable(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			_ = conn.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("tcpd never bound %s: %v", addr, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// tcpRoundTrip writes payload, half-closes and reads to the end.
func tcpRoundTrip(addr string, payload []byte) ([]byte, error) {
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(90 * time.Second))
	werr := make(chan error, 1)
	go func() {
		_, err := conn.Write(payload)
		if err == nil {
			err = conn.(*net.TCPConn).CloseWrite()
		}
		werr <- err
	}()
	got, rerr := io.ReadAll(conn)
	if err := <-werr; err != nil {
		return got, fmt.Errorf("write: %w", err)
	}
	if rerr != nil {
		return got, fmt.Errorf("read: %w", rerr)
	}
	return got, nil
}

// assertNoEcho checks a connection to addr echoes nothing and ends.
func assertNoEcho(t *testing.T, addr string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return // refused outright
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	_, _ = conn.Write([]byte("hello"))
	got, err := io.ReadAll(conn)
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		t.Fatalf("%s stayed open with no answer", addr)
	}
	if len(got) != 0 {
		t.Fatalf("%s echoed %q", addr, got)
	}
}

func randomBytes(t *testing.T, n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Error(err)
	}
	return b
}
