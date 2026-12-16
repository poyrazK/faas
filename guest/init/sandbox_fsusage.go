package main

import (
	"math"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// fsUsageFrom turns statfs counts into bytes: total is the blocks an
// unprivileged writer can fill (used plus available), used is the blocks
// not free. Root's reserved blocks count in neither.
func fsUsageFrom(blockSize, blocks, free, avail uint64) sandboxproto.FsUsageResult {
	if free > blocks {
		free = blocks
	}
	used := blocks - free
	return sandboxproto.FsUsageResult{UsedBytes: clampBytes(used, blockSize), TotalBytes: clampBytes(used+avail, blockSize)}
}

func clampBytes(n, size uint64) int64 {
	if size != 0 && n > math.MaxInt64/size {
		return math.MaxInt64
	}
	return int64(n * size)
}
