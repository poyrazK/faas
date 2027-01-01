//go:build metal && linux

// adr: 20261223130000 — private calls end to end on real VMs: a networkless
// session's process resolves a granted name, its connection crosses vsock to
// vmmd and gatewayd-internal's socket server, and lands on an app or on
// another session's localhost port. The app and database lookups are fakes;
// their queries have store tests.
package fcvm_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/forwardstream"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxcalls"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxtcp"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// guestFetch defines `fetch URL [BODY_BYTES]` in a guest shell: the agent base
// has no curl. It prints the body, and exits 28 on a timeout as curl does.
const guestFetch = `fetch() { python3 -c '
import http.client, sys, urllib.parse
u = urllib.parse.urlsplit(sys.argv[1])
body = bytes(int(sys.argv[2])) if len(sys.argv) > 2 else None
try:
    c = http.client.HTTPConnection(u.netloc, timeout=20)
    c.request("POST" if body else "GET", u.path or "/", body)
    r = c.getresponse()
    sys.stdout.write(r.read().decode())
    sys.exit(0 if r.status == 200 else 22)
except TimeoutError:
    sys.exit(28)
except (OSError, http.client.HTTPException):
    sys.exit(7)
' "$@"; }
`

func TestMetalSandboxPrivateCalls(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE")
	}
	fcvm.WithCgroupRootAtForTest(t, "/sys/fs/cgroup")
	m, vmm := pausableManager(t, kernel, base)
	ctx := context.Background()
	account := uuid.NewString()
	const dbInstance, workerInstance, dockerInstance = "sbx-private-db", "sbx-private-worker", "sbx-private-docker"
	dbID, workerID, dockerID := uuid.NewString(), uuid.NewString(), uuid.NewString()

	host := newSandboxHost(t, m)
	forwarder := &sandboxtcp.Forwarder{Nodes: host.nodes}
	socket := servePrivateCalls(t, &sandboxcalls.Server{
		Resolve: func(_ context.Context, d agentstore.SandboxPrivateDial) (agentstore.SandboxPrivateTarget, error) {
			if d.AccountID != account || d.NodeID != "node-1" ||
				(d.SandboxID != workerID || d.Instance != workerInstance) && (d.SandboxID != dockerID || d.Instance != dockerInstance) {
				return agentstore.SandboxPrivateTarget{}, agentstore.ErrNotFound
			}
			switch {
			case d.App == "billing" && d.Environment == "staging":
				return agentstore.SandboxPrivateTarget{AppID: "billing-id"}, nil
			case d.Peer == "db":
				return agentstore.SandboxPrivateTarget{PeerID: dbID, PeerState: agentstore.SandboxReady, PeerNode: "node-1", PeerInstance: dbInstance}, nil
			}
			return agentstore.SandboxPrivateTarget{}, nil
		},
		App: func(_ context.Context, q sandboxcalls.AppQuery) (sandboxcalls.AppCall, error) {
			return sandboxcalls.AppCall{Target: gateway.ServiceTarget{AppID: q.AppID, Scope: q.Environment}, DeploymentID: "dep"}, nil
		},
		Call: func(w http.ResponseWriter, r *http.Request, caller gateway.SandboxServiceCaller, call sandboxcalls.AppCall) {
			body, _ := io.ReadAll(r.Body)
			_, _ = fmt.Fprintf(w, "%s %s %s %d", caller.SandboxID, call.Target.AppID, r.URL.Path, len(body))
		},
		Peer: forwarder.ServeConn,
	})
	if err := m.RegisterSandboxPrivateRelay(ctx, vmm, "node-1", func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}); err != nil {
		t.Fatal(err)
	}

	wake := func(req fcvm.SandboxWakeRequest) fcvm.SandboxWakeRequest {
		t.Helper()
		req.AccountID, req.Plan, req.BaseKey, req.LayerKey = account, api.PlanPro, base, fcvm.SandboxRootLayerForTest(t)
		req.VcpuCount, req.MemSizeMiB, req.CPUMillicores = 1, fcvm.MetalSandboxMemMiBForTest(t), 1000
		if _, err := m.WakeSandbox(ctx, req); err != nil {
			t.Fatalf("boot %s: %v", req.Instance, err)
		}
		t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
		return req
	}
	const group = api.SandboxPrivateGroupWildcard
	db := hostedSandbox{Instance: dbInstance, SandboxID: dbID, AccountID: account, Network: api.SandboxNetworkRegistries, PrivateDomains: []string{group}}
	host.boot(t, db)
	begun := time.Now()
	spec := fcvm.SandboxWakeRequest{Instance: workerInstance, SandboxID: workerID, Network: api.SandboxNetworkNone,
		PrivateDomains: []string{"billing.staging.internal", group}}
	// Commands need an image (glibc; the agent base is musl). The ready
	// command calls the app, so the boot itself needs the names.
	if root := os.Getenv("FAAS_TEST_SANDBOX_IMAGE_ROOT"); root != "" {
		spec.ImageKey = fcvm.SellerImageDriveForTest(t, root)
		spec.ReadyCmd, spec.ReadyTimeout = guestFetch+"fetch http://billing.staging.internal/ready", 20*time.Second
	}
	worker := wake(spec)
	t.Logf("the worker was ready in %d ms", time.Since(begun).Milliseconds())

	run := func(t *testing.T, script string) (string, int) {
		t.Helper()
		return fcvm.SandboxRootExecForTest(t, m, workerInstance, workerID, guestFetch+script)
	}
	appCall := func(t *testing.T) {
		t.Helper()
		out, code := run(t, `fetch http://billing.staging.internal/invoices && echo && fetch http://billing.staging.internal:10081/upload 3000000`)
		if want := workerID + " billing-id /invoices 0\n" + workerID + " billing-id /upload 3000000"; code != 0 || strings.TrimSpace(out) != want {
			t.Fatalf("app calls: exit %d %q, want %q", code, out, want)
		}
	}
	peerCall := func(t *testing.T) {
		t.Helper()
		out, code := run(t, `cat > /tmp/peer.py <<'PY'
import os, socket, threading
def one():
    c = socket.create_connection(("db.sandbox.internal", 7000), 10)
    c.settimeout(20)
    data = os.urandom(1 << 20)
    threading.Thread(target=c.sendall, args=(data,), daemon=True).start()
    got = b""
    while len(got) < len(data):
        b = c.recv(65536)
        if not b:
            break
        got += b
    c.close()
    return got == data
results = []
ts = [threading.Thread(target=lambda: results.append(one())) for _ in range(8)]
[t.start() for t in ts]; [t.join() for t in ts]
print(results == [True] * 8)
PY
python3 /tmp/peer.py`)
		if code != 0 || strings.TrimSpace(out) != "True" {
			t.Fatalf("peer connections: exit %d %q", code, out)
		}
	}
	refusals := func(t *testing.T) {
		t.Helper()
		for name, script := range map[string]string{
			"a name not given":        `getent hosts other.internal`,
			"production not given":    `getent hosts billing.internal`,
			"an app's other port":     `fetch http://billing.staging.internal:8080/`,
			"a peer that is not here": `fetch http://nobody.sandbox.internal/`,
			"a peer's closed port":    `fetch http://db.sandbox.internal:7001/`,
			"an address without name": `fetch http://198.19.77.77/`,
		} {
			begun := time.Now()
			if out, code := run(t, script); time.Since(begun) > 5*time.Second || code == 0 || code == 28 || out != "" {
				t.Errorf("%s: exit %d %q in %s, want a prompt failure", name, code, out, time.Since(begun))
			}
		}
	}
	t.Run("app", appCall)
	t.Run("peer", peerCall)
	t.Run("refusals", refusals)
	t.Run("the session's disk keeps its own resolver", func(t *testing.T) {
		if out, code := run(t, `umount /etc/resolv.conf && ! grep -q 198.19 /etc/resolv.conf && mount --bind /run/faas-private-resolv.conf /etc/resolv.conf && test ! -e /etc/faas/sandbox-private.json`); code != 0 {
			t.Fatalf("exit %d %q", code, out)
		}
	})
	t.Run("after pause and resume", func(t *testing.T) {
		paused, kept, err := m.PauseSandbox(ctx, fcvm.SandboxPause{Instance: workerInstance, SandboxID: workerID, AccountID: account, CaptureID: uuid.NewString()})
		if err != nil || kept {
			t.Fatalf("pause: %v (vm kept %v)", err, kept)
		}
		resume := worker
		resume.Snapshot, resume.SessionCapture = paused.Snapshot, true
		got, err := m.WakeSandbox(ctx, resume)
		if err != nil || got.Method != fcvm.WakeRestore {
			t.Fatalf("resume: %+v, %v", got, err)
		}
		appCall(t)
		peerCall(t)
		refusals(t)
	})
	// echoed is 0 when the peer echoed a byte, 28 on a timeout and 7 when the
	// connection failed.
	echoed := func(t *testing.T) int {
		t.Helper()
		_, code := run(t, `python3 -c '
import socket, sys
try:
    c = socket.create_connection(("db.sandbox.internal", 7000), 20); c.sendall(b"x")
    sys.exit(0 if c.recv(1) == b"x" else 7)
except TimeoutError: sys.exit(28)
except OSError: sys.exit(7)'`)
		return code
	}
	host.failures(t, db, func(t *testing.T, within time.Duration) {
		t.Helper()
		begun := time.Now()
		if code := echoed(t); time.Since(begun) > within || code != 7 {
			t.Errorf("exit %d in %s, want a failed connection within %s", code, time.Since(begun), within)
		} else {
			t.Logf("failed in %s", time.Since(begun).Round(time.Millisecond))
		}
	}, func() bool { return echoed(t) == 0 })
	t.Run("from a container", func(t *testing.T) {
		if os.Getenv("FAAS_TEST_DOCKER_BASE") != base {
			t.Skip("set FAAS_TEST_DOCKER_BASE to the agent base when it ships Docker")
		}
		wake(fcvm.SandboxWakeRequest{Instance: dockerInstance, SandboxID: dockerID, Network: api.SandboxNetworkRegistries, Docker: true,
			PrivateDomains: []string{"billing.staging.internal"}})
		out, code := fcvm.SandboxRootExecForTest(t, m, dockerInstance, dockerID, `tar -C / -chf - bin/busybox lib/ld-musl-x86_64.so.1 | docker import - box >/dev/null &&
docker run --rm box /bin/busybox wget -T 20 -qO- http://billing.staging.internal/from-a-container`)
		if want := dockerID + " billing-id /from-a-container 0"; code != 0 || strings.TrimSpace(out) != want {
			t.Fatalf("exit %d %q, want %q", code, out, want)
		}
	})
}

// servePrivateCalls runs srv as gatewayd-internal does and returns its socket.
func servePrivateCalls(t *testing.T, srv *sandboxcalls.Server) string {
	t.Helper()
	srv.PeerUID = func(c net.Conn) (int, error) { return forwardstream.PeerUID(c.(syscall.Conn)) }
	srv.AllowedUID, srv.Log = os.Getuid(), slog.Default()
	dir, err := os.MkdirTemp("", "sbxp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return socket
}
