package api

import "testing"

// adr: 171 — amendment 15. The overhead covers ext4's metadata on the largest shape
// (16 MB of a 2 GB drive), so a Run can fill what it was admitted with.
func TestExecutionDriveBytes(t *testing.T) {
	for _, mb := range []int{64, 128, 256, 512, 1024, 2048} {
		if got, want := ExecutionDriveBytes(mb), int64(mb+24)<<20; got != want {
			t.Errorf("ExecutionDriveBytes(%d) = %d, want %d", mb, got, want)
		}
	}
	for _, mb := range []int{-1, 0, 65, 4096} {
		if got := ExecutionDriveBytes(mb); got != 0 {
			t.Errorf("ExecutionDriveBytes(%d) = %d, want 0", mb, got)
		}
	}
}
