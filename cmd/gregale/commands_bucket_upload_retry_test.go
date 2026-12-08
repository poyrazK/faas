package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
)

type bucketUploadRetryFixture struct {
	transferFixture
	probes int
}

func (c *bucketUploadRetryFixture) SignObjectMultipartPart(ctx context.Context, app, bucket, id string, part int, req api.ObjectMultipartPartSignRequest) (api.ObjectSignedRequest, error) {
	signed, err := c.transferFixture.SignObjectMultipartPart(ctx, app, bucket, id, part, req)
	signed.Headers = map[string]string{"X-Amz-Checksum-Sha256": req.ChecksumSHA256}
	return signed, err
}

func (c *bucketUploadRetryFixture) ListObjectMultipartParts(context.Context, string, string, string, int, int) (api.ObjectMultipartPartList, error) {
	c.probes++
	return api.ObjectMultipartPartList{Items: []api.ObjectMultipartPart{}}, nil
}

func TestBucketUploadRetriesOnlyConfirmedPreWriteThrottle(t *testing.T) {
	for _, tc := range []struct {
		name, retryAfter string
		throttled, lost  bool
		puts, probes     int
	}{
		{name: "generic 503", retryAfter: "1", puts: 1},
		{name: "retry ceiling", throttled: true, retryAfter: "0", puts: 3},
		{name: "delay exceeds retry window", throttled: true, retryAfter: "60", puts: 1},
		{name: "lost response without a stored part", lost: true, puts: 1, probes: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var puts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				puts.Add(1)
				if tc.lost {
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					_ = conn.Close()
					return
				}
				if tc.throttled {
					w.Header().Set(objectstorage.MultipartPartRetryHeader, objectstorage.MultipartPartRetryBeforeWrite)
				}
				w.Header().Set("Retry-After", tc.retryAfter)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			defer server.Close()
			path := filepath.Join(t.TempDir(), "part")
			if err := os.WriteFile(path, []byte("abc"), 0600); err != nil {
				t.Fatal(err)
			}
			file, err := openCustomerFile(path)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			client := &bucketUploadRetryFixture{transferFixture: transferFixture{url: server.URL}}
			session := api.ObjectMultipartUpload{ID: "session", PartCount: 1, ChecksumAlgorithm: "SHA256"}
			const fingerprint = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
			etag, err := transferBucketUploadPart(t.Context(), client, bucketTransferOptions{}, session, 1, file, 3, fingerprint)
			if err == nil || etag != "" || int(puts.Load()) != tc.puts || client.calls != tc.puts || client.probes != tc.probes {
				t.Fatal("upload did not preserve pending state or bounded attempts", etag, err, puts.Load(), client.calls, client.probes)
			}
		})
	}
}
