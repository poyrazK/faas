package state

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var _ ObjectLifecycleHistoryStore = (*PgStore)(nil)
var _ ObjectLifecycleDeletionHistoryStore = (*PgStore)(nil)

func (s *PgStore) ListObjectLifecycleDeletions(ctx context.Context, b ObjectBucket, scan string, f ObjectLifecycleDeletionFilter) (api.ObjectLifecycleDeletionList, error) {
	cursorID := mustPgUUID(f.Cursor)
	if f.Limit < 1 || f.Limit > api.ObjectLifecycleHistoryPageMax || (f.Cursor != "" && !cursorID.Valid) {
		return api.ObjectLifecycleDeletionList{}, ErrConflict
	}
	rows, err := sqlc.New().ObjectLifecycleDeletionHistoryList(ctx, s.pool, sqlc.ObjectLifecycleDeletionHistoryListParams{
		AccountID: mustPgUUID(b.AccountID), AppID: mustPgUUID(b.AppID), BucketID: mustPgUUID(b.ID),
		ScanID: mustPgUUID(scan), CursorID: cursorID, KeyPrefix: f.Prefix, Outcome: f.Outcome, PageLimit: int32(f.Limit + 1),
	})
	if err != nil {
		return api.ObjectLifecycleDeletionList{}, mapErr(err)
	}
	page := api.ObjectLifecycleDeletionList{}
	if len(rows) > f.Limit {
		rows = rows[:f.Limit]
		page.NextCursor = pgUUIDString(rows[f.Limit-1].ID)
	}
	page.Items = make([]api.ObjectLifecycleDeletionEntry, 0, len(rows))
	for _, r := range rows {
		binding := ObjectLifecycleDeletionBinding{RuleID: r.RuleID, Kind: r.RuleKind}
		if r.ExpectedDeleteMarker != "" {
			marker := r.ExpectedDeleteMarker == "true"
			binding.ExpectedDeleteMarker = &marker
		}
		page.Items = append(page.Items, lifecycleDeletionEntry(ObjectDeletion{
			ObjectDeletion: api.ObjectDeletion{ID: pgUUIDString(r.ID), Key: r.ObjectKey, Selector: r.Selector,
				State: r.State, DeleteMarker: r.DeleteMarker, LastErrorCode: r.LastErrorCode, UpdatedAt: r.UpdatedAt.Time},
			Lifecycle: &binding, ProviderStatus: r.ProviderStatus, DeletionVerified: r.DeletionVerified,
			ProtectionDeferral: lifecycleProtectionDeferralFromSQL(r.ProtectionReason, r.ObservedAt, r.RetainUntil),
		}))
	}
	return page, nil
}

func (s *PgStore) ListObjectLifecycleScans(ctx context.Context, b ObjectBucket, limit int, cursor string) (api.ObjectLifecycleScanList, error) {
	cursorID := mustPgUUID(cursor)
	if limit < 1 || limit > api.ObjectLifecycleHistoryPageMax || (cursor != "" && !cursorID.Valid) {
		return api.ObjectLifecycleScanList{}, ErrConflict
	}
	rows, err := sqlc.New().ObjectLifecycleScanHistoryList(ctx, s.pool, sqlc.ObjectLifecycleScanHistoryListParams{
		AccountID: mustPgUUID(b.AccountID), AppID: mustPgUUID(b.AppID), BucketID: mustPgUUID(b.ID),
		CursorID: cursorID, PageLimit: int32(limit + 1),
	})
	if err != nil {
		return api.ObjectLifecycleScanList{}, mapErr(err)
	}
	page := api.ObjectLifecycleScanList{}
	if len(rows) > limit {
		rows = rows[:limit]
		page.NextCursor = pgUUIDString(rows[limit-1].ID)
	}
	page.Items = make([]api.ObjectLifecycleScanSummary, 0, len(rows))
	for _, row := range rows {
		scan := api.ObjectLifecycleScan{
			ID: pgUUIDString(row.ID), BucketID: pgUUIDString(row.BucketID), Revision: row.Revision,
			State: row.State, Phase: row.Phase, ScannedKeys: row.ScannedKeys, ScannedUploads: row.ScannedUploads,
			CreatedAt: row.CreatedAt.Time, UpdatedAt: row.UpdatedAt.Time,
		}
		if row.FinishedAt.Valid {
			scan.FinishedAt = &row.FinishedAt.Time
		}
		entry := api.ObjectLifecycleScanSummary{
			Scan: scan, PendingMultipartAborts: row.Pending, VerifiedMultipartAborts: row.Verified,
			ReleasedPartBytes: row.ReleasedPartBytes,
		}
		outcomes := api.ObjectLifecycleObjectOutcomes{
			PermanentDeletions: row.PermanentDeletions, DeleteMarkersCreated: row.DeleteMarkersCreated,
			ExpiredDeleteMarkersRemoved:     row.ExpiredDeleteMarkersRemoved,
			NoncurrentDeleteMarkersRemoved:  row.NoncurrentDeleteMarkersRemoved,
			CurrentExpirationsWithoutMarker: row.CurrentExpirationsWithoutMarker,
			UnclassifiedVersionRemovals:     row.UnclassifiedVersionRemovals,
			ExactVersionAbsencesVerified:    row.ExactVersionAbsencesVerified,
			Pending:                         row.PendingDeletions, DeferredByObjectLock: row.DeferredByObjectLock,
		}
		if outcomes != (api.ObjectLifecycleObjectOutcomes{}) {
			entry.ObjectOutcomes = &outcomes
		}
		page.Items = append(page.Items, entry)
	}
	return page, nil
}
