package main

import (
	"context"
	"fmt"
	"os"
	"sync"
)

type bucketSyncRestoreSpaceBudget struct {
	floor uint64
	probe bucketSyncSpaceProbe

	mu       sync.Mutex
	reserved map[uint64]uint64
}

type bucketSyncRestoreSpaceError struct {
	available uint64
	reserved  uint64
	required  uint64
	floor     uint64
}

func (err bucketSyncRestoreSpaceError) Error() string {
	return fmt.Sprintf("destination filesystem has %d bytes available, %d bytes reserved by active downloads, and a %d-byte free-space floor. This download needs %d bytes.",
		err.available, err.reserved, err.floor, err.required)
}

func (budget *bucketSyncStagingBudget) reserveRestoreSpace(ctx context.Context, parent *os.Root, size int64) (func(), error) {
	if budget == nil || budget.restoreSpace == nil {
		return func() {}, nil
	}
	return budget.restoreSpace.reserve(ctx, parent, uint64(size))
}

func (budget *bucketSyncRestoreSpaceBudget) reserve(ctx context.Context, parent *os.Root, required uint64) (func(), error) {
	// Sample free space and update reservations together. A download cannot
	// finish and release its reservation between another worker's sample and
	// that worker's admission decision.
	budget.mu.Lock()
	defer budget.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	device, available, err := budget.probe(parent)
	if err != nil {
		return nil, fmt.Errorf("could not measure restore filesystem space: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	reserved := budget.reserved[device]
	if available < budget.floor || available-budget.floor < reserved || available-budget.floor-reserved < required {
		return nil, bucketSyncRestoreSpaceError{available: available, reserved: reserved, required: required, floor: budget.floor}
	}
	budget.reserved[device] += required
	return func() {
		budget.mu.Lock()
		defer budget.mu.Unlock()
		budget.reserved[device] -= required
		if budget.reserved[device] == 0 {
			delete(budget.reserved, device)
		}
	}, nil
}
