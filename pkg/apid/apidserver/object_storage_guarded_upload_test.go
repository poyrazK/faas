package apidserver

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
)

type guardedUploadProvider struct {
	*fakeObjectProvider
	destinationETag string
}

func (p *guardedUploadProvider) CompleteConditionalMultipartUpload(ctx context.Context, b string, r objectstorage.MultipartCompleteRequest, c api.ObjectWriteConditions) error {
	p.multipartConditions = append(p.multipartConditions, c)
	if c.IfMatch != "" && c.IfMatch != p.destinationETag || c.IfNoneMatch == "*" && p.destinationETag != "" {
		return objectstorage.ErrPreconditionFailed
	}
	p.destinationETag = `"completed"`
	return p.CompleteMultipartUpload(ctx, b, r)
}

func TestObjectMultipartGuardPreservesConcurrentWrite(t *testing.T) {
	for _, tc := range []struct {
		name, observed, newer string
	}{
		{"create collision", "", `"created-by-other-writer"`},
		{"stale replacement", `"observed"`, `"updated-by-other-writer"`},
		{"unchanged replacement", `"observed"`, `"observed"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := setup(t, api.PlanHobby)
			setS3Flag(t, e, true)
			createApp(t, e, "guarded-multipart")
			p := &guardedUploadProvider{fakeObjectProvider: &fakeObjectProvider{}, destinationETag: tc.observed}
			e.s.WithObjectStorage(objectRegistry(t, p, &fakeObjectProvider{}, "external"))
			catalog := "/v1/apps/guarded-multipart/buckets"
			b := bucketResponse(t, e.do(t, "POST", catalog, map[string]any{"name": "assets"}, nil), 201)
			qualifyObjectAccounting(t, e, b.ID)
			base := catalog + "/" + b.ID + "/multipart-uploads"
			request := api.CreateObjectMultipartUploadRequest{Key: "video.mp4", SizeBytes: 7, IfMatch: tc.observed}
			if tc.observed == "" {
				request.IfNoneMatch = "*"
			}
			if rejected := e.do(t, "POST", base, request, nil); rejected.Code != http.StatusNotImplemented {
				t.Fatal(rejected.Code, rejected.Body.String())
			}
			e.s.WithObjectStorage(objectRegistryConfigured(t, p, &fakeObjectProvider{}, "external", true, true))
			var listing api.ObjectBucketList
			listed := e.do(t, "GET", catalog, nil, nil)
			if listed.Code != 200 || json.Unmarshal(listed.Body.Bytes(), &listing) != nil || len(listing.Items) != 1 || !listing.Items[0].ConditionalMultipart {
				t.Fatal(listed.Code, listed.Body.String())
			}
			created := e.do(t, "POST", base, request, nil)
			var session api.ObjectMultipartUpload
			if created.Code != 201 || json.Unmarshal(created.Body.Bytes(), &session) != nil || session.IfMatch != request.IfMatch || session.IfNoneMatch != request.IfNoneMatch {
				t.Fatal(created.Code, created.Body.String())
			}
			withoutCondition := request
			withoutCondition.IfMatch, withoutCondition.IfNoneMatch = "", ""
			if changed := e.do(t, "POST", base, withoutCondition, nil); changed.Code != 409 {
				t.Fatal(changed.Code, changed.Body.String())
			}

			// Another writer commits after the dashboard observes and confirms the old object.
			p.destinationETag = tc.newer
			// Withdrawing enrollment prevents new starts and preserves the original guard on this upload.
			e.s.WithObjectStorage(objectRegistry(t, p, &fakeObjectProvider{}, "external"))
			complete := api.CompleteObjectMultipartUploadRequest{Parts: []api.ObjectMultipartCompletedPart{{PartNumber: 1, ETag: `"part"`}}}
			path := base + "/" + session.ID + "/complete"
			status, destination := 412, tc.newer
			if tc.newer == tc.observed {
				status, destination = 200, `"completed"`
			}
			for range 2 {
				if result := e.do(t, "POST", path, complete, nil); result.Code != status {
					t.Fatal(result.Code, result.Body.String())
				}
			}
			if p.destinationETag != destination || len(p.multipartConditions) != 1 || p.multipartConditions[0] != (api.ObjectWriteConditions{IfMatch: request.IfMatch, IfNoneMatch: request.IfNoneMatch}) {
				t.Fatal("guarded completion or replay changed the destination", p.destinationETag, p.multipartConditions)
			}
		})
	}
}
