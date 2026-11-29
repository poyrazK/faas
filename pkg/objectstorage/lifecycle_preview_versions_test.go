package objectstorage

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type olderPreviewFixture struct {
	lifecyclePreviewFixture
	pages       []ObjectVersionListPage
	reads       []ObjectVersionListRequest
	lockEnabled bool
	lockReads   int
	retention   map[string]api.ObjectVersionRetention
}

func (p *olderPreviewFixture) ListObjectVersionPage(_ context.Context, _ string, r ObjectVersionListRequest) (ObjectVersionListPage, error) {
	p.reads = append(p.reads, r)
	if r.KeyMarker == "" && r.Limit == api.ObjectLifecyclePreviewPageSize {
		return p.page, nil
	}
	if len(p.pages) == 0 {
		return ObjectVersionListPage{}, ErrUnavailable
	}
	next := p.pages[0]
	p.pages = p.pages[1:]
	return next, nil
}

func (p *olderPreviewFixture) GetBucketObjectLock(context.Context, string) (api.ObjectBucketObjectLockConfiguration, error) {
	p.lockReads++
	return api.ObjectBucketObjectLockConfiguration{Enabled: p.lockEnabled}, nil
}

func (*olderPreviewFixture) PutBucketObjectLock(context.Context, string, api.ObjectBucketObjectLockConfiguration) error {
	panic("preview wrote bucket protection")
}

func (*olderPreviewFixture) DeleteObjectVersion(context.Context, string, string, string) (VersionDeleteResult, error) {
	panic("preview deleted a version")
}

func (*olderPreviewFixture) GetObjectVersionLegalHold(_ context.Context, _, _, native string) (api.ObjectVersionLegalHold, error) {
	switch native {
	case "old-legal":
		return api.ObjectVersionLegalHold{Status: "ON"}, nil
	case "old-unknown":
		return api.ObjectVersionLegalHold{}, ErrUnavailable
	default:
		return api.ObjectVersionLegalHold{Status: "OFF"}, nil
	}
}

func (p *olderPreviewFixture) GetObjectVersionRetention(_ context.Context, _, _, native string) (api.ObjectVersionRetention, error) {
	return p.retention[native], nil
}

func (*olderPreviewFixture) PutObjectVersionLegalHold(context.Context, string, string, string, api.ObjectVersionLegalHold) error {
	panic("preview wrote a legal hold")
}

func (*olderPreviewFixture) PutObjectVersionRetention(context.Context, string, string, string, api.ObjectVersionRetention, bool) error {
	panic("preview wrote retention")
}

func olderPreviewEntry(key, native string, modified time.Time, latest bool) ListedObjectVersion {
	return ListedObjectVersion{Object: Object{Key: key, LastModified: modified, Size: 12}, ProviderVersionID: native, IsLatest: latest}
}

func olderPreviewService(p *olderPreviewFixture) (LifecyclePreviewService, state.ObjectBucketVersioning) {
	service := LifecyclePreviewService{Provider: p, ReadObjectLock: func(context.Context, state.ObjectBucket) (state.ObjectBucketObjectLock, error) {
		return state.ObjectBucketObjectLock{ObjectBucketObjectLock: api.ObjectBucketObjectLock{State: "ready", EnabledRequired: p.lockEnabled}}, nil
	}}
	p.native.Status = "Enabled"
	return service, state.ObjectBucketVersioning{ObjectBucketVersioning: api.ObjectBucketVersioning{State: "ready", DesiredStatus: "Enabled", ObservedStatus: "Enabled"}}
}

