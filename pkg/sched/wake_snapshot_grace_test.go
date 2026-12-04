package sched

import (
	"testing"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
)

// The grace covers the first api.PlatformWakeSnapshotGrace of a stretch of
// cold boots awaiting a snapshot, per deployment and node (2026-11-30: a
// parked app cold-booted for four minutes after its snapshot was retired).
func TestSnapshotGraceTracker(t *testing.T) {
	t0 := time.Date(2026, 11, 30, 8, 42, 31, 0, time.UTC)
	grace := api.PlatformWakeSnapshotGrace
	type wake struct {
		at               time.Duration
		dep, node        string
		awaits, restored bool
		end              bool // the refresher captured dep on node
		want             bool
	}
	for _, tc := range []struct {
		name  string
		wakes []wake
	}{
		{name: "grace then counted", wakes: []wake{
			{at: 0, dep: "d", node: "n", awaits: true, want: true},
			{at: 25 * time.Second, dep: "d", node: "n", awaits: true, want: true},
			{at: grace, dep: "d", node: "n", awaits: true, want: false},
			{at: 4 * time.Minute, dep: "d", node: "n", awaits: true, want: false},
		}},
		{name: "a restore ends the stretch", wakes: []wake{
			{at: 0, dep: "d", node: "n", awaits: true, want: true},
			{at: 2 * time.Minute, dep: "d", node: "n", restored: true, want: false},
			{at: 3 * time.Minute, dep: "d", node: "n", awaits: true, want: true},
		}},
		{name: "a recapture ends the stretch", wakes: []wake{
			{at: 0, dep: "d", node: "n", awaits: true, want: true},
			{at: 30 * time.Second, dep: "d", node: "n", end: true},
			{at: 10 * time.Minute, dep: "d", node: "n", awaits: true, want: true},
		}},
		{name: "a quiet hour ends the stretch", wakes: []wake{
			{at: 0, dep: "d", node: "n", awaits: true, want: true},
			{at: 2 * time.Hour, dep: "d", node: "n", awaits: true, want: true},
		}},
		{name: "nodes and deployments are separate", wakes: []wake{
			{at: 0, dep: "d", node: "n", awaits: true, want: true},
			{at: 2 * time.Minute, dep: "d", node: "other", awaits: true, want: true},
			{at: 2 * time.Minute, dep: "next", node: "n", awaits: true, want: true},
			{at: 2 * time.Minute, dep: "d", node: "n", awaits: true, want: false},
		}},
		{name: "a cold boot the app requires earns nothing", wakes: []wake{
			{at: 0, dep: "d", node: "n", want: false},
			{at: time.Second, dep: "", node: "n", awaits: true, want: false},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var tr snapshotGraceTracker
			for i, w := range tc.wakes {
				if w.end {
					tr.end(w.dep, w.node)
					continue
				}
				if got := tr.observe(w.dep, w.node, w.awaits, w.restored, t0.Add(w.at)); got != w.want {
					t.Fatalf("wake %d at +%s: grace = %v, want %v", i, w.at, got, w.want)
				}
			}
		})
	}
}

func TestColdBootAwaitsSnapshot(t *testing.T) {
	cold := &WakeOutcome{Method: vmmdpb.WakeMethod_WAKE_COLD_BOOT, RequestedMethod: vmmdpb.WakeMethod_WAKE_COLD_BOOT}
	fellBack := &WakeOutcome{Method: vmmdpb.WakeMethod_WAKE_COLD_BOOT, RequestedMethod: vmmdpb.WakeMethod_WAKE_RESTORE}
	restored := &WakeOutcome{Method: vmmdpb.WakeMethod_WAKE_RESTORE, RequestedMethod: vmmdpb.WakeMethod_WAKE_RESTORE}
	for _, tc := range []struct {
		reason string
		out    *WakeOutcome
		want   bool
	}{
		{reason: ColdReasonSnapshotsStale, out: cold, want: true},
		{reason: ColdReasonNoSnapshot, out: cold, want: true},
		{reason: ColdReasonFCVersion, out: cold, want: true},
		{reason: ColdReasonCPUIncompatible, out: cold, want: true},
		{reason: "", out: fellBack, want: true},
		{reason: ColdReasonInstanceMode, out: cold},
		{reason: ColdReasonEphemeralSecret, out: cold},
		{reason: ColdReasonLookupFailed, out: cold},
		{reason: "", out: restored},
		{reason: ColdReasonNoSnapshot, out: nil},
	} {
		if got := coldBootAwaitsSnapshot(tc.reason, tc.out); got != tc.want {
			t.Errorf("coldBootAwaitsSnapshot(%q, %+v) = %v, want %v", tc.reason, tc.out, got, tc.want)
		}
	}
}
