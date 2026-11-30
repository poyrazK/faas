// adr: 20261107122928 — amendment 10: the weekly saving an app would make by
// sleeping when idle or running at the suggested smaller ram_mb.
package apphealth

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestEstimateSavings(t *testing.T) {
	// An hour a day awake: 50 min idle on its own CPU, 10 min holding
	// connections, then requests and the ladder's grace, which cannot be
	// saved. Its peak of 16 MB fits 256 MB, 768 MB less than 1024.
	awake := AwakeEvidence{Known: true, AwakeSeconds: 3600, InstanceSeconds: 3600, Reasons: map[string]int{
		api.AwakeReasonCPU: 3000, api.AwakeReasonNet: 600, api.AwakeReasonRequests: 1000, api.AwakeReasonPausable: 500}}
	oversized := MemoryPeakEvidence{Known: true, PeakMB: 16, GuestLimitMB: 984, CoveredHours: 168}
	fits := MemoryPeakEvidence{Known: true, PeakMB: 600, GuestLimitMB: 984, CoveredHours: 168}
	const (
		sleep = int64(3600) * (1024 + api.PerVMOverheadMB) * 7
		ram   = int64(3600) * 768 * 7
	)
	for _, tc := range []struct {
		name                 string
		in                   SavingsInput
		sleepKnown, ramKnown bool
		sleepMBS, ramMBS     int64
		sleepReason          string
	}{
		{name: "both savings", in: SavingsInput{RAMMB: 1024, Peak: oversized, Awake: awake, MemoryKnown: true},
			sleepKnown: true, ramKnown: true, sleepMBS: sleep, ramMBS: ram, sleepReason: api.AwakeReasonCPU},
		{name: "a worker works awake", in: SavingsInput{RAMMB: 1024, ExecutionMode: api.ExecutionModeWorker, Peak: oversized, Awake: awake, MemoryKnown: true},
			ramKnown: true, ramMBS: ram},
		{name: "short of memory needs more, not less", in: SavingsInput{RAMMB: 1024, Peak: oversized, Awake: awake, MemoryKnown: true, PressureRecent: true},
			sleepKnown: true, sleepMBS: sleep, sleepReason: api.AwakeReasonCPU},
		{name: "unread pressure tells nothing about RAM", in: SavingsInput{RAMMB: 1024, Peak: oversized, Awake: awake},
			sleepKnown: true, sleepMBS: sleep, sleepReason: api.AwakeReasonCPU},
		{name: "a peak that fits saves nothing", in: SavingsInput{RAMMB: 1024, Peak: fits, Awake: awake, MemoryKnown: true},
			sleepKnown: true, ramKnown: true, sleepMBS: sleep, sleepReason: api.AwakeReasonCPU},
		{name: "no awake share, no estimate", in: SavingsInput{RAMMB: 1024, Peak: oversized, MemoryKnown: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := EstimateSavings(tc.in)
			if got.SleepKnown != tc.sleepKnown || got.RAMKnown != tc.ramKnown || got.SleepMBSeconds != tc.sleepMBS ||
				got.RAMMBSeconds != tc.ramMBS || got.SleepReason != tc.sleepReason {
				t.Fatalf("EstimateSavings = %+v", got)
			}
			if (got.Downsize != nil) != (tc.ramMBS > 0) {
				t.Fatalf("downsize = %+v, want one only with a RAM saving", got.Downsize)
			}
		})
	}
	got := EstimateSavings(SavingsInput{RAMMB: 1024, Peak: oversized, Awake: awake, MemoryKnown: true})
	if g := got.RAMGBHours(); g != 5.25 {
		t.Fatalf("RAM saving = %v GB-h, want 5.25", g)
	}
}

// ReadSavings reads the pressure rollup next to the resource minutes; a
// store without the rollup leaves the RAM saving unknown.
func TestReadSavings(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	app := state.App{ID: "7d1e3f8a-0b5c-4c2e-9a6f-3c1d2e4f5a6b", RAMMB: 1024}
	rows := awakeRows(now, 60, 60, api.AwakeReasonCPU)
	for i := range rows {
		rows[i].MemPeakMB, rows[i].MemLimitMB = 16, 984
	}
	got := ReadSavings(context.Background(), &fakeResourceMinutes{rows: rows}, app, now)
	if !got.SleepKnown || got.SleepMBSeconds != int64(3600)*(1024+api.PerVMOverheadMB)*7 || got.RAMKnown {
		t.Fatalf("without the pressure rollup = %+v", got)
	}
	got = ReadSavings(context.Background(), pressureMinuteReader{&fakeResourceMinutes{rows: rows}}, app, now)
	if !got.RAMKnown || got.RAMMBSeconds != int64(3600)*768*7 {
		t.Fatalf("with the pressure rollup = %+v", got)
	}
}

type pressureMinuteReader struct{ *fakeResourceMinutes }

func (pressureMinuteReader) AppMemoryPressure(context.Context, string) (state.AppMemoryPressure, bool, error) {
	return state.AppMemoryPressure{}, false, nil
}

func (pressureMinuteReader) RecordAppMemoryPressure(context.Context, string, time.Time, int, int, int) error {
	return nil
}
