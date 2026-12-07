package logbuf

import (
	"testing"
	"time"
)

func TestRing_WindowTracksAllowanceLossWithoutWarning(t *testing.T) {
	base := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	r := New(1024 * 1024)
	r.SetHourlyByteAllowance(6)
	r.commitLocked("stdout", "marker", base)
	r.commitLocked("stderr", "first drop", base.Add(time.Second))
	dropped := base.Add(2 * time.Second)
	r.commitLocked("stderr", "actual error", dropped)
	for _, tc := range []struct {
		start, end time.Time
		loss       bool
	}{
		{base, base.Add(time.Second), false},
		{dropped, dropped.Add(time.Nanosecond), true},
		{dropped.Add(time.Nanosecond), dropped.Add(time.Second), false},
	} {
		got := r.SnapshotWindow(tc.start, tc.end, 10, 10)
		if got.AllowanceLoss != tc.loss || got.ScanLimited || got.AllowanceUnknown {
			t.Fatalf("window [%v,%v) = %+v; want loss %v", tc.start, tc.end, got, tc.loss)
		}
		if tc.loss && len(got.Lines) != 0 {
			t.Fatalf("one-time warning leaked into later window: %+v", got)
		}
	}
}

func TestRing_WindowAllowanceJournalRemainsBounded(t *testing.T) {
	r := New(1024)
	base := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	for i := 0; i < maxAllowanceDropSpans+1; i++ {
		r.recordAllowanceDropLocked(base.Add(time.Duration(i) * time.Minute))
	}
	if len(r.allowanceDropSpans) != maxAllowanceDropSpans {
		t.Fatal("drop journal escaped its cap")
	}
	got := r.SnapshotWindow(base, base.Add(time.Nanosecond), 10, 10)
	if got.AllowanceLoss || !got.AllowanceUnknown {
		t.Fatalf("discarded history appeared certain: %+v", got)
	}
}

func TestRing_WindowBoundsScanWhenTimestampsReorder(t *testing.T) {
	r := New(1024)
	base := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	r.commitLocked("stdout", "later outside", base.Add(time.Minute))
	r.commitLocked("stdout", "earliest outside", base)
	r.commitLocked("stdout", "marker", base.Add(time.Second))
	r.commitLocked("stdout", "outside end", base.Add(2*time.Second))
	start, end := base.Add(time.Second), base.Add(2*time.Second)
	got := r.SnapshotWindow(start, end, 10, 2)
	if !got.ScanLimited || len(got.Lines) != 0 {
		t.Fatalf("scan cap not enforced: %+v", got)
	}
	got = r.SnapshotWindow(start, end, 10, 4)
	if got.ScanLimited || len(got.Lines) != 1 || got.Lines[0].Line != "marker" {
		t.Fatalf("full scan disagrees: %+v", got)
	}
}

func TestRing_WindowSeeksPastOlderRowsOnOrderedRing(t *testing.T) {
	r := New(1 << 20)
	base := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	for i := 0; i < 1000; i++ {
		r.commitLocked("stdout", "older", base.Add(time.Duration(i)*time.Millisecond))
	}
	start := base.Add(time.Second)
	end := start.Add(time.Nanosecond)
	r.commitLocked("stdout", "marker", start)
	r.commitLocked("stdout", "outside end", end)
	got := r.SnapshotWindow(start, end, 10, 1)
	if got.ScanLimited || len(got.Lines) != 1 || got.Lines[0].Line != "marker" {
		t.Fatalf("window should seek past irrelevant rows: %+v", got)
	}
}
