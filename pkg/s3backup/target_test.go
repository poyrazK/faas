package s3backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestUploadCommitsOnlyAfterFullSourceVerification(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "verified"
		if fail {
			name = "rejected"
		}
		t.Run(name, func(t *testing.T) {
			var uploaded, committed, aborted atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if r.URL.Path != "/backups/object" || !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
					t.Errorf("unexpected S3 request: %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				switch {
				case r.Method == http.MethodPost && q.Has("uploads"):
					_, _ = io.WriteString(w, "<InitiateMultipartUploadResult><UploadId>test-id</UploadId></InitiateMultipartUploadResult>")
				case r.Method == http.MethodPut && q.Get("uploadId") == "test-id":
					part := uploaded.Add(1)
					want := preferredPartBytes
					if part == 2 {
						want = 1
					}
					n, err := io.Copy(io.Discard, r.Body)
					if n != want || err != nil || q.Get("partNumber") != fmt.Sprint(part) {
						t.Errorf("unexpected part %d: %d bytes (%v)", part, n, err)
					}
					w.Header().Set("ETag", fmt.Sprintf(`"part-%d"`, part))
				case r.Method == http.MethodPost && q.Get("uploadId") == "test-id":
					committed.Add(1)
					w.Header().Set("X-Amz-Version-Id", "multipart-version")
					if r.Header.Get("If-None-Match") != "*" || uploaded.Load() != 2 {
						t.Error("completion omitted the create-only guard or preceded the final part")
					}
					_, _ = io.WriteString(w, "<CompleteMultipartUploadResult><ETag>complete</ETag></CompleteMultipartUploadResult>")
				case r.Method == http.MethodDelete && q.Get("uploadId") == "test-id":
					aborted.Add(1)
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected upload action: %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer server.Close()
			target, err := NewTarget(server.URL, "test", "backups", "test-key", "test-secret", "")
			if err != nil {
				t.Fatal(err)
			}
			opts := target.client.Options()
			opts.HTTPClient = server.Client()
			target.client = s3.New(opts)
			sourceErr := errors.New("source lost the selected revision")
			data := strings.Repeat("x", int(preferredPartBytes)+1)
			version, err := target.UploadVersion(context.Background(), "object", t.TempDir(), int64(len(data)), func(dst io.Writer) error {
				if _, err := io.Copy(dst, strings.NewReader(data)); err != nil {
					return err
				}
				if fail {
					return sourceErr
				}
				return nil
			})
			if fail {
				if !errors.Is(err, sourceErr) || uploaded.Load() != 1 || committed.Load() != 0 || aborted.Load() != 1 {
					t.Fatalf("failed source left a committed object or an un-aborted upload: %v", err)
				}
			} else if err != nil || version != "multipart-version" || committed.Load() != 1 || aborted.Load() != 0 {
				t.Fatalf("verified source did not commit exactly once: %v", err)
			}
		})
	}
}

func TestOpenVersionRequiresTheRequestedVersion(t *testing.T) {
	const requested = "Q+/7=="
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("versionId"); got != requested {
			t.Errorf("read requested version %q, want %q", got, requested)
		}
		w.Header().Set("X-Amz-Version-Id", "current-version")
		_, _ = io.WriteString(w, "matching payload")
	}))
	defer server.Close()
	target, err := NewTarget(server.URL, "test", "backups", "test-key", "test-secret", "")
	if err != nil {
		t.Fatal(err)
	}
	opts := target.client.Options()
	opts.HTTPClient = server.Client()
	target.client = s3.New(opts)
	body, err := target.OpenVersion(context.Background(), "object", requested)
	if err == nil {
		_ = body.Close()
		t.Fatal("read accepted a response for a different version")
	}
}
