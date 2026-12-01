package object

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *Service) scanObjectVersionCapacity(ctx context.Context, st state.ObjectCapacityStore, b state.ObjectBucket, j state.ObjectCapacityReconciliation) (state.ObjectCapacityReconciliation, error) {
	versions, ok := s.Host.Store().(state.ObjectVersionInventoryStore)
	if !ok {
		return j, objectstorage.ErrUnsupported
	}
	backend, err := s.Host.ObjectStorage().Resolve(b.BackendID, b.BackendFingerprint)
	if err != nil {
		return j, objectstorage.ErrConfiguration
	}
	provider, ok := backend.Provider.(objectstorage.ObjectVersionInventoryProvider)
	if !ok {
		return j, objectstorage.ErrUnsupported
	}
	metrics, ok := s.Host.Store().(state.ObjectStorageProviderUsageStore)
	if !ok {
		return j, objectstorage.ErrConfiguration
	}
	scanCtx, cancel := context.WithTimeout(ctx, api.ObjectCapacityInventoryTimeout)
	defer cancel()
	for range api.ObjectVersionInventoryPagesPerSweep {
		if err = metrics.RecordObjectStorageProviderRequest(scanCtx, b.ID, time.Now().UTC()); err != nil {
			return j, err
		}
		page, e := provider.ListObjectVersions(scanCtx, b.PhysicalName, j.InventoryCursor, api.ObjectVersionInventoryPageSize)
		if e != nil {
			return j, e
		}
		records := make([]state.ObjectVersionInventoryRecord, 0, len(page.Items))
		for _, item := range page.Items {
			if !objectstorage.ValidKey(item.Key) || item.ProviderVersionID == "" || item.SizeBytes < 0 {
				return j, objectstorage.ErrInvalid
			}
			hash := sha256.Sum256([]byte(item.Key + "\x00" + item.ProviderVersionID))
			record := state.ObjectVersionInventoryRecord{Identity: hex.EncodeToString(hash[:]), Bytes: item.SizeBytes}
			switch {
			case item.DeleteMarker:
				record.Kind = state.InventoryVersionMarker
			case item.IsLatest != nil && *item.IsLatest:
				record.Kind = state.InventoryVersionCurrent
			case item.IsLatest != nil:
				record.Kind = state.InventoryVersionRetained
			}
			records = append(records, record)
		}
		finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), api.ObjectUploadSettlementTimeout)
		next, e := versions.StageObjectVersionInventoryPage(finishCtx, j.ID, j.Token, page.NextCursor, records)
		finishCancel()
		if e != nil {
			return j, e
		}
		j = next
		if j.State != "waiting" {
			return j, nil
		}
		if err = scanCtx.Err(); err != nil {
			return j, nil
		} // Progress committed; the next sweep resumes it.
		if j.ScannedPages%api.ObjectVersionInventoryPagesPerSweep == 0 {
			return j, nil
		}
		claimed, e := st.ClaimObjectCapacityReconciliation(scanCtx, j.ID, uuid.NewString())
		if errors.Is(e, state.ErrConflict) || errors.Is(e, state.ErrNotFound) {
			return j, nil
		}
		if e != nil {
			return j, e
		}
		j = claimed
		if j.State != "scanning" {
			return j, nil
		}
	}
	return j, nil
}

// Native inventories use the durable page journal, including periodic refreshes.
func (s *Service) queueNativeObjectInventory(ctx context.Context, accounting state.ObjectStorageAccountingStore, b state.ObjectBucket) (bool, error) {
	versions, ok := s.Host.Store().(state.ObjectVersionInventoryStore)
	if !ok {
		return false, nil
	}
	status, err := versions.ObjectVersionAccountingStatus(ctx, b.AccountID, b.ID)
	if err != nil {
		return false, err
	}
	if status.Scope != state.ObjectInventoryAllVersions && !status.VersionsObserved {
		return false, nil
	}
	capacity, ok := s.Host.Store().(state.ObjectCapacityStore)
	if !ok {
		return true, objectstorage.ErrConfiguration
	}
	// Advance the existing refresh cadence even when readiness later blocks the
	// job, so an unsafe legacy grant cannot create a new job every sweep.
	token := uuid.NewString()
	err = accounting.ClaimObjectInventory(ctx, b.ID, token)
	if errors.Is(err, state.ErrConflict) {
		return true, nil
	}
	if err != nil {
		return true, err
	}
	// The claim only advances the cadence; release it so deletions do not
	// wait for a listing that never runs (ADR-20261025115958).
	releaseObjectInventory(ctx, accounting, b.ID, token)
	_, err = capacity.RequestObjectCapacityReconciliation(ctx, b.AccountID, b.AppID, b.ID)
	if errors.Is(err, state.ErrConflict) {
		// A live multipart session, deletion or versioning change must end
		// first (ADR-533). Once per cadence, so a long wait is visible.
		s.Host.Logger().Info("object storage all-version refresh deferred", "bucket_id", b.ID, "backend_id", b.BackendID)
		return true, nil
	}
	return true, err
}
