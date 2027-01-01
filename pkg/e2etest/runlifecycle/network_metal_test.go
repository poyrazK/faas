//go:build metal

package runlifecycle_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/e2etest"
	"github.com/onebox-faas/faas/pkg/netns"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

// networkProbeSource reports, for each target, whether the guest reached it.
// "open" and "http" mean a connection was made; anything else is its error.
// A query to an outside resolver is redirected to the platform's own (ADR-373),
// so leak_outside asks whether it answers a refused name, not whether port 53
// connects.
const networkProbeSource = `import net from 'node:net'; import dns from 'node:dns/promises'; import os from 'node:os';
const tcp = (host, port) => new Promise(done => { const s = net.connect({host, port, timeout: 3000});
  s.on('connect', () => { s.destroy(); done('open'); }); s.on('timeout', () => { s.destroy(); done('timeout'); }); s.on('error', e => done(e.code || 'error')); });
const web = url => fetch(url, {signal: AbortSignal.timeout(8000)}).then(r => 'http ' + r.status, e => (e.cause && e.cause.code) || e.name);
const name = host => dns.resolve4(host).then(a => 'resolved ' + a.length, e => e.code);
export default async input => {
  const got = {interfaces: Object.keys(os.networkInterfaces()).filter(n => n !== 'lo').length};
  for (const [key, host] of Object.entries(input.names)) got['name:' + key] = await name(host);
  const outside = new dns.Resolver({timeout: 3000, tries: 1}); outside.setServers(['8.8.8.8']);
  got['name:leak_outside'] = await outside.resolve4(input.names.leak).then(a => 'resolved ' + a.length, e => e.code);
  for (const [key, url] of Object.entries(input.web)) got['web:' + key] = await web(url);
  await Promise.all(Object.entries(input.tcp).map(async ([key, [host, port]]) => { got['tcp:' + key] = await tcp(host, port); }));
  return got;
};`

// loadHostFirewall installs the host table vmmd renders for this host. The
// fixture's vmmd has no node ID, so it first loads that table when a guest is
// torn down; until then the first guest gets whatever an earlier session left,
// such as a masquerade rule for a network card this host does not have.
func loadHostFirewall(t *testing.T) {
	t.Helper()
	policy := netns.DefaultHostPolicy
	policy.PublicIface = os.Getenv("FAAS_PUBLIC_IFACE")
	if policy.PublicIface == "" {
		t.Fatal("FAAS_PUBLIC_IFACE is unset; the acceptance runner resolves it")
	}
	// Only this table: the rendered flush would drop other tools' rules too.
	_, table, found := strings.Cut(policy.Render(), "flush ruleset\n")
	if !found {
		t.Fatal("the host policy has no flush; check how this test replaces it")
	}
	cmd := exec.CommandContext(t.Context(), "nft", "-f", "-")
	cmd.Stdin = strings.NewReader("table inet faas\ndelete table inet faas\n" + table)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("load the host firewall: %v\n%s", err, out)
	}
}

