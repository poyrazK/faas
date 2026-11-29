package objectstorage

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s LifecyclePreviewService) previewMultipartUploads(ctx context.Context, b state.ObjectBucket, rules []api.ObjectLifecycleRule, now time.Time, result *api.ObjectLifecyclePreview) error {
	if s.Multipart == nil {
		return ErrUnsupported
	}
	rows, partial, err := s.Multipart.ListObjectLifecycleMultipartPreview(ctx, b, now)
	if err != nil {
		return err
	}
	checked := len(rows)
	if checked > int(api.ObjectLifecycleMultipartPageSize) {
		return ErrUnavailable
	}
	result.ScannedUploads = &checked
	result.Partial = result.Partial || partial
	for _, row := range rows {
		rule, err := api.ObjectLifecycleMultipartAbortRule(rules, row.Key, row.CreatedAt, now)
		if err != nil || row.ReservedPartBytes < 0 {
			return ErrUnavailable
		}
		if rule == "" {
			continue
		}
		status := "eligible"
		// Reservations stay in use until the session lease and pending part writes drain.
		if row.LeaseUntil.After(now) || row.PartsBusy {
			status = "busy"
		}
		result.MultipartUploads = append(result.MultipartUploads, api.ObjectLifecycleMultipartUploadPreview{
			UploadID: row.ID, Key: row.Key, CreatedAt: row.CreatedAt.UTC(),
			RuleID: rule, Status: status, ReservedPartBytes: row.ReservedPartBytes,
		})
	}
	return nil
}
