package state

import (
	"cmp"
	"context"
	"math/big"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

var _ ObjectLifecycleHistoryStore = (*MemStore)(nil)
var _ ObjectLifecycleDeletionHistoryStore = (*MemStore)(nil)

func (m *MemStore) ListObjectLifecycleDeletions(ctx context.Context, b ObjectBucket, scan string, f ObjectLifecycleDeletionFilter) (api.ObjectLifecycleDeletionList, error) {
	if f.Limit < 1 || f.Limit > api.ObjectLifecycleHistoryPageMax {
		return api.ObjectLifecycleDeletionList{}, ErrConflict
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return api.ObjectLifecycleDeletionList{}, err
	}
	page := api.ObjectLifecycleDeletionList{Items: []api.ObjectLifecycleDeletionEntry{}}
	belongs := func(d ObjectDeletion) bool {
		return d.Lifecycle != nil && d.Lifecycle.ScanID == scan && d.BucketID == b.ID &&
			d.AccountID == b.AccountID && d.AppID == b.AppID
	}
	anchor := m.objectDeletions[f.Cursor]
	if f.Cursor != "" && !belongs(anchor) {
		return page, nil
	}
	for _, d := range m.objectDeletions {
		if !belongs(d) || !strings.HasPrefix(d.Key, f.Prefix) ||
			(f.Outcome != "" && lifecycleDeletionOutcome(d) != f.Outcome) ||
			(f.Cursor != "" && cmp.Or(cmp.Compare(d.Key, anchor.Key), cmp.Compare(d.ID, anchor.ID)) <= 0) {
			continue
		}
		page.Items = append(page.Items, lifecycleDeletionEntry(d))
	}
	slices.SortFunc(page.Items, func(a, b api.ObjectLifecycleDeletionEntry) int {
		return cmp.Or(cmp.Compare(a.Key, b.Key), cmp.Compare(a.ID, b.ID))
	})
	if len(page.Items) > f.Limit {
		page.Items = page.Items[:f.Limit]
		page.NextCursor = page.Items[f.Limit-1].ID
	}
	return page, nil
}

func compareLifecycleScans(a, b api.ObjectLifecycleScan) int {
	return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), cmp.Compare(b.ID, a.ID))
}

func (m *MemStore) ListObjectLifecycleScans(ctx context.Context, b ObjectBucket, limit int, cursor string) (api.ObjectLifecycleScanList, error) {
	if limit < 1 || limit > api.ObjectLifecycleHistoryPageMax {
		return api.ObjectLifecycleScanList{}, ErrConflict
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return api.ObjectLifecycleScanList{}, err
	}
	page := api.ObjectLifecycleScanList{Items: []api.ObjectLifecycleScanSummary{}}
	anchor := m.objectLifecycleScans[cursor]
	if cursor != "" && (anchor.ID == "" || anchor.BucketID != b.ID || anchor.AccountID != b.AccountID || anchor.AppID != b.AppID) {
		return page, nil
	}
	var scans []api.ObjectLifecycleScan
	for _, j := range m.objectLifecycleScans {
		if j.BucketID == b.ID && j.AccountID == b.AccountID && j.AppID == b.AppID &&
			(cursor == "" || compareLifecycleScans(j.ObjectLifecycleScan, anchor.ObjectLifecycleScan) > 0) {
			scans = append(scans, j.ObjectLifecycleScan)
		}
	}
	slices.SortFunc(scans, compareLifecycleScans)
	if len(scans) > limit {
		scans = scans[:limit]
		page.NextCursor = scans[limit-1].ID
	}
	if len(scans) == 0 {
		return page, nil
	}
	page.Items = make([]api.ObjectLifecycleScanSummary, len(scans))
	positions := make(map[string]int, len(scans))
	totals := make([]big.Int, len(scans))
	unknown := make([]bool, len(scans))
	for i, scan := range scans {
		if scan.FinishedAt != nil {
			finished := *scan.FinishedAt
			scan.FinishedAt = &finished
		}
		page.Items[i].Scan = scan
		positions[scan.ID] = i
	}
	for _, u := range m.objectMultipartUploads {
		i, ok := positions[u.LifecycleAbort.ScanID]
		if !ok {
			continue
		}
		switch u.State {
		case ObjectMultipartAborting:
			page.Items[i].PendingMultipartAborts++
		case ObjectMultipartAborted:
			page.Items[i].VerifiedMultipartAborts++
			if u.lifecycleReleasedPartBytes == nil {
				unknown[i] = true
			} else {
				var bytes big.Int
				totals[i].Add(&totals[i], bytes.SetInt64(*u.lifecycleReleasedPartBytes))
			}
		}
	}
	objectOutcomes := make([]api.ObjectLifecycleObjectOutcomes, len(scans))
	for _, deletion := range m.objectDeletions {
		if deletion.Lifecycle == nil || deletion.BucketID != b.ID {
			continue
		}
		if i, ok := positions[deletion.Lifecycle.ScanID]; ok {
			countLifecycleDeletion(&objectOutcomes[i], deletion)
		}
	}
	for i := range page.Items {
		if !unknown[i] {
			page.Items[i].ReleasedPartBytes = totals[i].String()
		}
		if objectOutcomes[i] != (api.ObjectLifecycleObjectOutcomes{}) {
			page.Items[i].ObjectOutcomes = &objectOutcomes[i]
		}
	}
	return page, nil
}

func countLifecycleDeletion(out *api.ObjectLifecycleObjectOutcomes, d ObjectDeletion) {
	if deletionActive(d) {
		out.Pending++
		return
	}
	if d.State == "failed" && d.LastErrorCode == "object_protected" {
		out.DeferredByObjectLock++
		return
	}
	if d.State != "completed" {
		return
	}
	if d.DeletionVerified {
		out.ExactVersionAbsencesVerified++
	}
	switch lifecycleDeletionEffect(d) {
	case "remove_expired_delete_marker":
		out.ExpiredDeleteMarkersRemoved++
	case "remove_noncurrent_delete_marker":
		out.NoncurrentDeleteMarkersRemoved++
	case "remove_version_unknown_type":
		out.UnclassifiedVersionRemovals++
	case "create_delete_marker":
		out.DeleteMarkersCreated++
	case "expire_current_without_marker":
		out.CurrentExpirationsWithoutMarker++
	case "permanent_delete":
		out.PermanentDeletions++
	}
}
