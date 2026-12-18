package main

import (
	"math"
	"testing"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestFsUsageFrom(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		size, blocks, free, avail uint64
		want                      sandboxproto.FsUsageResult
	}{
		{"reserved blocks count in neither", 4096, 1000, 300, 250, sandboxproto.FsUsageResult{UsedBytes: 700 * 4096, TotalBytes: 950 * 4096}},
		{"empty", 4096, 1000, 1000, 950, sandboxproto.FsUsageResult{TotalBytes: 950 * 4096}},
		{"free above blocks", 4096, 10, 20, 10, sandboxproto.FsUsageResult{TotalBytes: 10 * 4096}},
		{"no overflow", 1 << 20, math.MaxUint64 / 2, 0, 0, sandboxproto.FsUsageResult{UsedBytes: math.MaxInt64, TotalBytes: math.MaxInt64}},
	} {
		if got := fsUsageFrom(tc.size, tc.blocks, tc.free, tc.avail); got != tc.want {
			t.Errorf("%s: fsUsageFrom = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}
