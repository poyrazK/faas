package api

import (
	"testing"
	"time"
)

func TestParseSandboxVolumeBackupSec(t *testing.T) {
	for in, want := range map[string]time.Duration{"": 10 * time.Minute, " 60 ": time.Minute, "600": 10 * time.Minute,
		"59": 0, "601": 0, "1m": 0, "-60": 0} {
		got, err := ParseSandboxVolumeBackupSec(in)
		if got != want || (err != nil) != (want == 0) {
			t.Errorf("%q = %v, %v, want %v", in, got, err, want)
		}
	}
}
