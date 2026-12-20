// adr: 20261017 connection survival §2 (instance activity holds)
package activity

import (
	"testing"
	"time"
)

// TestHoldAndObserve: a bridge-only hold keeps the instance in flight
// without counting a request; Observe adds the bridge's reported exchanges
// to the request total and moves the quiet time forward only while nothing
// is in flight.
func TestHoldAndObserve(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_000, 0)
	c := New(func() time.Time { return now })

	tests := []struct {
		name         string
		step         func()
		wantInflight int64
		wantTotal    uint64
		wantQuiet    time.Time
	}{
		{"hold", func() { c.Hold("i") }, 1, 0, time.Time{}},
		{"observe while held keeps quiet", func() { c.Observe("i", 3, time.Unix(1_005, 0)) }, 1, 3, time.Time{}},
		{"release", func() { now = time.Unix(1_010, 0); c.End("i") }, 0, 3, time.Unix(1_010, 0)},
		{"observe later moves quiet", func() { c.Observe("i", 2, time.Unix(1_020, 0)) }, 0, 5, time.Unix(1_020, 0)},
		{"observe earlier does not move quiet back", func() { c.Observe("i", 0, time.Unix(1_015, 0)) }, 0, 5, time.Unix(1_020, 0)},
	}
	for _, tt := range tests {
		tt.step()
		inflight, quiet, _ := c.Quiet("i")
		total, _ := c.Total("i")
		if inflight != tt.wantInflight || total != tt.wantTotal || !quiet.Equal(tt.wantQuiet) {
			t.Fatalf("%s: (inflight, total, quiet) = (%d, %d, %v), want (%d, %d, %v)",
				tt.name, inflight, total, quiet, tt.wantInflight, tt.wantTotal, tt.wantQuiet)
		}
	}
	if last, _ := c.LastAt("i"); !last.Equal(time.Unix(1_020, 0)) {
		t.Fatalf("LastAt = %v, want 1020s", last)
	}

	c.Hold("")
	c.Observe("", 1, now)
	c.Observe("unseen", 0, time.Time{})
	if c.Size() != 1 {
		t.Fatalf("empty or no-op calls created state: size %d", c.Size())
	}
}

// A fence holds off the quiet pause without counting a request or moving
// the idle clock, and never brings back a forgotten instance
// (ADR-20261214155209 amendment 2).
func TestFenceHoldsQuietWithoutActivity(t *testing.T) {
	clock := time.Unix(1_800_000_000, 0)
	a := New(func() time.Time { return clock })
	if a.Fence("vm") {
		t.Fatal("fenced an instance never seen")
	}
	a.Begin("vm")
	a.End("vm")
	clock = clock.Add(time.Second)
	if !a.Fence("vm") {
		t.Fatal("fence refused on a tracked instance")
	}
	if n, _, _ := a.Quiet("vm"); n != 1 {
		t.Fatalf("quiet sees %d in flight under a fence, want 1", n)
	}
	if n, _ := a.Inflight("vm"); n != 0 {
		t.Fatalf("a fence showed as a request in flight: %d", n)
	}
	// A request that ends under the fence still sets the quiet time.
	a.Begin("vm")
	clock = clock.Add(time.Second)
	a.End("vm")
	_, endedAt, _ := a.Quiet("vm")
	if !endedAt.Equal(clock) {
		t.Fatalf("quiet since %s, want the request's end %s", endedAt, clock)
	}
	clock = clock.Add(time.Second)
	a.Unfence("vm")
	n, since, _ := a.Quiet("vm")
	if n != 0 || !since.Equal(endedAt) {
		t.Fatalf("after unfence: %d in flight since %s, want 0 since %s", n, since, endedAt)
	}
	if total, _ := a.Total("vm"); total != 2 {
		t.Fatalf("total %d, want the 2 requests", total)
	}
	a.Forget("vm")
	if a.Fence("vm") {
		t.Fatal("fenced a forgotten instance")
	}
	a.Unfence("vm")
	if _, ok := a.Inflight("vm"); ok {
		t.Fatal("unfence brought back a forgotten instance")
	}
}
