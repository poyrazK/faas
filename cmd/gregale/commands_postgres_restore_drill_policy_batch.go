package main

import (
	"context"
	"os"
	"sync"
	"syscall"

	"github.com/onebox-faas/faas/pkg/api"
	"golang.org/x/sync/errgroup"
)

const maxRestoreDrillPolicyConcurrency = 8

type restoreDrillAdmissionBudget struct {
	mu        sync.Mutex
	remaining int
}

type restoreDrillPolicyBatch struct {
	admissions restoreDrillAdmissionBudget
	locks      restoreDrillReceiptLocks
}

func verifyRestoreDrillPolicyBatch(ctx context.Context, client *api.Client, plan restoreDrillPolicyPlan, policy restoreDrillPolicy, options restoreDrillPolicyVerifyOptions, concurrency, limit int, results []restoreDrillPolicyVerificationRow) int {
	batch := restoreDrillPolicyBatch{admissions: restoreDrillAdmissionBudget{remaining: limit}}
	var workers errgroup.Group
	workers.SetLimit(concurrency)
	for i, target := range policy.Databases {
		initialDecision := make(chan struct{})
		releaseNext := sync.OnceFunc(func() { close(initialDecision) })
		targetOptions := options
		targetOptions.onWait = releaseNext
		workers.Go(func() error {
			defer releaseNext()
			results[i] = verifyRestoreDrillPolicyTarget(ctx, client, target, plan.Databases[i], targetOptions, &batch)
			return nil
		})
		// Start each target's initial decision in policy order. The slot stays
		// occupied during polling, while the next target can begin.
		<-initialDecision
	}
	_ = workers.Wait()
	return limit - batch.admissions.remaining
}

type restoreDrillReceiptLocks struct {
	mu     sync.Mutex
	active map[*restoreDrillReceiptLock]struct{}
}

type restoreDrillReceiptLock struct {
	file  *os.File
	info  os.FileInfo
	users int
}

func (locks *restoreDrillReceiptLocks) acquire(dir string) (func(), string) {
	const unavailable = "restore_drill_policy_receipt_unavailable"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, unavailable
	}
	file, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, unavailable
	}
	info, err := file.Stat()
	if err != nil || !info.IsDir() {
		_ = file.Close()
		return nil, unavailable
	}

	locks.mu.Lock()
	defer locks.mu.Unlock()
	// Share one directory lock among this invocation's receipt writers.
	// A separate process still needs its own exclusive lock.
	for existing := range locks.active {
		if os.SameFile(info, existing.info) {
			_ = file.Close()
			existing.users++
			return func() { locks.release(existing) }, ""
		}
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, "restore_drill_policy_receipt_busy"
	}
	entry := &restoreDrillReceiptLock{file: file, info: info, users: 1}
	if locks.active == nil {
		locks.active = make(map[*restoreDrillReceiptLock]struct{})
	}
	locks.active[entry] = struct{}{}
	return func() { locks.release(entry) }, ""
}

func (locks *restoreDrillReceiptLocks) release(entry *restoreDrillReceiptLock) {
	locks.mu.Lock()
	defer locks.mu.Unlock()
	entry.users--
	if entry.users == 0 {
		_ = entry.file.Close()
		delete(locks.active, entry)
	}
}
