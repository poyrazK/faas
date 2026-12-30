//go:build metal

package runlifecycle_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/e2etest"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

// TestSourceNetworkDefaultShapesMetal captures a networked template of the
// default Run shape in every offered runtime (ADR-20261224160000 amendment 1).
// A Run restored from each reaches the host it named and no other, and its
// time to a result is logged beside that of a cold boot of the same Run.
func TestSourceNetworkDefaultShapesMetal(t *testing.T) {
	node := `import dns from 'node:dns/promises';
const ask = host => dns.resolve4(host).then(() => 'resolved', () => 'refused');
export default async input => input.names ? Promise.all(input.names.map(ask)) : []`
	python := `import socket
def ask(host):
    try:
        socket.getaddrinfo(host, 443, socket.AF_INET)
        return "resolved"
    except OSError:
        return "refused"
def main(input, context):
    return [ask(host) for host in input.get("names", [])]
`
	cases := []struct {
		rt     api.ExecutionRuntime
		source string
	}{
		{api.ExecutionRuntimeNode22, node}, {api.ExecutionRuntimeNode24, node},
		{api.ExecutionRuntimePython312, python}, {api.ExecutionRuntimePython313, python},
	}
	shapes := make([]api.ExecutionSnapshotShape, 0, len(cases))
	for _, c := range cases {
		shapes = append(shapes, api.ExecutionSnapshotShape{Runtime: c.rt, MemoryMB: api.ExecutionMemoryDefaultMB, EphemeralDiskMB: api.ExecutionEphemeralDiskDefaultMB})
	}
	raw, err := json.Marshal(shapes)
	if err != nil {
		t.Fatal(err)
	}
	loadHostFirewall(t)
	f := startRunFixtureWithServices(t, true, []string{"FAAS_EXECUTION_NETWORK_ALLOWLIST_ENABLED=1"}, func(string) []string {
		return []string{"FAAS_SANDBOX_WEB_NODE_EGRESS=1", "FAAS_EXECUTION_STARTUP_CPU_BOOST=1", "FAAS_EXECUTION_NETWORKED_TEMPLATE_SHAPES=" + string(raw)}
	}, e2etest.Gatewayd)
	if len(f.extraRuntimes) != len(cases)-1 {
		t.Fatalf("every runtime needs its base (FAAS_TEST_EXECUTION_BASE_<RUNTIME>); fixture has %v", f.extraRuntimes)
	}
	waitNetworkedTemplates(t, f, len(cases))
	run := func(t *testing.T, c api.ExecutionRuntime, source, key, method, input string, diskMB int) (api.ExecutionResponse, time.Duration) {
		t.Helper()
		req := runRequest(source)
		req.Runtime, req.Input = c, json.RawMessage(input)
		req.Network = &api.ExecutionNetworkPolicy{Mode: api.ExecutionNetworkAllowlist, Allow: []string{"example.com"}}
		req.Limits.MemoryMB, req.Limits.CPUMillicores, req.Limits.EphemeralDiskMB = api.ExecutionMemoryDefaultMB, api.ExecutionCPUMillicoresDefault, diskMB
		row := f.wait(t, f.submit(t, key, req).ID, api.ExecutionStatusSucceeded)
		f.requireWakeMethod(t, row.ID, method)
		created, err1 := time.Parse(time.RFC3339Nano, row.CreatedAt)
		if row.FinishedAt == nil {
			t.Fatalf("%s has no finish time", row.ID)
		}
		finished, err2 := time.Parse(time.RFC3339Nano, *row.FinishedAt)
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		return row, finished.Sub(created)
	}
	for _, c := range cases {
		t.Run(string(c.rt), func(t *testing.T) {
			row, _ := run(t, c.rt, c.source, "network-shape-"+string(c.rt), "restore", `{"names":["example.com","example.org"]}`, api.ExecutionEphemeralDiskDefaultMB)
			var got []string
			if json.Unmarshal(row.Result, &got) != nil || !slices.Equal(got, []string{"resolved", "refused"}) {
				t.Fatalf("%s reached %s, want only the host it named", c.rt, row.Result)
			}
			// No template has this disk size, so the second Run of a pair cold
			// boots. The pairs alternate, so both see the same host load.
			var restore, cold []time.Duration
			for i := range 7 {
				_, d := run(t, c.rt, c.source, fmt.Sprintf("network-restore-%s-%d", c.rt, i), "restore", `{}`, api.ExecutionEphemeralDiskDefaultMB)
				restore = append(restore, d)
				_, d = run(t, c.rt, c.source, fmt.Sprintf("network-boot-%s-%d", c.rt, i), "cold_boot", `{}`, 2*api.ExecutionEphemeralDiskDefaultMB)
				cold = append(cold, d)
			}
			slices.Sort(restore)
			slices.Sort(cold)
			t.Logf("networked start: runtime=%s restore_median=%s cold_boot_median=%s restore=%v cold_boot=%v", c.rt, restore[3], cold[3], restore, cold)
		})
	}
	t.Run("payload_erasure_and_single_usage_entry", func(t *testing.T) { f.assertSettled(t) })
}

// waitNetworkedTemplates waits until want runtimes hold a networked template.
func waitNetworkedTemplates(t *testing.T, f *runFixture, want int) {
	t.Helper()
	store := state.NewPgStore(f.h.Pool)
	for deadline := time.Now().Add(4 * time.Minute); ; time.Sleep(500 * time.Millisecond) {
		records, err := store.RuntimeSnapshotRecords(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		ready := map[api.ExecutionRuntime]bool{}
		for _, r := range records {
			if r.State == state.RuntimeSnapshotStateReady && r.FormatVersion == sched.NetworkedRuntimeSnapshotFormatVersion {
				ready[r.Runtime] = true
			}
		}
		if len(ready) == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("networked templates ready for %v, want %d runtimes", ready, want)
		}
	}
}
