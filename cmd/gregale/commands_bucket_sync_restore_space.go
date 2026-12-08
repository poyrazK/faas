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
	wake  chan struct{}

	mu       sync.Mutex
	reserved map[uint64]bucketSyncRestoreSpaceReservations
}

type bucketSyncRestoreSpaceReservations struct {
	bytes        uint64
	replacements int
	released     chan struct{}
}

type bucketSyncRestoreSpaceWait struct {
	released <-chan struct{}
	prepared *bucketSyncPullPreparation
}

func (bucketSyncRestoreSpaceWait) Error() string {
	return "waiting for an active restore reservation"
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

func (budget *bucketSyncStagingBudget) reserveRestoreSpace(ctx context.Context, parent *os.Root, size int64, replacing bool) (func(), error) {
	if budget == nil || budget.restoreSpace == nil {
		return func() {}, nil
	}
	return budget.restoreSpace.reserve(ctx, parent, uint64(size), replacing)
}

func (budget *bucketSyncRestoreSpaceBudget) reserve(ctx context.Context, parent *os.Root, required uint64, replacing bool) (func(), error) {
	// Sample free space and update reservations together. A download cannot
	// finish and release its reservation between another worker's sample and
	// that worker's admission decision.
	budget.mu.Lock()
	defer budget.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pool, available, err := budget.probe(parent)
	if err != nil {
		return nil, fmt.Errorf("could not measure restore filesystem space: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Sibling volumes can limit their own available bytes but still compete
	// for the same pool. Account for its outstanding reservations here.
	reserved := budget.reserved[pool]
	if available < budget.floor || available-budget.floor < required {
		// A replacement temporarily holds both stages. Publishing it or
		// discarding a failed replacement can return allocated bytes.
		if reserved.replacements != 0 {
			return nil, bucketSyncRestoreSpaceWait{released: reserved.released}
		}
		return nil, bucketSyncRestoreSpaceError{available: available, reserved: reserved.bytes, required: required, floor: budget.floor}
	}
	if available-budget.floor-required < reserved.bytes {
		// The sample already reflects any bytes written by active downloads.
		// Recheck when one finishes and gives up its full reservation.
		return nil, bucketSyncRestoreSpaceWait{released: reserved.released}
	}
	if required == 0 {
		return func() {}, nil
	}
	if reserved.released == nil {
		reserved.released = make(chan struct{})
	}
	reserved.bytes += required
	if replacing {
		reserved.replacements++
	}
	budget.reserved[pool] = reserved
	return func() {
		budget.mu.Lock()
		defer budget.mu.Unlock()
		reserved := budget.reserved[pool]
		close(reserved.released)
		reserved.bytes -= required
		if replacing {
			reserved.replacements--
		}
		if reserved.bytes == 0 {
			delete(budget.reserved, pool)
		} else {
			reserved.released = make(chan struct{})
			budget.reserved[pool] = reserved
		}
		select {
		case budget.wake <- struct{}{}:
		default:
		}
	}, nil
}
