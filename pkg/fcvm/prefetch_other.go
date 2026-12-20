//go:build !linux

package fcvm

import "context"

func prefetchSwappedMemory(context.Context, string, int) (PrefetchReport, error) {
	return PrefetchReport{}, nil
}
