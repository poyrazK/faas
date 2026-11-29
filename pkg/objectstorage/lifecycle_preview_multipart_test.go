package objectstorage

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type multipartPreviewSource struct {
	rows    []state.ObjectLifecycleMultipartPreviewCandidate
	partial bool
	bucket  state.ObjectBucket
	asOf    time.Time
}

func (s *multipartPreviewSource) ListObjectLifecycleMultipartPreview(_ context.Context, b state.ObjectBucket, asOf time.Time) ([]state.ObjectLifecycleMultipartPreviewCandidate, bool, error) {
	s.bucket, s.asOf = b, asOf
	return s.rows, s.partial, nil
}

func TestLifecyclePreviewMultipartOnly(t *testing.T) {
	now := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	old := now.Add(-72 * time.Hour)
	b := state.ObjectBucket{ID: "owned-bucket", AppID: "owner-app", AccountID: "owner"}
	source := &multipartPreviewSource{partial: true, rows: []state.ObjectLifecycleMultipartPreviewCandidate{
		{ID: "00000000-0000-4000-8000-000000000001", Key: "tmp/ready", CreatedAt: old, LeaseUntil: now, ReservedPartBytes: 30},
		{ID: "00000000-0000-4000-8000-000000000002", Key: "tmp/busy", CreatedAt: old, LeaseUntil: now.Add(time.Minute), ReservedPartBytes: 10},
		{ID: "00000000-0000-4000-8000-000000000003", Key: "tmp/writing-part", CreatedAt: old, PartsBusy: true, ReservedPartBytes: 20},
		{ID: "00000000-0000-4000-8000-000000000004", Key: "tmp/new", CreatedAt: now.Add(-24 * time.Hour)},
		{ID: "00000000-0000-4000-8000-000000000005", Key: "outside", CreatedAt: old},
	}}
	day := int32(1)
	rules := []api.ObjectLifecycleRule{
		{ID: "disabled", Status: "Disabled", AbortIncompleteMultipartDays: &day},
		{ID: "expire-uploads", Status: "Enabled", Filter: api.ObjectLifecycleFilter{Prefix: "tmp/"}, AbortIncompleteMultipartDays: &day},
	}
	svc := LifecyclePreviewService{Multipart: source, BeforeRequest: func(context.Context) error {
		t.Fatal("abort-only preview attempted a provider request")
		return nil
	}}
	report, err := svc.Preview(t.Context(), b, state.ObjectBucketVersioning{}, rules, now)
	if err != nil || !report.Partial || report.ScannedUploads == nil || *report.ScannedUploads != 5 ||
		report.ScannedObjects != 0 || report.Matches == nil || len(report.Matches) != 0 || len(report.MultipartUploads) != 3 ||
		source.bucket.ID != b.ID || !source.asOf.Equal(now) {
		t.Fatalf("preview = %+v, %v", report, err)
	}
	for i, status := range []string{"eligible", "busy", "busy"} {
		got, expected := report.MultipartUploads[i], source.rows[i]
		if got.Key != expected.Key || got.UploadID != expected.ID || !got.CreatedAt.Equal(old) ||
			got.Status != status || got.RuleID != "expire-uploads" || got.ReservedPartBytes != expected.ReservedPartBytes {
			t.Errorf("row %d = %+v", i, got)
		}
	}
}

func TestLifecyclePreviewMixedKeepsUploadTruncationAndObjectPrefix(t *testing.T) {
	now := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	source := &multipartPreviewSource{partial: true}
	provider := &lifecyclePreviewFixture{}
	day := int32(1)
	rules := []api.ObjectLifecycleRule{
		{ID: "uploads", Status: "Enabled", Filter: api.ObjectLifecycleFilter{Prefix: "uploads/"}, AbortIncompleteMultipartDays: &day},
		{ID: "objects", Status: "Enabled", Filter: api.ObjectLifecycleFilter{Prefix: "objects/"}, Expiration: &api.ObjectLifecycleExpiration{Days: &day}},
	}
	s := LifecyclePreviewService{Provider: provider, Multipart: source}
	versioning := state.ObjectBucketVersioning{ObjectBucketVersioning: api.ObjectBucketVersioning{State: "ready"}}
	report, err := s.Preview(t.Context(), state.ObjectBucket{PhysicalName: "private"}, versioning, rules, now)
	if err != nil || !report.Partial || report.ScannedUploads == nil || *report.ScannedUploads != 0 || provider.request.Prefix != "objects/" {
		t.Fatalf("preview = %+v, %v; listing = %+v", report, err, provider.request)
	}
}
