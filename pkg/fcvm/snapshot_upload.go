package fcvm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"golang.org/x/sync/errgroup"
)

// Both paths are private, immutable exports of the same pause boundary.
// An empty memory path means local publication already moved the file.
type snapshotUpload struct {
	store                          storage.StorageBackend
	memoryPath, memoryBase         string
	driveKey, drivePath, driveBase string
}

func (u snapshotUpload) putMemory(ctx context.Context, spec SnapshotSpec) error {
	if u.memoryPath == "" {
		return nil
	}
	f, err := os.Open(u.memoryPath) //nolint:forbidigo // vmmd's private snapshot export
	if err != nil {
		return fmt.Errorf("vmm: open snapshot mem for publish: %w", err)
	}
	var mem io.Reader = f
	if u.memoryBase != "" {
		mem = storage.WithMemoryDeltaBase(f, u.memoryBase)
		if spec.memDeltaUsed != nil {
			*spec.memDeltaUsed = u.memoryBase
		}
	}
	if err := errors.Join(u.store.Put(ctx, spec.StorageKey, mem), f.Close()); err != nil {
		return fmt.Errorf("vmm: publish snapshot mem: %w", err)
	}
	return nil
}

func (u snapshotUpload) putDrive(ctx context.Context) error {
	if u.driveKey == "" {
		return nil
	}
	f, err := os.Open(u.drivePath) //nolint:forbidigo // vmmd's immutable drive clone
	if err != nil {
		return fmt.Errorf("vmm: open snapshot private drive for publish: %w", err)
	}
	if err := errors.Join(u.store.Put(ctx, u.driveKey, storage.WithDriveDeltaBase(f, u.driveBase)), f.Close()); err != nil {
		return fmt.Errorf("vmm: publish snapshot private drive: %w", err)
	}
	return nil
}

// Restrict overlap to ordinary remote init captures under a fresh UUID.
// Legacy, sealed, migration and warm paths retain ordered publication.
func (u snapshotUpload) canOverlap(spec SnapshotSpec) bool {
	return u.memoryPath != "" && u.driveKey != "" &&
		storage.IsRemoteBackendKind(os.Getenv("FAAS_STORAGE_BACKEND")) &&
		ordinaryInitSnapshot(spec) && u.driveKey == state.SnapshotDriveKey(state.Snapshot{StorageKey: spec.StorageKey})
}

func ordinaryInitSnapshot(spec SnapshotSpec) bool {
	if spec.Storage != nil || spec.ResumeBeforePublish ||
		spec.whilePaused != nil || spec.memDeltaBase != "" || spec.functionMigration != nil ||
		spec.functionMigrationGrant != nil || spec.admittedGrant != nil || spec.nativeRuntime != nil {
		return false
	}
	// Sandbox, agent and execution-template snapshots also use v2 keys.
	// Only a deployment has a nonzero UUID as the init namespace.
	namespace, _, ok := strings.Cut(strings.TrimPrefix(spec.StorageKey, "snap/"), "/captures/")
	deployment, err := uuid.Parse(namespace)
	if !ok || err != nil || deployment == uuid.Nil {
		return false
	}
	snap := state.Snapshot{StorageKey: spec.StorageKey}
	token, unique := state.SnapshotCaptureToken(spec.StorageKey)
	return unique && spec.StorageKey == state.SnapshotCaptureMemKey(namespace, state.SnapshotTierInit, token) &&
		spec.VMStateStorageKey == state.SnapshotVMStateKey(snap)
}

// VM state has already been published. Wait for both writers before the
// caller can measure, acknowledge, or clean up any part of the capture.
func (v *JailerVMM) publishSnapshotData(ctx context.Context, spec SnapshotSpec, upload snapshotUpload, timer *captureTimer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if upload.canOverlap(spec) && v.overlapSnapshotUpload.TryLock() {
		defer v.overlapSnapshotUpload.Unlock()
		group, writeCtx := errgroup.WithContext(ctx)
		group.Go(func() error { return upload.putMemory(writeCtx, spec) })
		group.Go(func() error { return upload.putDrive(writeCtx) })
		err := group.Wait()
		timer.mark("publish_mem_drive")
		if err != nil {
			return err
		}
		return ctx.Err()
	}
	if err := upload.putMemory(ctx, spec); err != nil {
		return err
	}
	timer.mark("publish_mem")
	if err := upload.putDrive(ctx); err != nil {
		return err
	}
	timer.mark("publish_drive")
	return nil
}
