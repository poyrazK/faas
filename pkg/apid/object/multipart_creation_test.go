package object

import (
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestControlMultipartPreservesHTTPMetadata(t *testing.T) {
	const cacheControl, disposition = "private, max-age=120", "attachment; filename=\"report.csv\""
	want := api.CreateObjectMultipartUploadRequest{
		Key: "reports/export.csv", SizeBytes: 20, ContentType: "text/csv",
		CacheControl: cacheControl, ContentDisposition: disposition,
		ContentEncoding: "gzip", ContentLanguage: "en-US",
		Metadata: map[string]string{"Owner": "platform", "empty": ""},
		Tags:     map[string]string{"Team": "archive", "empty": ""},
	}
	calls := make(chan api.ObjectHTTPMetadata, 1)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !r.URL.Query().Has("uploads") {
			t.Errorf("unexpected provider request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Header.Get("X-Amz-Meta-Owner") != "platform" || len(r.Header.Values("X-Amz-Meta-Empty")) != 1 ||
			r.Header.Get("X-Amz-Meta-Empty") != "" {
			t.Error("multipart initiation did not preserve the user metadata")
		}
		if tags, err := objectstorage.ParseObjectTags(r.Header.Get("X-Amz-Tagging")); err != nil || !maps.Equal(tags, want.Tags) {
			t.Errorf("multipart initiation sent different tags: %v (%v)", tags, err)
		}
		select {
		case calls <- api.ObjectHTTPMetadata{
			ContentType: r.Header.Get("Content-Type"), CacheControl: r.Header.Get("Cache-Control"),
			ContentDisposition: r.Header.Get("Content-Disposition"),
			ContentEncoding:    r.Header.Get("Content-Encoding"), ContentLanguage: r.Header.Get("Content-Language"),
		}:
		default:
			t.Error("multipart upload initiated more than once")
		}
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, "<InitiateMultipartUploadResult><Bucket>physical</Bucket><Key>reports/export.csv</Key><UploadId>example-upload</UploadId></InitiateMultipartUploadResult>")
	}))
	t.Cleanup(provider.Close)
	store, registry, bucket, _ := receiptRecoveryFixture(t, provider.URL)
	service := Service{Host: multipartRecoveryHost{receiptRecoveryHost{store: store, registry: registry}}}
	invalid := want
	invalid.ContentDisposition = "attachment\nunexpected"
	if _, _, err := service.createControlMultipart(t.Context(), bucket, store, invalid); !errors.Is(err, objectstorage.ErrInvalid) {
		t.Fatalf("invalid HTTP metadata was not rejected: %v", err)
	}
	for _, metadata := range []map[string]string{
		{"Owner": "one", "owner": "two"},
		{objectstorage.ReservedUploadReceiptMetadataKey: "receipt"},
	} {
		invalid = want
		invalid.Metadata = metadata
		if _, _, err := service.createControlMultipart(t.Context(), bucket, store, invalid); !errors.Is(err, objectstorage.ErrInvalid) {
			t.Fatalf("invalid user metadata was not rejected: %v", err)
		}
	}
	invalid = want
	invalid.Tags = map[string]string{"": "invalid"}
	if _, _, err := service.createControlMultipart(t.Context(), bucket, store, invalid); !errors.Is(err, objectstorage.ErrInvalid) {
		t.Fatalf("invalid tags were not rejected: %v", err)
	}
	upload, code, err := service.createControlMultipart(t.Context(), bucket, store, want)
	if err != nil || code != http.StatusCreated || upload.State != state.ObjectMultipartActive {
		t.Fatalf("create multipart upload: state %s, status %d (%v)", upload.State, code, err)
	}
	saved, err := store.GetObjectMultipartUpload(t.Context(), bucket.AccountID, bucket.AppID, bucket.ID, upload.ID)
	if err != nil {
		t.Fatal(err)
	}
	view := ViewMultipartUpload(saved)
	if view.ContentType != want.ContentType || view.CacheControl != cacheControl || view.ContentDisposition != disposition ||
		view.ContentEncoding != want.ContentEncoding || view.ContentLanguage != want.ContentLanguage ||
		!maps.Equal(view.Metadata, map[string]string{"owner": "platform", "empty": ""}) || !maps.Equal(view.Tags, want.Tags) {
		t.Fatalf("durable multipart metadata differs from the request: %+v", view)
	}
	select {
	case got := <-calls:
		if got != (api.ObjectHTTPMetadata{ContentType: want.ContentType, CacheControl: cacheControl, ContentDisposition: disposition,
			ContentEncoding: want.ContentEncoding, ContentLanguage: want.ContentLanguage}) {
			t.Fatalf("provider received different HTTP metadata: %+v", got)
		}
	default:
		t.Fatal("multipart initialization did not contact the provider")
	}
}
