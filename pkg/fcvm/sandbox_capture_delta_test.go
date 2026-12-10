package fcvm

import "testing"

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
