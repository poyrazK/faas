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
