package objectstorage

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func previewMarkerEntry(key, native string, modified time.Time) ListedObjectVersion {
	return ListedObjectVersion{Object: Object{Key: key, LastModified: modified}, ProviderVersionID: native, IsLatest: true, DeleteMarker: true}
}

func TestLifecyclePreviewDeleteMarkerRule(t *testing.T) {
	now := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	p := &olderPreviewFixture{lockEnabled: true}
	service, recorded := olderPreviewService(p)
	p.page.Items = []ListedObjectVersion{
		previewMarkerEntry("tmp/blocked", "marker", now.AddDate(0, 0, -4)),
		olderPreviewEntry("tmp/blocked", "data", now.AddDate(0, 0, -7), false),
		// This fixture would reject a per-version hold read for old-unknown.
		previewMarkerEntry("tmp/sole", "old-unknown", now.AddDate(0, 0, -4)),
		previewMarkerEntry("tmp/young", "new-marker", now.AddDate(0, 0, -1)),
	}
	day := int32(1)
	rules := []api.ObjectLifecycleRule{
		{ID: "tagged", Status: "Enabled", Filter: api.ObjectLifecycleFilter{Prefix: "tmp/", Tags: map[string]string{"cleanup": "yes"}},
			Expiration: &api.ObjectLifecycleExpiration{Days: &day}},
		{ID: "aged", Status: "Enabled", Filter: api.ObjectLifecycleFilter{Prefix: "tmp/"},
			Expiration: &api.ObjectLifecycleExpiration{Days: &day}},
	}
	report, err := service.Preview(t.Context(), state.ObjectBucket{PhysicalName: "private"}, recorded, rules, now)
	if err != nil || report.ScannedDeleteMarkers == nil || *report.ScannedDeleteMarkers != 3 || report.Partial ||
		len(report.DeleteMarkers) != 2 || p.lockReads != 1 || len(p.tagVersions) != 0 {
		t.Fatalf("report = %+v, %v; protection reads = %d; tag reads = %v", report, err, p.lockReads, p.tagVersions)
	}
	for i, want := range []struct{ key, status string }{{"tmp/blocked", "older_versions_remain"}, {"tmp/sole", "eligible"}} {
		row := report.DeleteMarkers[i]
		if row.Key != want.key || row.RuleID != "aged" || row.Status != want.status || row.Reason != "" ||
			!row.LastModified.Equal(now.AddDate(0, 0, -4)) {
			t.Errorf("row %d = %+v", i, row)
		}
	}
}

func TestLifecyclePreviewDeleteMarkerSplitHistory(t *testing.T) {
	now := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	key := "tmp/boundary"
	marker := previewMarkerEntry(key, "marker", now.AddDate(0, 0, -2))
	older := olderPreviewEntry(key, "held-data", now.AddDate(0, 0, -10), false)
	expire := true
	rules := []api.ObjectLifecycleRule{{ID: "markers", Status: "Enabled", Filter: api.ObjectLifecycleFilter{Prefix: "tmp/"},
		Expiration: &api.ObjectLifecycleExpiration{ExpiredObjectDeleteMarker: &expire}}}
	part := ObjectVersionListPage{Items: []ListedObjectVersion{marker}, NextKeyMarker: key, NextProviderVersionMarker: "marker"}
	for _, tc := range []struct {
		name, status, reason string
		pages                []ObjectVersionListPage
		continued            bool
	}{
		{"sole", "eligible", "", []ObjectVersionListPage{{Items: []ListedObjectVersion{marker}}}, false},
		{"older on next page", "older_versions_remain", "", []ObjectVersionListPage{part, {Items: []ListedObjectVersion{older}}}, true},
		{"failed continuation", "unverified", "history_unavailable", []ObjectVersionListPage{part}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &olderPreviewFixture{pages: tc.pages}
			p.page = part
			service, versioning := olderPreviewService(p)
			got, err := service.Preview(t.Context(), state.ObjectBucket{PhysicalName: "private"}, versioning, rules, now)
			if err != nil || !got.Partial || got.ScannedObjects != 0 || got.ScannedDeleteMarkers == nil ||
				*got.ScannedDeleteMarkers != 1 || len(got.DeleteMarkers) != 1 {
				t.Fatalf("preview = %+v, %v", got, err)
			}
			row := got.DeleteMarkers[0]
			if row.Status != tc.status || row.Reason != tc.reason || row.RuleID != "markers" {
				t.Errorf("row = %+v", row)
			}
			wantReads := 2
			if tc.continued {
				wantReads++
			}
			if len(p.reads) != wantReads || p.reads[1].Prefix != key ||
				tc.continued && (p.reads[2].KeyMarker != key || p.reads[2].ProviderVersionMarker != "marker") {
				t.Errorf("history requests = %+v", p.reads)
			}
		})
	}
}
