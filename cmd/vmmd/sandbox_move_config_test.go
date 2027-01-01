package main

import (
	"path/filepath"
	"testing"
)

// adr: 20270101161500 — live moves are off by default, and turn on the Diff
// captures that keep their rounds short.
func TestLoadConfig_SandboxLiveMove(t *testing.T) {
	for _, tc := range []struct {
		name, move, diff   string
		wantMove, wantDiff bool
	}{
		{name: "default"},
		{name: "on", move: "1", wantMove: true, wantDiff: true},
		{name: "on beside diff captures off", move: "1", diff: "0", wantMove: true, wantDiff: true},
		{name: "diff captures alone", diff: "1", wantDiff: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FAAS_SANDBOX_LIVE_MOVE", tc.move)
			t.Setenv("FAAS_SANDBOX_DIFF_SNAPSHOTS", tc.diff)
			cfg, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml"))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.SandboxLiveMove != tc.wantMove || cfg.SandboxDiffSnapshots != tc.wantDiff {
				t.Fatalf("move %v, diff captures %v; want %v, %v", cfg.SandboxLiveMove, cfg.SandboxDiffSnapshots, tc.wantMove, tc.wantDiff)
			}
		})
	}
}
