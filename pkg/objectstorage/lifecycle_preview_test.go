package objectstorage

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type lifecyclePreviewFixture struct {
	Provider
	native      BucketVersioning
	page        ObjectVersionListPage
	request     ObjectVersionListRequest
	tagVersions []string
}

func (p *lifecyclePreviewFixture) GetBucketVersioning(context.Context, string) (BucketVersioning, error) {
	return p.native, nil
}

func (p *lifecyclePreviewFixture) PutBucketVersioning(context.Context, string, string) error {
	panic("preview attempted to write versioning")
}

func (p *lifecyclePreviewFixture) ListObjectVersionPage(_ context.Context, _ string, r ObjectVersionListRequest) (ObjectVersionListPage, error) {
	p.request = r
	return p.page, nil
}

func (p *lifecyclePreviewFixture) GetObjectVersionTags(_ context.Context, _, key, native string) (ObjectTaggingResult, error) {
	p.tagVersions = append(p.tagVersions, native)
	tags := map[string]string{"cleanup": "yes"}
	if key == "tmp/keep" {
		tags["cleanup"] = "no"
	}
	return ObjectTaggingResult{ProviderVersionID: native, Tags: tags}, nil
}

func (p *lifecyclePreviewFixture) PutObjectVersionTags(context.Context, string, string, string, map[string]string) (ObjectTaggingResult, error) {
	panic("preview attempted to write tags")
}

func (p *lifecyclePreviewFixture) DeleteObjectVersionTags(context.Context, string, string, string) (ObjectTaggingResult, error) {
	panic("preview attempted to delete tags")
}

func TestLifecyclePreviewCurrentExpiration(t *testing.T) {
	now := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	object := func(key, version string, days int, latest, marker bool) ListedObjectVersion {
		return ListedObjectVersion{
			Object: Object{Key: key, LastModified: now.AddDate(0, 0, -days)}, ProviderVersionID: version, IsLatest: latest, DeleteMarker: marker,
		}
	}
	p := &lifecyclePreviewFixture{native: BucketVersioning{Status: "Enabled"}, page: ObjectVersionListPage{
		Items: []ListedObjectVersion{
			object("tmp/expire", "version-on-boundary", 2, true, false),
			object("tmp/expire", "older", 10, false, false),
			object("tmp/keep", "version-wrong-tag", 5, true, false),
			object("tmp/marker", "latest-marker", 10, true, true),
			object("tmp/too-new", "new", 1, true, false),
		},
		NextKeyMarker: "tmp/too-new", NextProviderVersionMarker: "new",
	}}
	days := int32(1)
	rules := []api.ObjectLifecycleRule{
		{ID: "ignored-disabled", Status: "Disabled", Expiration: &api.ObjectLifecycleExpiration{Days: &days}},
		{ID: "ignored-noncurrent", Status: "Disabled", NoncurrentVersionExpiration: &api.ObjectLifecycleNoncurrentExpiration{NoncurrentDays: 1}},
		{ID: "expire-tmp", Status: "Enabled", Filter: api.ObjectLifecycleFilter{Prefix: "tmp/", Tags: map[string]string{"cleanup": "yes"}}, Expiration: &api.ObjectLifecycleExpiration{Days: &days}},
	}
	recorded := state.ObjectBucketVersioning{ObjectBucketVersioning: api.ObjectBucketVersioning{State: "ready", DesiredStatus: "Enabled", ObservedStatus: "Enabled"}}
	recordedRequests := 0
	service := LifecyclePreviewService{Provider: p, BeforeRequest: func(context.Context) error {
		recordedRequests++
		return nil
	}}
	got, err := service.Preview(t.Context(), state.ObjectBucket{PhysicalName: "private-bucket"}, recorded, rules, now)
	want := []api.ObjectLifecyclePreviewMatch{{Key: "tmp/expire", RuleID: "expire-tmp", Action: "create_delete_marker"}}
	if err != nil || !got.EvaluatedAt.Equal(now) || !got.Partial || got.ScannedObjects != 3 ||
		got.ScannedVersions != nil || !reflect.DeepEqual(got.Matches, want) {
		t.Fatalf("preview = %+v, %v", got, err)
	}
	if p.request.Prefix != "tmp/" || p.request.Limit != api.ObjectLifecyclePreviewPageSize ||
		!reflect.DeepEqual(p.tagVersions, []string{"version-on-boundary", "version-wrong-tag"}) || recordedRequests != 4 {
		t.Fatalf("listing = %+v, tag versions = %v", p.request, p.tagVersions)
	}

	p.page.Items = append(p.page.Items, p.page.Items[0])
	if _, err := service.Preview(t.Context(), state.ObjectBucket{}, recorded, rules, now); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("duplicate latest entry: %v", err)
	}
}

func TestLifecyclePreviewVersioningEffect(t *testing.T) {
	for _, tt := range []struct {
		status, want string
		provider     Provider
	}{
		{"", "permanently_delete", nil},
		{"Enabled", "create_delete_marker", nil},
		{"Suspended", "create_null_delete_marker", nil},
		{"Enabled", "retain_noncurrent", &GCS{}},
		{"Suspended", "remove_current", &GCS{}},
	} {
		recorded := state.ObjectBucketVersioning{ObjectBucketVersioning: api.ObjectBucketVersioning{State: "ready", DesiredStatus: tt.status, ObservedStatus: tt.status}}
		got, err := lifecyclePreviewAction(tt.provider, recorded, BucketVersioning{Status: tt.status})
		if err != nil || got != tt.want {
			t.Errorf("status %q: got %q, %v; want %q", tt.status, got, err, tt.want)
		}
		recorded.State = "waiting"
		if _, err := lifecyclePreviewAction(tt.provider, recorded, BucketVersioning{Status: tt.status}); !errors.Is(err, state.ErrConflict) {
			t.Errorf("status %q while waiting: %v", tt.status, err)
		}
	}
}
