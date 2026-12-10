package fcvm

import (
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestCaptureDeltaMetrics(t *testing.T) {
	reg := prometheus.NewRegistry()
	o := NewCaptureDeltaMetrics(reg)
	o.CaptureUpload(2<<30, false)
	o.CaptureUpload(40<<20, true)
	o.Rebuild("mem", 3*time.Second, false)
	want := `
# HELP vmmd_sandbox_capture_upload_bytes_total Bytes of sandbox pause capture memory uploaded to the shared store, as a delta against the previous capture or as the whole image (ADR-20261122132055 memory delta amendment).
# TYPE vmmd_sandbox_capture_upload_bytes_total counter
vmmd_sandbox_capture_upload_bytes_total{kind="delta"} 4.194304e+07
vmmd_sandbox_capture_upload_bytes_total{kind="whole"} 2.147483648e+09
`
	if err := testutil.GatherAndCompare(reg, strings.NewReader(want), "vmmd_sandbox_capture_upload_bytes_total"); err != nil {
		t.Fatal(err)
	}
	if n := testutil.CollectAndCount(reg, "vmmd_storage_delta_rebuild_seconds"); n != 1 {
		t.Fatalf("%d rebuild series, want 1", n)
	}
}

// adr: 20261122132055 — memory delta amendment: vmmd hands the base on only
// with its switch on and for a Diff capture over at most half the image.
func TestMemDeltaBaseFor(t *testing.T) {
	const base = "snap/sandbox-session-acct/captures/a/v2/mem"
	for _, tc := range []struct {
		name      string
		on        bool
		base      string
		diff, mem int64
		want      string
	}{
		{"small diff", true, base, 100, 1000, base},
		{"exactly half", true, base, 500, 1000, base},
		{"over half", true, base, 501, 1000, ""},
		{"switch off", false, base, 100, 1000, ""},
		{"no base", true, "", 100, 1000, ""},
		{"full capture", true, base, -1, 1000, ""},
		{"unknown image size", true, base, 100, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := (&JailerVMM{}).WithSandboxCaptureDeltas(tc.on)
			if got := v.memDeltaBaseFor(SnapshotSpec{memDeltaBase: tc.base}, tc.diff, tc.mem); got != tc.want {
				t.Fatalf("memDeltaBaseFor = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestValidMemDeltaBase(t *testing.T) {
	const mem = "snap/sandbox-session-acct/captures/b/v2/mem"
	for _, tc := range []struct {
		name, base string
		want       bool
	}{
		{"previous capture", "snap/sandbox-session-acct/captures/a/v2/mem", true},
		{"itself", mem, false},
		{"empty", "", false},
		{"other account", "snap/sandbox-session-other/captures/a/v2/mem", false},
		{"drive key", "snap/sandbox-session-acct/captures/a/v2/drive", false},
		{"app snapshot", "snap/app/v2/mem", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := validMemDeltaBase(tc.base, mem, "acct"); got != tc.want {
				t.Fatalf("validMemDeltaBase(%q) = %v, want %v", tc.base, got, tc.want)
			}
		})
	}
}
