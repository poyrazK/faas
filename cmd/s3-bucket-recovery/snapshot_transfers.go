package main

import (
	"context"
	"sync"

	"github.com/onebox-faas/faas/pkg/api"
	"golang.org/x/sync/semaphore"
)

func transferSnapshotObjects(ctx context.Context, count, workers int, size func(int) int64, transfer func(context.Context, int) error) error {
	for start := 0; start < count; {
		if usesSnapshotMultipart(size(start)) {
			if err := transfer(ctx, start); err != nil {
				return err
			}
			start++
			continue
		}
		// Drain smaller-object work before processing a large object on its own.
		end := start + 1
		for end < count && !usesSnapshotMultipart(size(end)) {
			end++
		}
		if err := transferSnapshotSinglePUTs(ctx, start, end, workers, size, transfer); err != nil {
			return err
		}
		start = end
	}
	return ctx.Err()
}

func transferSnapshotSinglePUTs(ctx context.Context, start, end, workers int, size func(int) int64, transfer func(context.Context, int) error) error {
	workerContext, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var group sync.WaitGroup
	slots := semaphore.NewWeighted(int64(workers))
	// Bound the combined sizes of active objects. Each transfer can hold
	// both source and read-back buffers until destination verification.
	buffered := semaphore.NewWeighted(api.MaxObjectProxiedRequestBytes)
	for i := start; i < end; i++ {
		weight := max(1, size(i))
		if err := slots.Acquire(workerContext, 1); err != nil {
			break
		}
		if err := buffered.Acquire(workerContext, weight); err != nil {
			slots.Release(1)
			break
		}
		group.Go(func() {
			defer slots.Release(1)
			defer buffered.Release(weight)
			if workerContext.Err() != nil {
				return
			}
			if err := transfer(workerContext, i); err != nil {
				cancel(err)
			}
		})
	}
	group.Wait()
	return context.Cause(workerContext)
}
