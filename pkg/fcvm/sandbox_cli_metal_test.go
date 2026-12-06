//go:build metal

package fcvm

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestMetalSandboxCLI(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if base == "" {
		base = os.Getenv("FAAS_TEST_BASE_ROOTFS")
	}
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and a test base containing this checkout's guest-init")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")

	for _, tc := range []struct {
		name string
		app  agentstore.SandboxCLIApp
	}{
		{name: "unlinked"},
		{name: "linked", app: agentstore.SandboxCLIApp{ID: "app-id", Slug: "test-app", Status: "active"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vmm := newMetalVMM(t, 120*time.Second)
			m := NewManager(wire.ExecRunner{}, vmm, Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
			store := &sandboxCLITestStore{app: tc.app}
			if err := m.RegisterSandboxCLIReceiver(t.Context(), vmm, "node", store, store); err != nil {
				t.Fatal(err)
			}
			const instance, session = "instance", "sandbox"
			ready := "gregale whoami >/dev/null"
			if tc.app.ID != "" {
				ready = "gregale status >/dev/null"
			}
			manifest := `{"kind":"sandbox","version":2,"ready_cmd":"` + ready + `","ready_timeout_ms":15000}`
			req := SandboxWakeRequest{
				Instance: instance, SandboxID: session, AccountID: "account", Plan: api.PlanPro,
				BaseKey: base, LayerKey: sandboxLayerWithManifest(t, manifest), VcpuCount: 1, MemSizeMiB: 512,
				CPUMillicores: 1000, Network: api.SandboxNetworkNone,
				ReadyTimeout: 15 * time.Second,
			}
			inst, err := m.WakeSandbox(context.Background(), req)
			if err != nil {
				t.Fatalf("wake networkless sandbox: %v", err)
			}
			t.Cleanup(func() {
				if err := m.Destroy(context.Background(), instance); err != nil {
					t.Errorf("destroy sandbox: %v", err)
				}
			})
			if !inst.Lease.Networkless {
				t.Fatal("sandbox has network access")
			}
			read := func(command string) sandboxproto.CLIReply {
				t.Helper()
				out, code := userExec(t, m, instance, session, command)
				var reply sandboxproto.CLIReply
				if code != 0 || json.Unmarshal([]byte(out), &reply) != nil || reply.SandboxID != session {
					t.Fatalf("%s exited %d with %q", command, code, out)
				}
				return reply
			}

			reply := read(`test "$(id -u)" = 1000 && test -z "${GREGALE_TOKEN:-}" && gregale --json whoami`)
			if tc.app.ID == "" {
				if reply.App != nil {
					t.Fatalf("unlinked identity received an app: %+v", reply.App)
				}
				if out, code := userExec(t, m, instance, session, "gregale status"); code != 1 || !strings.Contains(out, "no app access") {
					t.Fatalf("unlinked status exited %d with %q", code, out)
				}
				return
			}

			if reply.App == nil || reply.App.Slug != tc.app.Slug {
				t.Fatalf("linked identity returned the wrong app: %+v", reply.App)
			}
			if got := read("gregale --json status"); got.App == nil || got.App.Environment != api.DefaultEnvScope ||
				got.App.LiveDeployment == nil || got.App.LiveDeployment.ID != "live" {
				t.Fatalf("status returned %+v", got)
			}
			if got := read("gregale --json deployments --limit 1"); len(got.Recent) != 1 || got.Recent[0].ID != "latest" {
				t.Fatalf("history returned %+v", got)
			}
			if got := read("gregale --json logs --limit 1"); len(got.Logs) != 1 || got.Logs[0].Line != "specific to linked app" {
				t.Fatalf("logs returned %+v", got)
			}
			if out, code := userExec(t, m, instance, session, "gregale deploy"); code != 2 || !strings.Contains(out, "unknown sandbox CLI command") {
				t.Fatalf("write command exited %d with %q", code, out)
			}
		})
	}
}
