package main_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type backupLifecycleSourceSnapshot struct {
	files        map[string]string
	metadata     map[string]api.ObjectHTTPMetadata
	userMetadata map[string]map[string]string
	tags         map[string]map[string]string
}

// Each fixture generation is immutable while the CLI is taking its snapshot.
func serveBackupLifecycleSource(t *testing.T, bucket string, snapshot backupLifecycleSourceSnapshot) (*atomic.Value, string) {
	t.Helper()
	current := new(atomic.Value)
	current.Store(snapshot)
	base := "/v1/apps/demo/buckets/" + bucket
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		snapshot := current.Load().(backupLifecycleSourceSnapshot)
		key := r.URL.Query().Get("key")
		content, exists := snapshot.files[key]
		etag := bucketBackupTestETag([]byte(content))
		switch {
		case r.Method == http.MethodGet && r.URL.Path == base+"/objects" && r.URL.Query().Get("prefix") == "docs/":
			items := make([]api.BucketObject, 0, len(snapshot.files))
			for name, data := range snapshot.files {
				items = append(items, api.BucketObject{Key: name, SizeBytes: int64(len(data)), ETag: bucketBackupTestETag([]byte(data))})
			}
			slices.SortFunc(items, func(a, b api.BucketObject) int {
				return strings.Compare(a.Key, b.Key)
			})
			_ = json.NewEncoder(w).Encode(api.BucketObjectPage{Items: items})
		case r.Method == http.MethodGet && r.URL.Path == base+"/objects/checksum" && exists && r.Header.Get("If-Match") == etag:
			digest := sha256.Sum256([]byte(content))
			_ = json.NewEncoder(w).Encode(api.ObjectSyncChecksum{
				ETag: etag, SizeBytes: int64(len(content)), SHA256: base64.StdEncoding.EncodeToString(digest[:]),
			})
		case r.Method == http.MethodPost && r.URL.Path == base+"/objects/sync-head":
			var req api.ObjectSyncHeadBatchRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode backup metadata request: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			result := api.ObjectSyncHeadBatch{HTTPMetadataSupported: true, UserMetadataSupported: true, TagsSupported: true, EncodingAndLanguageSupported: true}
			for _, target := range req.Entries {
				row := api.ObjectSyncHeadResult{ObjectSyncHeadTarget: target, Status: api.ObjectSyncHeadMissing}
				if body, ok := snapshot.files[target.Key]; ok && target.VersionID == "" {
					size, metadata := int64(len(body)), snapshot.metadata[target.Key]
					row.Status, row.ETag, row.SizeBytes = api.ObjectSyncHeadObserved, bucketBackupTestETag([]byte(body)), &size
					row.HTTPMetadata = &metadata
					row.UserMetadata = maps.Clone(snapshot.userMetadata[target.Key])
					if row.UserMetadata == nil {
						row.UserMetadata = map[string]string{}
					}
					if r.URL.Query().Get("tag_scope") == string(api.ObjectSyncHeadVersionedTags) {
						row.Tags = map[string]string{}
						maps.Copy(row.Tags, snapshot.tags[target.Key])
					}
				}
				result.Entries = append(result.Entries, row)
			}
			_ = json.NewEncoder(w).Encode(result)
		case r.Method == http.MethodPost && r.URL.Path == base+"/signed-url":
			var req api.ObjectSignRequest
			err := json.NewDecoder(r.Body).Decode(&req)
			content, exists := snapshot.files[req.Key]
			etag := bucketBackupTestETag([]byte(content))
			if err != nil || !exists ||
				!(req.Method == http.MethodHead && req.IfMatch == "" || req.Method == http.MethodGet && req.IfMatch == etag) {
				t.Errorf("invalid source sign request for %q: %v", req.Key, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if req.Method == http.MethodGet && snapshot.metadata[req.Key].ContentEncoding == "gzip" && req.ChecksumMode != "" {
				t.Error("backup requested an identity-only checksum download for compressed data")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			headers := map[string]string{}
			if req.Method == http.MethodGet {
				headers["If-Match"] = etag
			}
			_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{
				Method: req.Method, URL: "http://" + r.Host + "/payload?key=" + url.QueryEscape(req.Key),
				Headers: headers, ExpiresAt: time.Now().Add(time.Minute),
			})
		case r.URL.Path == "/payload" && exists && r.Header.Get("Authorization") == "" &&
			(r.Method == http.MethodHead || r.Method == http.MethodGet && r.Header.Get("If-Match") == etag):
			w.Header().Set("ETag", etag)
			w.Header().Set("Content-Length", strconv.Itoa(len(content)))
			if encoding := snapshot.metadata[key].ContentEncoding; encoding != "" {
				w.Header().Set("Content-Encoding", encoding)
			}
			if r.Method == http.MethodHead {
				w.Header().Set("Content-Type", snapshot.metadata[key].ContentType)
				w.Header().Set("Cache-Control", "no-transform")
				w.Header().Set("Content-Disposition", "attachment")
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = io.WriteString(w, content)
		default:
			t.Errorf("unexpected source request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(source.Close)
	return current, source.URL
}
