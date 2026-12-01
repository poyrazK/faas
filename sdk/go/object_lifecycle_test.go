package faas_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gregale-dev/gregale-go/preview"

	faas "github.com/gregale-dev/gregale-go"
)

func TestPublicLifecycleClient(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.EscapedPath())
		if r.Header.Get("Authorization") != "Bearer token" {
			t.Error("missing authentication")
		}
		if r.Method == http.MethodPut {
			var in preview.ObjectBucketLifecycleRequest
			if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.Rules) != 1 || in.Rules[0].Expiration == nil || in.Rules[0].Expiration.ExpiredObjectDeleteMarker == nil || *in.Rules[0].Expiration.ExpiredObjectDeleteMarker {
				t.Error(in)
			}
		}
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusAccepted)
		}
		if r.Method == http.MethodGet && r.URL.EscapedPath() == "/v1/apps/demo%2Fx/buckets/bucket%2Fx/lifecycle/scans" {
			if r.URL.Query().Get("limit") != "1" || r.URL.Query().Get("cursor") != "older" {
				t.Errorf("unexpected history query: %s", r.URL.RawQuery)
			}
			_, _ = fmt.Fprint(w, `{"items":[{"scan":{"id":"scan","state":"completed"},"pending_multipart_aborts":1,"verified_multipart_aborts":2,"released_part_bytes":"9007199254740993","object_outcomes":{"permanent_deletions":3,"unclassified_version_removals":2,"exact_version_absences_verified":1,"deferred_by_object_lock":2}},{"scan":{"id":"older"},"pending_multipart_aborts":0,"verified_multipart_aborts":0}],"next_cursor":"next"}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"id":"scan","bucket_id":"bucket","revision":2,"rules":[],"phase":"multipart","state":"completed","scanned_uploads":3}`)
	}))
	defer srv.Close()
	c, err := faas.NewClient(srv.URL, "token")
	if err != nil {
		t.Fatal(err)
	}
	marker := false
	ctx := context.Background()
	in := preview.ObjectBucketLifecycleRequest{Rules: []preview.ObjectLifecycleRule{{Status: "Enabled", Filter: preview.ObjectLifecycleFilter{}, Expiration: &preview.ObjectLifecycleExpiration{ExpiredObjectDeleteMarker: &marker}}}}
	if p, e := c.PutObjectBucketLifecycle(ctx, "demo/x", "bucket/x", in); e != nil || p.Revision != 2 {
		t.Fatal(p, e)
	}
	if _, err = c.GetObjectBucketLifecycle(ctx, "demo/x", "bucket/x"); err != nil {
		t.Fatal(err)
	}
	if _, err = c.DeleteObjectBucketLifecycle(ctx, "demo/x", "bucket/x"); err != nil {
		t.Fatal(err)
	}
	if j, e := c.CreateObjectLifecycleScan(ctx, "demo/x", "bucket/x"); e != nil || j.ScannedUploads != 3 {
		t.Fatal(j, e)
	}
	if j, e := c.GetObjectLifecycleScan(ctx, "demo/x", "bucket/x", "scan/x"); e != nil || j.Phase != "multipart" {
		t.Fatal(j, e)
	}
	var page preview.ObjectLifecycleScanList
	page, err = preview.Wrap(c).ListObjectLifecycleScans(ctx, "demo/x", "bucket/x", 1, "older")
	if err != nil || page.NextCursor != "next" || len(page.Items) != 2 || page.Items[0].ReleasedPartBytes != "9007199254740993" {
		t.Fatal(page, err)
	}
	wantOutcomes := preview.ObjectLifecycleObjectOutcomes{PermanentDeletions: 3, UnclassifiedVersionRemovals: 2, ExactVersionAbsencesVerified: 1, DeferredByObjectLock: 2}
	if page.Items[0].ObjectOutcomes == nil || *page.Items[0].ObjectOutcomes != wantOutcomes || page.Items[1].ObjectOutcomes != nil {
		t.Fatalf("unexpected object outcomes: %+v", page.Items)
	}
	want := []string{"PUT /v1/apps/demo%2Fx/buckets/bucket%2Fx/lifecycle", "GET /v1/apps/demo%2Fx/buckets/bucket%2Fx/lifecycle", "DELETE /v1/apps/demo%2Fx/buckets/bucket%2Fx/lifecycle", "POST /v1/apps/demo%2Fx/buckets/bucket%2Fx/lifecycle/scans", "GET /v1/apps/demo%2Fx/buckets/bucket%2Fx/lifecycle/scans/scan%2Fx", "GET /v1/apps/demo%2Fx/buckets/bucket%2Fx/lifecycle/scans"}
	if len(calls) != len(want) {
		t.Fatal(calls)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatal(calls)
		}
	}
}
