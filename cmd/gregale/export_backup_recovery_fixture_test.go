package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// BackupRecoveryCLIFixture exposes the recovery fixture over the Gregale API
// so the lifecycle test can use the normal CLI entry points and signed transfers.
type BackupRecoveryCLIFixture struct {
	URL    string
	client *backupRecoveryTestClient
}

func NewBackupRecoveryCLIFixture(t *testing.T, app, bucket, loseResponseFor string) *BackupRecoveryCLIFixture {
	t.Helper()
	client := newBackupRecoveryTestClient(t, bucket)
	client.loseResponseFor = loseResponseFor
	catalog := "/v1/apps/" + app + "/buckets"
	base := catalog + "/" + bucket
	receipts := base + "/write-receipts/"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer gregale-test-token" {
			t.Error("replacement API request did not use the fixture token")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var result any
		var err error
		switch {
		case r.Method == http.MethodGet && r.URL.Path == catalog:
			result, err = client.ListObjectBuckets(r.Context(), app)
		case r.Method == http.MethodGet && r.URL.Path == base+"/objects":
			result = client.listCLIObjects(r.URL.Query().Get("prefix"))
		case r.Method == http.MethodPost && r.URL.Path == base+"/objects/sync-head":
			var req api.ObjectSyncHeadBatchRequest
			if err = json.NewDecoder(r.Body).Decode(&req); err == nil {
				result, err = client.BatchBucketObjectSyncHeadWithTags(r.Context(), app, bucket, req, api.ObjectSyncHeadTagScope(r.URL.Query().Get("tag_scope")))
			}
		case r.Method == http.MethodPost && r.URL.Path == base+"/signed-url":
			var req api.ObjectSignRequest
			if err = json.NewDecoder(r.Body).Decode(&req); err == nil {
				result, err = client.SignBucketObject(r.Context(), app, bucket, req)
			}
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, receipts):
			result, err = client.GetObjectWriteReceipt(r.Context(), app, bucket, strings.TrimPrefix(r.URL.Path, receipts))
		default:
			t.Errorf("unexpected replacement API request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err != nil {
			t.Errorf("replacement API request %s %s: %v", r.Method, r.URL.Path, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	}))
	t.Cleanup(server.Close)
	return &BackupRecoveryCLIFixture{URL: server.URL, client: client}
}

func (c *backupRecoveryTestClient) listCLIObjects(prefix string) api.BucketObjectPage {
	c.mu.Lock()
	defer c.mu.Unlock()
	items := make([]api.BucketObject, 0, len(c.objects))
	for key, body := range c.objects {
		if strings.HasPrefix(key, prefix) {
			items = append(items, api.BucketObject{Key: key, SizeBytes: int64(len(body)), ETag: backupRecoveryTestETag(body)})
		}
	}
	slices.SortFunc(items, func(a, b api.BucketObject) int { return strings.Compare(a.Key, b.Key) })
	return api.BucketObjectPage{Items: items}
}

func (f *BackupRecoveryCLIFixture) PutCompetingObject(key, content string, tags map[string]string) {
	f.client.mu.Lock()
	defer f.client.mu.Unlock()
	f.client.objects[key] = []byte(content)
	f.client.tags[key] = tags
}

func (f *BackupRecoveryCLIFixture) Writes(key string) int {
	f.client.mu.Lock()
	defer f.client.mu.Unlock()
	return f.client.writes[key]
}
