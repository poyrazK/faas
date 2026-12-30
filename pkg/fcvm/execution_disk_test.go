// adr: 171 — amendment 15: a code run gets the writable disk it was admitted with.
package fcvm

import (
	"context"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestWakeExecutionAsksForItsDisk(t *testing.T) {
	for _, tc := range []struct {
		name     string
		diskMB   int
		snapshot bool
		want     int64
	}{
		{"cold boot", 256, false, api.ExecutionDriveBytes(256)},
		{"template", 64, true, api.ExecutionDriveBytes(64)},
		{"a schedd without the field", 0, false, 0},
		{"a template from a schedd without the field", 0, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vmm := &fakeVMM{}
			m := newTestManager(&fakeRunner{}, vmm)
			m.fcVersion = "1.7.0"
			req := allowlistRunWake("run-disk")
			req.EphemeralDiskMB = tc.diskMB
			if tc.snapshot {
				req.Snapshot = &Snapshot{Networkless: true, FCVersion: "1.7.0", StorageKey: "snap/x/mem", VMStateStorageKey: "snap/x/vmstate"}
			}
			if _, err := m.WakeExecution(t.Context(), req); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = m.Destroy(context.Background(), "run-disk") })
			if tc.snapshot {
				if len(vmm.restoreSpecs) != 1 || vmm.restoreSpecs[0].SandboxLayerBytes != tc.want || vmm.restoreSpecs[0].bootGrownLayer != (tc.want > 0) {
					t.Fatalf("restores = %+v, want a %d-byte drive", vmm.restoreSpecs, tc.want)
				}
				return
			}
			if len(vmm.coldBootSpecs) != 1 || vmm.coldBootSpecs[0].SandboxLayerBytes != tc.want {
				t.Fatalf("cold boots = %+v, want a %d-byte drive", vmm.coldBootSpecs, tc.want)
			}
		})
	}
}

// The disk of live Runs is kept on top of the free-disk floor until they end.
func TestLiveRunsKeepTheirDiskReserved(t *testing.T) {
	m := newTestManager(&fakeRunner{}, &fakeVMM{})
	floor := &sandboxDiskFloor{reserved: m.reservedRunDisk}
	floor.set.Store(true)
	floor.value.Store(1)
	want := func(when string, bytes int64) {
		t.Helper()
		if got := floor.bytes(); got != bytes {
			t.Fatalf("floor %s = %d, want %d", when, got, bytes)
		}
	}
	for _, id := range []string{"run-a", "run-b"} {
		req := allowlistRunWake(id)
		req.EphemeralDiskMB = 256
		if _, err := m.WakeExecution(t.Context(), req); err != nil {
			t.Fatal(err)
		}
	}
	want("with two live runs", 1+2*api.ExecutionDriveBytes(256))
	woken := m.runDisks.reserve("run-c", 100)
	want("while a third wakes", 1+2*api.ExecutionDriveBytes(256)+100)
	woken()
	want("after its wake failed", 1+2*api.ExecutionDriveBytes(256))
	for _, id := range []string{"run-a", "run-b"} {
		if err := m.Destroy(context.Background(), id); err != nil {
			t.Fatal(err)
		}
	}
	want("after both ended", 1)

	m.runDisks.reserve("run-d", 100)
	floor.value.Store(0)
	want("switched off", 0)
}

func TestManagerCountsRunDiskOnItsJailer(t *testing.T) {
	v := &JailerVMM{}
	m := newTestManager(&fakeRunner{}, v)
	before := v.sandboxMinFreeDisk.bytes()
	m.runDisks.reserve("run", 100)
	if got := v.sandboxMinFreeDisk.bytes(); got != before+100 {
		t.Fatalf("floor = %d, want %d", got, before+100)
	}
}
