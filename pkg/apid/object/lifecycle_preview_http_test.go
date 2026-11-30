package object

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestLifecyclePreviewVersionHistoryHTTP(t *testing.T) {
	now := time.Now().UTC()
	replaced := now.AddDate(0, 0, -10).Truncate(time.Second)
	modified := now.AddDate(0, 0, -20).Truncate(time.Second)
	const privateVersion = "private-old-native-id"
	const privateMarker = "private-marker-native-id"
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		q := r.URL.Query()
		switch {
		case r.Method == http.MethodGet && q.Has("versioning"):
			_, _ = io.WriteString(w, "<VersioningConfiguration><Status>Suspended</Status></VersioningConfiguration>")
		case r.Method == http.MethodGet && q.Has("versions"):
			_, _ = fmt.Fprintf(w, `<ListVersionsResult><IsTruncated>false</IsTruncated>
<Version><Key>tmp/old.txt</Key><VersionId>null</VersionId><IsLatest>true</IsLatest><LastModified>%s</LastModified><ETag>"current"</ETag><Size>28</Size></Version>
<Version><Key>tmp/old.txt</Key><VersionId>%s</VersionId><IsLatest>false</IsLatest><LastModified>%s</LastModified><ETag>"older"</ETag><Size>17</Size></Version>
<DeleteMarker><Key>tmp/deleted.txt</Key><VersionId>%s</VersionId><IsLatest>true</IsLatest><LastModified>%s</LastModified></DeleteMarker>
</ListVersionsResult>`, replaced.Format(time.RFC3339), privateVersion, modified.Format(time.RFC3339), privateMarker, replaced.Format(time.RFC3339))
		case r.Method == http.MethodGet && q.Has("object-lock"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "<Error><Code>ObjectLockConfigurationNotFoundError</Code></Error>")
		default:
			t.Errorf("unexpected provider call %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer provider.Close()
	st := state.NewMemStore()
	svc, host, acct, app, bucket := newStorageControlFixture(t, st, provider.URL)
	host.registry.Accounting.MaxMonthlyRequests = 10
	ctx := authmw.WithPrincipal(t.Context(), acct, nil, nil)
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/lifecycle/preview", strings.NewReader(
		`{"rules":[{"id":"older","status":"Enabled","noncurrent_version_expiration":{"noncurrent_days":7}},{"id":"markers","status":"Enabled","expiration":{"expired_object_delete_marker":true}}]}`))
	r.SetPathValue("slug", app.Slug)
	r.SetPathValue("bucket", bucket.ID)
	w := httptest.NewRecorder()
	svc.PreviewObjectBucketLifecycle(w, r, acct)
	var report api.ObjectLifecyclePreview
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" ||
		json.Unmarshal(w.Body.Bytes(), &report) != nil ||
		report.ScannedVersions == nil || *report.ScannedVersions != 1 || len(report.OlderVersions) != 1 {
		t.Fatalf("older version preview: %d %s", w.Code, w.Body)
	}
	v := report.OlderVersions[0]
	if v.Key != "tmp/old.txt" || v.RuleID != "older" || v.Status != "eligible" || v.SizeBytes != 17 ||
		v.NoncurrentSince == nil || !v.NoncurrentSince.Equal(replaced) || strings.Contains(w.Body.String(), privateVersion) {
		t.Fatalf("older version preview: %s", w.Body)
	}
	if report.ScannedDeleteMarkers == nil || *report.ScannedDeleteMarkers != 1 || len(report.DeleteMarkers) != 1 {
		t.Fatalf("delete marker preview: %s", w.Body)
	}
	marker := report.DeleteMarkers[0]
	if marker.Key != "tmp/deleted.txt" || marker.RuleID != "markers" || marker.Status != "eligible" ||
		!marker.LastModified.Equal(replaced) || strings.Contains(w.Body.String(), privateMarker) {
		t.Fatalf("delete marker preview: %s", w.Body)
	}
	policy, err := st.GetObjectBucketLifecycle(t.Context(), acct.ID, app.ID, bucket.ID)
	if err != nil || policy.Revision != 0 || len(policy.Rules) != 0 {
		t.Fatalf("preview changed policy: %+v %v", policy, err)
	}
}

func TestLifecyclePreviewMultipartHTTP(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("abort-only preview contacted the provider: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer provider.Close()
	ctx := t.Context()
	st := state.NewMemStore()
	past := time.Now().UTC().AddDate(0, 0, -4)
	st.SetClockForTest(func() time.Time { return past })
	svc, _, acct, app, bucket := newStorageControlFixture(t, st, provider.URL)
	const privateNativeID = "private-native-upload"
	u, err := st.ReserveObjectMultipartUpload(ctx, state.ObjectMultipartUpload{
		ID: uuid.NewString(), AccountID: acct.ID, AppID: app.ID, BucketID: bucket.ID,
		Key: "tmp/upload.txt", ExpiresAt: past.Add(time.Hour),
	}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.ClaimObjectMultipartUpload(ctx, acct.ID, app.ID, bucket.ID, u.ID, "init", state.ObjectMultipartInitiating, nil, false); err != nil {
		t.Fatal(err)
	}
	if err = st.ActivateObjectMultipartUpload(ctx, u.ID, "init", privateNativeID); err != nil {
		t.Fatal(err)
	}
	before, err := st.GetObjectMultipartUpload(ctx, acct.ID, app.ID, bucket.ID, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(authmw.WithPrincipal(ctx, acct, nil, nil), http.MethodPost, "/lifecycle/preview", strings.NewReader(
		`{"rules":[{"id":"abort","status":"Enabled","filter":{"prefix":"tmp/"},"abort_incomplete_multipart_days":1}]}`))
	r.SetPathValue("slug", app.Slug)
	r.SetPathValue("bucket", bucket.ID)
	w := httptest.NewRecorder()
	svc.PreviewObjectBucketLifecycle(w, r, acct)
	var report api.ObjectLifecyclePreview
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" ||
		json.Unmarshal(w.Body.Bytes(), &report) != nil || report.ScannedUploads == nil ||
		*report.ScannedUploads != 1 || len(report.MultipartUploads) != 1 || report.Partial ||
		strings.Contains(w.Body.String(), privateNativeID) {
		t.Fatalf("multipart preview: %d %s", w.Code, w.Body)
	}
	row := report.MultipartUploads[0]
	if row.UploadID != u.ID || row.Key != u.Key || row.RuleID != "abort" || row.Status != "eligible" ||
		!row.CreatedAt.Equal(before.CreatedAt) || row.ReservedPartBytes != 0 {
		t.Fatalf("multipart preview row: %+v", row)
	}
	after, err := st.GetObjectMultipartUpload(ctx, acct.ID, app.ID, bucket.ID, u.ID)
	if err != nil || after.State != state.ObjectMultipartActive || !after.UpdatedAt.Equal(before.UpdatedAt) ||
		after.LifecycleAbort != before.LifecycleAbort || after.LeaseToken != before.LeaseToken {
		t.Fatalf("preview changed session: %+v %v", after, err)
	}
}
