package s3backup

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestOpenNullVersionRange(t *testing.T) {
	for _, tc := range []struct {
		name, version, etag, contentRange string
		status                            int
	}{
		{"matching", "null", `"old"`, "bytes 4-7/8", http.StatusPartialContent},
		{"wrong version", "new", `"old"`, "bytes 4-7/8", http.StatusPartialContent},
		{"wrong ETag", "null", `"new"`, "bytes 4-7/8", http.StatusPartialContent},
		{"wrong range", "null", `"old"`, "bytes 0-3/8", http.StatusPartialContent},
		{"precondition failed", "", "", "", http.StatusPreconditionFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("versionId") != "null" || r.Header.Get("Range") != "bytes=4-" ||
					r.Header.Get("If-Match") != `"old"` {
					t.Errorf("request omitted the exact version, range, or ETag")
				}
				w.Header().Set("X-Amz-Version-Id", tc.version)
				w.Header().Set("ETag", tc.etag)
				w.Header().Set("Content-Range", tc.contentRange)
				if tc.status == http.StatusPreconditionFailed {
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, "<Error><Code>PreconditionFailed</Code></Error>")
					return
				}
				w.Header().Set("Content-Length", "4")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, "tail")
			}))
			t.Cleanup(server.Close)
			target, err := NewTarget(server.URL, "test", "backups", "test-key", "test-secret", "")
			if err != nil {
				t.Fatal(err)
			}
			opts := target.client.Options()
			opts.HTTPClient = server.Client()
			target.client = s3.New(opts)

			body, etag, err := target.OpenNullVersionRange(t.Context(), "object", `"old"`, 4, 8)
			if body != nil {
				defer func() { _ = body.Close() }()
			}
			if tc.name == "matching" {
				if err != nil || etag != `"old"` {
					t.Fatalf("matching response rejected: %q %v", etag, err)
				}
				raw, readErr := io.ReadAll(body)
				if readErr != nil || string(raw) != "tail" {
					t.Fatalf("wrong response bytes %q: %v", raw, readErr)
				}
				return
			}
			if err == nil || tc.status == http.StatusPreconditionFailed && !errors.Is(err, ErrPrecondition) {
				t.Fatalf("unexpected error for rejected response: %v", err)
			}
		})
	}
}