// waitTemplates waits until a ready template of each catalog format exists.
func waitTemplates(t *testing.T, f *runFixture, formats ...int) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Minute)
	for {
		records, err := state.NewPgStore(f.h.Pool).RuntimeSnapshotRecords(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		ready := map[int]bool{}
		for _, r := range records {
			ready[r.FormatVersion] = ready[r.FormatVersion] || r.State == state.RuntimeSnapshotStateReady
		}
		missing := 0
		for _, format := range formats {
			if !ready[format] {
				missing++
			}
		}
		if missing == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("ready template formats %v, want %v", ready, formats)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// TestSourceNetworkAllowlistMetal is ADR-20261224160000's native check: a real
// guest reaches the host its Run named, and nothing else. It needs the
// acceptance host to reach the public internet. Targets are IANA's example
// names, which exist for this use.
func TestSourceNetworkAllowlistMetal(t *testing.T) {
	const switchOn = "FAAS_EXECUTION_NETWORK_ALLOWLIST_ENABLED=1"
	loadHostFirewall(t)
	// The fixture's shape has a plain and a networked template (amendment 1).
	// Small Runs get the start-up CPU boost (ADR-171 amendment 14).
	f := startRunFixtureWithServices(t, true, []string{switchOn}, func(string) []string {
		return []string{"FAAS_SANDBOX_WEB_NODE_EGRESS=1", "FAAS_EXECUTION_STARTUP_CPU_BOOST=1",
			`FAAS_EXECUTION_NETWORKED_TEMPLATE_SHAPES=[{"runtime":"node24","memory_mb":256,"ephemeral_disk_mb":64}]`}
	}, e2etest.Gatewayd)
	waitTemplates(t, f, sched.CurrentRuntimeSnapshotFormatVersion, sched.NetworkedRuntimeSnapshotFormatVersion)
	submit := func(t *testing.T, key string, memoryMB int, allow ...string) string {
		t.Helper()
		request := runRequest(networkProbeSource)
		request.Limits.MemoryMB = memoryMB
		request.Input = json.RawMessage(`{
			"names": {"allowed": "example.com", "below": "www.example.com", "refused": "example.org", "leak": "c2VjcmV0.example.net"},
			"web":   {"allowed_https": "https://example.com/", "allowed_http": "http://example.com/", "refused": "https://example.org/"},
			"tcp":   {"allowed_ssh": ["example.com", 22], "raw_address": ["1.1.1.1", 443], "metadata": ["169.254.169.254", 80], "bridge": ["10.100.0.1", 80], "smtp": ["example.com", 25]}}`)
		if len(allow) > 0 {
			request.Network = &api.ExecutionNetworkPolicy{Mode: api.ExecutionNetworkAllowlist, Allow: allow}
		}
		return f.submit(t, key, request).ID
	}
	result := func(t *testing.T, id, method string, allow ...string) map[string]any {
		t.Helper()
		row := f.wait(t, id, api.ExecutionStatusSucceeded)
		f.requireWakeMethod(t, row.ID, method)
		if len(allow) > 0 {
			if row.Network == nil || strings.Join(row.Network.Allow, ",") != strings.Join(allow, ",") {
				t.Fatalf("receipt network = %+v, want %v", row.Network, allow)
			}
		}
		var got map[string]any
		if err := json.Unmarshal(row.Result, &got); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s allow=%v queued_to_running=%s: %s", method, allow, runStartDelay(row), row.Result)
		return got
	}
	probe := func(t *testing.T, key string, allow ...string) map[string]any {
		t.Helper()
		return result(t, submit(t, key, 256, allow...), "restore", allow...)
	}
	reached := func(v any) bool {
		s, _ := v.(string)
		return s == "open" || strings.HasPrefix(s, "http ") || strings.HasPrefix(s, "resolved ")
	}
	exactly := func(t *testing.T, got map[string]any, want ...string) {
		t.Helper()
		open := map[string]bool{}
		for _, key := range want {
			open[key] = true
		}
		for key, v := range got {
			if key != "interfaces" && reached(v) != open[key] {
				t.Errorf("%s = %v, want reached=%v", key, v, open[key])
			}
		}
	}
	t.Run("named_host_and_nothing_else", func(t *testing.T) {
		exactly(t, probe(t, "network-allowed", "example.com"), "name:allowed", "name:below", "web:allowed_https", "web:allowed_http")
	})
	t.Run("another_runs_names_do_not_carry_over", func(t *testing.T) {
		exactly(t, probe(t, "network-other", "example.org"), "name:refused", "web:refused")
	})
	t.Run("two_restores_at_once_keep_their_own_names", func(t *testing.T) {
		a, b := submit(t, "network-pair-a", 256, "example.com"), submit(t, "network-pair-b", 256, "example.org")
		exactly(t, result(t, a, "restore", "example.com"), "name:allowed", "name:below", "web:allowed_https", "web:allowed_http")
		exactly(t, result(t, b, "restore", "example.org"), "name:refused", "web:refused")
	})
	t.Run("a_shape_without_a_networked_template_cold_boots", func(t *testing.T) {
		exactly(t, result(t, submit(t, "network-cold", 512, "example.com"), "cold_boot", "example.com"), "name:allowed", "name:below", "web:allowed_https", "web:allowed_http")
	})
	t.Run("a_run_without_names_has_no_network", func(t *testing.T) {
		got := probe(t, "network-none")
		exactly(t, got)
		if got["interfaces"] != float64(0) {
			t.Fatalf("a networkless Run has %v interfaces besides loopback", got["interfaces"])
		}
	})
	t.Run("a_small_run_starts_on_a_full_cpu_and_loses_it", func(t *testing.T) {
		requireBoostEnds(t, f, "restore", 64)
		requireBoostEnds(t, f, "cold_boot", 128)
	})
	t.Run("payload_erasure_and_single_usage_entry", func(t *testing.T) { f.assertSettled(t) })
}

// runStartDelay is how long a Run waited from admission to a running guest.
func runStartDelay(row api.ExecutionResponse) time.Duration {
	created, err := time.Parse(time.RFC3339Nano, row.CreatedAt)
	if err != nil || row.StartedAt == nil {
		return 0
	}
	started, err := time.Parse(time.RFC3339Nano, *row.StartedAt)
	if err != nil {
		return 0
	}
	return started.Sub(created)
}

// requireBoostEnds runs a quarter-CPU Run that outlives its start-up boost and
// watches its VM's quota: one full CPU first, then the Run's own quarter while
// its code still runs (ADR-171 amendment 14).
func requireBoostEnds(t *testing.T, f *runFixture, method string, diskMB int) {
	t.Helper()
	request := runRequest(`export default async () => { await new Promise(r => setTimeout(r, 6000)); return "ok" }`)
	request.Limits.CPUMillicores, request.Limits.EphemeralDiskMB = 250, diskMB
	id := f.submit(t, "cpu-boost-"+method, request).ID
	var seen []string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		quota := runCPUQuota(id)
		if quota != "" && (len(seen) == 0 || seen[len(seen)-1] != quota) {
			seen = append(seen, quota)
		}
		if quota == "" && len(seen) > 0 {
			break
		}
	}
	f.wait(t, id, api.ExecutionStatusSucceeded)
	f.requireWakeMethod(t, id, method)
	// The jailer creates the cgroup with the kernel's default, "max 100000".
	if len(seen) > 0 && strings.HasPrefix(seen[0], "max ") {
		seen = seen[1:]
	}
	if got := strings.Join(seen, ", "); got != "100000 100000, 25000 100000" {
		t.Fatalf("%s: cpu.max went through %q, want one CPU and then a quarter", method, got)
	}
}

// runCPUQuota reads cpu.max of a Run's VM, or "" while it has no cgroup.
func runCPUQuota(id string) string {
	for _, pattern := range []string{"/sys/fs/cgroup/*/" + id, "/sys/fs/cgroup/*/*/" + id, "/sys/fs/cgroup/*/*/*/" + id} {
		scopes, _ := filepath.Glob(pattern)
		for _, scope := range scopes {
			if body, err := os.ReadFile(filepath.Join(scope, "cpu.max")); err == nil {
				return strings.TrimSpace(string(body))
			}
		}
	}
	return ""
}
