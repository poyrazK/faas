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
	reserved map[uint64]bucketSyncRestoreSpaceReservations
}

type bucketSyncRestoreSpaceReservations struct {
	bytes    uint64
	released chan struct{}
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
	for {
		release, released, err := budget.tryReserve(ctx, parent, required)
		if released == nil {
			return release, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-released:
		}
	}
}

func (budget *bucketSyncRestoreSpaceBudget) tryReserve(ctx context.Context, parent *os.Root, required uint64) (func(), <-chan struct{}, error) {
	// Sample free space and update reservations together. A download cannot
	// finish and release its reservation between another worker's sample and
	// that worker's admission decision.
	budget.mu.Lock()
	defer budget.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	device, available, err := budget.probe(parent)
	if err != nil {
		return nil, nil, fmt.Errorf("could not measure restore filesystem space: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	reserved := budget.reserved[device]
	if available < budget.floor || available-budget.floor < required {
		return nil, nil, bucketSyncRestoreSpaceError{available: available, reserved: reserved.bytes, required: required, floor: budget.floor}
	}
	if available-budget.floor-required < reserved.bytes {
		// The sample already reflects any bytes written by active downloads.
		// Recheck when one finishes and gives up its full reservation.
		return nil, reserved.released, nil
	}
	if required == 0 {
		return func() {}, nil, nil
	}
	if reserved.released == nil {
		reserved.released = make(chan struct{})
	}
	reserved.bytes += required
	budget.reserved[device] = reserved
	return func() {
		budget.mu.Lock()
		defer budget.mu.Unlock()
		reserved := budget.reserved[device]
		close(reserved.released)
		reserved.bytes -= required
		if reserved.bytes == 0 {
			delete(budget.reserved, device)
			return
		}
		reserved.released = make(chan struct{})
		budget.reserved[device] = reserved
	}, nil, nil
}