func TestLifecyclePreviewOlderVersionEligibility(t *testing.T) {
	now := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	p := &olderPreviewFixture{lockEnabled: true}
	s, recorded := olderPreviewService(p)
	days, keep := int32(3), int32(1)
	until := now.Add(time.Hour)
	p.retention = map[string]api.ObjectVersionRetention{
		"old-retention": {Mode: "GOVERNANCE", RetainUntilDate: &until},
		"old-event":     {Mode: "GOVERNANCE", EventHold: "ON", EventHoldDuration: &api.ObjectRetentionPeriod{Days: &days}},
	}
	want := []struct{ id, status, reason string }{
		{"eligible", "eligible", ""},
		{"event", "protected", "event_hold"},
		{"legal", "protected", "legal_hold"},
		{"retention", "protected", "retention"},
		{"unknown", "unverified", "protection_unavailable"},
	}
	for _, row := range want {
		key := "archive/" + row.id
		p.page.Items = append(p.page.Items,
			olderPreviewEntry(key, "latest", now.AddDate(0, 0, -6), true),
			olderPreviewEntry(key, "keep-newer", now.AddDate(0, 0, -7), false),
			olderPreviewEntry(key, "old-"+row.id, now.AddDate(0, 0, -12), false))
	}
	rule := api.ObjectLifecycleRule{ID: "expire-archive", Status: "Enabled", Filter: api.ObjectLifecycleFilter{Prefix: "archive/", Tags: map[string]string{"cleanup": "yes"}},
		NoncurrentVersionExpiration: &api.ObjectLifecycleNoncurrentExpiration{NoncurrentDays: days, NewerNoncurrentVersions: &keep}}
	report, err := s.Preview(t.Context(), state.ObjectBucket{PhysicalName: "private"}, recorded, []api.ObjectLifecycleRule{rule}, now)
	if err != nil || report.ScannedObjects != 0 || report.ScannedVersions == nil || *report.ScannedVersions != 10 ||
		len(report.OlderVersions) != len(want) || p.lockReads != 1 {
		t.Fatalf("report = %+v, %v; lock reads = %d", report, err, p.lockReads)
	}
	for i, row := range report.OlderVersions {
		expected := want[i]
		if row.Key != "archive/"+expected.id || row.Status != expected.status || row.Reason != expected.reason || row.SizeBytes != 12 ||
			row.RuleID != rule.ID || row.NoncurrentSince == nil || !row.NoncurrentSince.Equal(now.AddDate(0, 0, -7)) {
			t.Errorf("row %d: %+v", i, row)
		}
		if expected.reason == "retention" && (row.RetainUntil == nil || !row.RetainUntil.Equal(until)) {
			t.Errorf("retention deadline: %v", row.RetainUntil)
		}
	}
	if !slices.Equal(p.tagVersions, []string{"old-eligible", "old-event", "old-legal", "old-retention", "old-unknown"}) {
		t.Fatalf("exact version tag reads = %v", p.tagVersions)
	}
}

func TestLifecyclePreviewOlderVersionSplitHistory(t *testing.T) {
	now := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	key := "archive/report"
	latest := olderPreviewEntry(key, "current", now.AddDate(0, 0, -3), true)
	middle := olderPreviewEntry(key, "middle", now.AddDate(0, 0, -6), false)
	older := olderPreviewEntry(key, "old", now.AddDate(0, 0, -10), false)
	p := &olderPreviewFixture{}
	service, recorded := olderPreviewService(p)
	p.page = ObjectVersionListPage{Items: []ListedObjectVersion{latest, older}, NextKeyMarker: key, NextProviderVersionMarker: "old"}
	start := ObjectVersionListPage{Items: []ListedObjectVersion{latest, middle}, NextKeyMarker: key, NextProviderVersionMarker: "middle"}
	keep := int32(1)
	rules := []api.ObjectLifecycleRule{{ID: "older", Status: "Enabled",
		NoncurrentVersionExpiration: &api.ObjectLifecycleNoncurrentExpiration{NoncurrentDays: 2, NewerNoncurrentVersions: &keep}}}

	for _, complete := range []bool{true, false} {
		p.reads = nil
		p.pages = []ObjectVersionListPage{start}
		if complete {
			p.pages = append(p.pages, ObjectVersionListPage{Items: []ListedObjectVersion{older}})
		}
		report, err := service.Preview(t.Context(), state.ObjectBucket{PhysicalName: "private"}, recorded, rules, now)
		if err != nil || !report.Partial || len(report.OlderVersions) != 1 || len(p.reads) != 3 ||
			p.reads[1].Prefix != key || p.reads[2].KeyMarker != key || p.reads[2].ProviderVersionMarker != "middle" {
			t.Fatalf("report = %+v, %v, reads = %+v", report, err, p.reads)
		}
		row := report.OlderVersions[0]
		if complete && (row.Status != "eligible" || row.NoncurrentSince == nil || !row.NoncurrentSince.Equal(middle.LastModified)) ||
			!complete && (row.Status != "unverified" || row.Reason != "history_unavailable" || row.RuleID != "") {
			t.Errorf("complete=%t, row=%+v", complete, row)
		}
	}
}
