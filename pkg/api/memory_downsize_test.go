// adr: 20261107122928 — amendment 8: down-sizing advice keeps the guest
// kernel's share plus twice the measured peak, never goes below the floor,
// and stays quiet without a day of evidence or a real saving.
package api

import (
	"strings"
	"testing"
)

func TestRightSizeMemoryDown(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		ram, peak, limit, coverage int
		want                       int // 0: no suggestion
	}{
		// loadtest-hello on prod: 1024 MB, guest limit 984, peak 16 MB.
		{name: "idle 1 GB app goes to the floor", ram: 1024, peak: 16, limit: 984, coverage: 168, want: 256},
		// adservice: 512 MB, guest limit 481, peak 151 MB -> 31 + 302 = 333 -> 384.
		{name: "rounds kernel share plus twice the peak up to a step", ram: 512, peak: 151, limit: 481, coverage: 168, want: 384},
		// windmill: 1024 MB, peak 607 MB -> 40 + 1214 > 1024.
		{name: "peak needs the whole size", ram: 1024, peak: 607, limit: 984, coverage: 168},
		// frontend: 256 MB, peak 25 MB: already at the cold-boot floor.
		{name: "small app at the floor", ram: 256, peak: 25, limit: 229, coverage: 168},
		{name: "saving exactly the minimum", ram: 320, peak: 11, limit: 288, coverage: 168, want: 256},
		{name: "saving below the minimum", ram: 300, peak: 11, limit: 268, coverage: 168},
		{name: "less than a day of evidence", ram: 1024, peak: 16, limit: 984, coverage: 23},
		{name: "no peak", ram: 1024, limit: 984, coverage: 168},
		{name: "limit above ram", ram: 256, peak: 10, limit: 300, coverage: 168},
		// Raised from 512 MB (limit 481) to 1024 with nothing awake since:
		// a 543 MB "kernel share" is the old size, not the guest kernel.
		{name: "evidence from a smaller size", ram: 1024, peak: 100, limit: 481, coverage: 168},
		{name: "kernel share within bound", ram: 2048, peak: 100, limit: 2008, coverage: 168, want: 256},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := RightSizeMemoryDown(tc.ram, tc.peak, tc.limit, tc.coverage)
			if tc.want == 0 {
				if ok {
					t.Fatalf("suggested %+v, want none", got)
				}
				return
			}
			if !ok || got.SuggestedMB != tc.want {
				t.Fatalf("suggested %d (ok %v), want %d", got.SuggestedMB, ok, tc.want)
			}
		})
	}
}

func TestMemoryDownsizingAdvice(t *testing.T) {
	d, ok := RightSizeMemoryDown(1024, 16, 984, 200)
	if !ok {
		t.Fatal("no suggestion")
	}
	advice := d.Advice()
	// Billing charges ram_mb + 8 MB: (1024-256)/1032 = 74%.
	for _, want := range []string{"16 MB of 1024 MB", "last 7 days", "ram_mb 256 MB", "74% less"} {
		if !strings.Contains(advice, want) {
			t.Errorf("advice %q lacks %q", advice, want)
		}
	}
	if d, _ := RightSizeMemoryDown(1024, 16, 984, 30); !strings.Contains(d.Advice(), "30 hours") {
		t.Errorf("advice %q, want 30 hours", d.Advice())
	}
}
