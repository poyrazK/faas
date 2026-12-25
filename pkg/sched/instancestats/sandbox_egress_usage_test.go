package instancestats

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/sched"
)

// adr: 20261214155209 — amendment 5: the poller records a sandbox VM's
// transmit counter when it first sees the VM, again once the counter moved
// and the interval passed, and a last time when the VM leaves the report.
// App instances are not its business.
func TestSandboxEgressUsageRecording(t *testing.T) {
	const sandboxID = "11111111-2222-4333-8444-555555555555"
	instance := sched.SandboxInstanceID(sandboxID)
	var got []SandboxEgressUsage
	p := (&Poller{}).WithSandboxEgressUsageHandler(func(_ context.Context, u SandboxEgressUsage) error {
		got = append(got, u)
		return nil
	})
	reading := func(tx, internal int64) []SandboxEgressUsage {
		app, appOK := sandboxEgressUsageOf("node-a", "0b9f1c9e-0000-4000-8000-000000000001", &tx, nil)
		if appOK {
			t.Fatalf("an app instance was read as a sandbox VM: %+v", app)
		}
		u, ok := sandboxEgressUsageOf("node-a", instance, &tx, &internal)
		if !ok || u.SandboxID != sandboxID {
			t.Fatalf("sandbox reading = %+v, %v", u, ok)
		}
		return []SandboxEgressUsage{u}
	}
	start := time.Unix(1_800_000_000, 0)
	steps := []struct {
		after    time.Duration
		readings []SandboxEgressUsage
		want     int64 // the TxBytes recorded at this step; -1 for none
	}{
		{0, reading(100, 10), 100},                                         // first sight
		{time.Second, reading(500, 10), -1},                                // moved, too soon
		{sandboxEgressUsageEvery, reading(900, 40), 900},                   // moved, interval passed
		{2 * sandboxEgressUsageEvery, reading(900, 40), -1},                // idle
		{2*sandboxEgressUsageEvery + time.Second, reading(1500, 40), 1500}, // moved, interval passed
		{2*sandboxEgressUsageEvery + 2*time.Second, reading(1700, 40), -1}, // moved, too soon
		{2*sandboxEgressUsageEvery + 3*time.Second, nil, 1700},             // left: its last reading
		{2*sandboxEgressUsageEvery + 4*time.Second, nil, -1},               // recorded once
		{2*sandboxEgressUsageEvery + 5*time.Second, reading(1700, 40), -1}, // back after a failed report
	}
	for i, step := range steps {
		got = nil
		now := start.Add(step.after)
		p.recordSandboxEgressUsage(context.Background(), step.readings, now)
		switch {
		case step.want < 0 && len(got) != 0:
			t.Fatalf("step %d recorded %+v, want nothing", i, got)
		case step.want >= 0 && (len(got) != 1 || got[0].TxBytes != step.want || got[0].SandboxID != sandboxID ||
			got[0].NodeID != "node-a" || !got[0].ObservedAt.Equal(now)):
			t.Fatalf("step %d recorded %+v, want %d bytes at %s", i, got, step.want, now)
		}
	}
	if _, ok := sandboxEgressUsageOf("node-a", instance, nil, nil); ok {
		t.Fatal("a VM without a counter was read")
	}
}
