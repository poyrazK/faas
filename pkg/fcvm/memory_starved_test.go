// adr: 482 — a memory-starved guest is the app's verdict (Amendment 2).
package fcvm

import (
	"context"
	"testing"
	"time"
)

// The liveness loop tells a memory-starved guest from a busy host by the
// guest's own report, so the Manager keeps it even with no schedd relay
// wired, and only for live app instances (prod 2026-12-20).
func TestMemoryStarvedSince(t *testing.T) {
	m := newTestManager(&fakeRunner{}, &fakeVMM{})
	m.live["app"] = &Instance{Lease: Lease{Instance: "app"}}
	m.live["exec"] = &Instance{Lease: Lease{Instance: "exec"}, ExecutionOnly: true}
	m.live["job"] = &Instance{Lease: Lease{Instance: "job"}, IsJob: true}
	before := time.Now()

	if _, _, ok := m.MemoryStarvedSince("app", before.Add(-time.Hour)); ok {
		t.Fatal("an instance with no report counted as starved")
	}
	for _, id := range []string{"app", "exec", "job", "missing"} {
		m.ReportMemoryPressure(context.Background(), id, 9, 103, 80, false)
	}
	cases := []struct {
		name     string
		instance string
		since    time.Time
		wantOK   bool
	}{
		{name: "report inside the window", instance: "app", since: before.Add(-time.Minute), wantOK: true},
		{name: "report older than the window", instance: "app", since: time.Now().Add(time.Minute)},
		{name: "execution-only VM", instance: "exec", since: before.Add(-time.Minute)},
		{name: "job VM", instance: "job", since: before.Add(-time.Minute)},
		{name: "unknown instance", instance: "missing", since: before.Add(-time.Minute)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			available, total, ok := m.MemoryStarvedSince(tc.instance, tc.since)
			if ok != tc.wantOK || (ok && (available != 9 || total != 103)) {
				t.Fatalf("got (%d, %d, %v), want ok=%v with 9/103", available, total, ok, tc.wantOK)
			}
		})
	}
}
