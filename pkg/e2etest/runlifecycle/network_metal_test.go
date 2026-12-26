//go:build metal

package runlifecycle_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/e2etest"
	"github.com/onebox-faas/faas/pkg/netns"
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

// TestSourceNetworkAllowlistMetal is ADR-20261224160000's native check: a real
// guest reaches the host its Run named, and nothing else. It needs the
// acceptance host to reach the public internet. Targets are IANA's example
// names, which exist for this use.
func TestSourceNetworkAllowlistMetal(t *testing.T) {
	const switchOn = "FAAS_EXECUTION_NETWORK_ALLOWLIST_ENABLED=1"
	loadHostFirewall(t)
	// Templates are on, so a plain Run of this shape restores one: the
	// allowlist Run's cold boot below is its own decision, not a missing
	// template.
	f := startRunFixtureWithServices(t, true, []string{switchOn}, func(string) []string {
		return []string{"FAAS_SANDBOX_WEB_NODE_EGRESS=1"}
	}, e2etest.Gatewayd)
	probe := func(t *testing.T, key string, allow ...string) map[string]any {
		t.Helper()
		request := runRequest(networkProbeSource)
		request.Input = json.RawMessage(`{
			"names": {"allowed": "example.com", "below": "www.example.com", "refused": "example.org", "leak": "c2VjcmV0.example.net"},
			"web":   {"allowed_https": "https://example.com/", "allowed_http": "http://example.com/", "refused": "https://example.org/"},
			"tcp":   {"allowed_ssh": ["example.com", 22], "raw_address": ["1.1.1.1", 443], "metadata": ["169.254.169.254", 80], "bridge": ["10.100.0.1", 80], "smtp": ["example.com", 25]}}`)
		if len(allow) > 0 {
			request.Network = &api.ExecutionNetworkPolicy{Mode: api.ExecutionNetworkAllowlist, Allow: allow}
		}
		row := f.wait(t, f.submit(t, key, request).ID, api.ExecutionStatusSucceeded)
		if len(allow) > 0 {
			f.requireWakeMethod(t, row.ID, "cold_boot")
			if row.Network == nil || strings.Join(row.Network.Allow, ",") != strings.Join(allow, ",") {
				t.Fatalf("receipt network = %+v, want %v", row.Network, allow)
			}
		}
		var got map[string]any
		if err := json.Unmarshal(row.Result, &got); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s allow=%v: %s", key, allow, row.Result)
		return got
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
	t.Run("a_run_without_names_has_no_network", func(t *testing.T) {
		got := probe(t, "network-none")
		exactly(t, got)
		if got["interfaces"] != float64(0) {
			t.Fatalf("a networkless Run has %v interfaces besides loopback", got["interfaces"])
		}
	})
	t.Run("payload_erasure_and_single_usage_entry", func(t *testing.T) { f.assertSettled(t) })
}
