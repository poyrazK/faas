//go:build metal && linux

// adr: 20261230130000 — a hosted agent run's private calls on a real VM: the
// networkless run's own code resolves the names of its version, and the
// gateway's guard decides each call. The access lookup is a fake; its queries
// have store tests.
package fcvm_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxcalls"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// metalRunStore is the access of one run in one instance.
type metalRunStore struct {
	runID, account, instance string
	private                  *api.AgentPrivateAccess

	mu    sync.Mutex
	taint string
}

func (s *metalRunStore) RunPrivateAccess(_ context.Context, d agentstore.RunPrivateDial) (agentstore.RunPrivateAccess, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d.RunID != s.runID || d.AccountID != s.account || d.Instance != s.instance || d.NodeID != "node-1" {
		return agentstore.RunPrivateAccess{}, agentstore.ErrNotFound
	}
	return agentstore.RunPrivateAccess{AgentName: "triage", Private: s.private, Taint: s.taint, AppID: d.App + "-id"}, nil
}

func (s *metalRunStore) MarkRunPrivateAccess(_ context.Context, _ agentstore.RunPrivateDial, _ bool, source string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.taint == "" {
		s.taint = source
	}
	return nil
}

func (s *metalRunStore) TicketRunConnectorDial(context.Context, agentstore.RunPrivateDial, []byte) error {
	return nil
}

func TestMetalAgentRunPrivateCalls(t *testing.T) {
	kernel, base := os.Getenv("FAAS_TEST_KERNEL"), os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE")
	}
	fcvm.WithCgroupRootAtForTest(t, "/sys/fs/cgroup")
	m, vmm := pausableManager(t, kernel, base)
	ctx := context.Background()
	store := &metalRunStore{runID: uuid.NewString(), account: uuid.NewString(), private: &api.AgentPrivateAccess{
		Apps:       []api.AgentPrivateApp{{App: "orders", Trusted: true}, {App: "reviews", Environment: "staging"}},
		Connectors: []api.AgentPrivateConnector{{Connector: "office", Services: []string{"db"}, ReadOnly: true, Trusted: true}}}}
	socket := servePrivateCalls(t, &sandboxcalls.Server{
		Runs: store,
		App: func(_ context.Context, q sandboxcalls.AppQuery) (sandboxcalls.AppCall, error) {
			return sandboxcalls.AppCall{Target: gateway.ServiceTarget{AppID: q.AppID, Scope: q.Environment}, DeploymentID: "dep"}, nil
		},
		Call: func(w http.ResponseWriter, r *http.Request, caller gateway.SandboxServiceCaller, call sandboxcalls.AppCall) {
			body, _ := io.ReadAll(r.Body)
			_, _ = fmt.Fprintf(w, "%s %s %s %d", caller.AgentName, call.Target.AppID, call.Target.Scope, len(body))
		},
		RunService: func(_ context.Context, c net.Conn, d agentstore.RunPrivateDial) error {
			_, err := io.WriteString(c, d.Service+" of "+d.Connector+"\n")
			return err
		},
	})
	if err := m.RegisterSandboxPrivateRelay(ctx, vmm, "node-1", func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}); err != nil {
		t.Fatal(err)
	}
	layer := fcvm.AgentRunLayerForTest(t)
	snap, _, err := m.CaptureAgentRunSnapshot(ctx, fcvm.AgentRunCapture{Namespace: "agent-preset-metal", CaptureID: "capture-1",
		Wake: fcvm.AgentRunWakeRequest{Instance: "agent-private-capture", AccountID: store.account, Plan: api.PlanPro,
			BaseKey: base, LayerKey: layer, VcpuCount: 1, MemSizeMiB: 1024, CPUMillicores: 1000}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		instance string
		snapshot *fcvm.Snapshot
		method   fcvm.WakeMethod
	}{{"agent-private-cold", nil, fcvm.WakeColdBoot}, {"agent-private-warm", snap, fcvm.WakeRestore}} {
		t.Run(tc.instance, func(t *testing.T) {
			store.mu.Lock()
			store.instance, store.taint = tc.instance, ""
			store.mu.Unlock()
			inst, err := m.WakeAgentRun(ctx, fcvm.AgentRunWakeRequest{Instance: tc.instance, AccountID: store.account, Plan: api.PlanPro,
				BaseKey: base, LayerKey: layer, VcpuCount: 1, MemSizeMiB: 1024, CPUMillicores: 1000, Snapshot: tc.snapshot,
				Relay: &fcvm.AgentRunRelay{RunID: store.runID, LeaseToken: uuid.NewString(), AgentID: uuid.NewString(), AgentVersion: 1}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = m.Destroy(context.Background(), tc.instance) })
			if !inst.Lease.Networkless || inst.Method != tc.method {
				t.Fatalf("networkless %v, woke by %s, want %s: %s", inst.Lease.Networkless, inst.Method, tc.method, inst.RestoreError)
			}
			checkPrivateCalls(t, m, store)
		})
	}
}

// checkPrivateCalls runs a script that makes every kind of call.
func checkPrivateCalls(t *testing.T, m *fcvm.Manager, store *metalRunStore) {
	t.Helper()
	const script = `import http.client, socket
def call(host, method):
    try:
        c = http.client.HTTPConnection(host, timeout=20)
        c.request(method, "/", b"12345" if method == "POST" else None)
        r = c.getresponse()
        print(host, method, r.status, r.read().decode()[:400].replace("\n", " "))
    except OSError as e:
        print(host, method, type(e).__name__)
call("orders.internal", "GET")
call("orders.internal", "POST")
call("billing.internal", "GET")
s = socket.create_connection(("db.office.connector.internal", 5432), 20)
print("service", s.makefile().readline().strip())
call("reviews.staging.internal", "GET")
call("orders.internal", "POST")
call("orders.internal", "GET")
`
	result, _, err := m.RunAgent(context.Background(), store.instance, agentrunproto.Request{Version: agentrunproto.Version, RunID: store.runID,
		Command: []string{"python3", "-c", script}, PrivateHosts: store.private.Hosts(),
		TimeoutSec: 120, MaxLogBytes: 1 << 20, MaxResultBytes: 64 << 10, MaxOutputFiles: 1, MaxOutputBytes: 1 << 20}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	out := string(result.Stdout)
	for _, want := range []string{
		"orders.internal GET 200 triage orders-id default 0",
		"orders.internal POST 200 triage orders-id default 5",
		"billing.internal GET gaierror",
		"service db of office",
		"reviews.staging.internal GET 200 triage reviews-id staging 0",
		"orders.internal POST 403",
		"has read outside content (reviews.staging.internal)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q", want)
		}
	}
	if strings.Count(out, "orders.internal GET 200") != 2 || t.Failed() {
		t.Errorf("%s, exit %d: %s", result.Status, result.ExitCode, out)
	}
}
