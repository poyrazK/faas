package main_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func cleanupRehearsalBucket(t *testing.T, client *api.Client, bucket rehearsalBucket, prefix string, fixtures map[string]rehearsalObject, cleanupMultipart bool) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	clean := true
	if cleanupMultipart {
		if err := checkRehearsalMultipart(ctx, client, bucket, fixtures, true); err != nil {
			t.Error("could not clean the staging rehearsal multipart sessions")
			clean = false
		}
	}
	if cleanupMultipart && clean {
		if err := checkRehearsalMultipart(ctx, client, bucket, fixtures, false); err != nil {
			t.Error("staging rehearsal multipart sessions are still active")
			clean = false
		}
	}
	query := api.ObjectVersionListRequest{Prefix: prefix, Limit: 100}
	versions, err := client.ListObjectBucketVersions(ctx, bucket.app, bucket.id, query)
	if err != nil || versions.NextKeyMarker != "" || versions.NextVersionIDMarker != "" {
		t.Errorf("could not enumerate exact staging versions under %q", prefix)
		return "failed"
	}
	for _, version := range versions.Items {
		id, parseErr := uuid.Parse(version.VersionID)
		_, owned := fixtures[version.Key]
		if !owned || !strings.HasPrefix(version.Key, prefix) || parseErr != nil || id == uuid.Nil || id.String() != version.VersionID {
			t.Errorf("unexpected staging version under %q during cleanup", prefix)
			clean = false
			continue
		}
		if _, err := client.DeleteObjectBucketVersion(ctx, bucket.app, bucket.id, version.Key, version.VersionID); err != nil {
			t.Errorf("could not delete a rehearsal version of %q", version.Key)
			clean = false
		}
	}
	remaining, err := client.ListObjectBucketVersions(ctx, bucket.app, bucket.id, query)
	if err != nil || len(remaining.Items) != 0 || remaining.NextKeyMarker != "" || remaining.NextVersionIDMarker != "" {
		t.Errorf("staging namespace %q could not be verified empty after cleanup", prefix)
		clean = false
	}
	if !clean {
		return "failed"
	}
	return "verified"
}

func checkRehearsalMultipart(ctx context.Context, client *api.Client, bucket rehearsalBucket, fixtures map[string]rehearsalObject, abort bool) error {
	var cursor string
	seen := map[string]bool{}
	for {
		page, err := client.ListObjectMultipartUploads(ctx, bucket.app, bucket.id, 100, cursor)
		if err != nil {
			return err
		}
		for _, upload := range page.Items {
			if _, owned := fixtures[upload.Key]; owned && upload.State != "completed" && upload.State != "aborted" {
				if !abort {
					return errors.New("staging multipart upload is still open")
				}
				id, err := uuid.Parse(upload.ID)
				if err != nil || id == uuid.Nil || id.String() != upload.ID {
					return errors.New("staging multipart upload has an invalid identifier")
				}
				if err := client.AbortObjectMultipartUpload(ctx, bucket.app, bucket.id, upload.ID); err != nil {
					return err
				}
			}
		}
		next := page.NextCursor
		if next == "" {
			return nil
		}
		if seen[next] {
			return errors.New("staging multipart listing cursor repeated")
		}
		seen[next] = true
		cursor = next
	}
}

func TestBackupRehearsalCleanupUsesExactScope(t *testing.T) {
	const prefix = "gregale-backup-rehearsal/run/"
	const key = prefix + "c-multipart.bin"
	const bucketID = "8cdb502b-6728-46f0-9b7b-9d8640e43e80"
	const versionID = "ea464bd0-a898-4433-8606-a5e9a1c98aaf"
	const uploadID = "9f83c061-9e53-4413-8ef4-1c1f6fdb34ce"
	const bucketPath = "/v1/apps/staging/buckets/" + bucketID
	var versionPresent, uploadActive atomic.Bool
	versionPresent.Store(true)
	uploadActive.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == bucketPath+"/multipart-uploads":
			uploads := []api.ObjectMultipartUpload{{Key: "unrelated/object", State: "active", ID: versionID}}
			if uploadActive.Load() {
				uploads = append(uploads, api.ObjectMultipartUpload{Key: key, State: "active", ID: uploadID})
			}
			_ = json.NewEncoder(w).Encode(api.ObjectMultipartUploadList{Items: uploads})
		case r.Method == http.MethodDelete && r.URL.Path == bucketPath+"/multipart-uploads/"+uploadID:
			uploadActive.Store(false)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == bucketPath+"/objects/versions" && r.URL.Query().Get("prefix") == prefix:
			items := []api.ObjectVersion{}
			if versionPresent.Load() {
				items = append(items, api.ObjectVersion{Key: key, VersionID: versionID})
			}
			_ = json.NewEncoder(w).Encode(api.ObjectVersionList{Items: items})
		case r.Method == http.MethodDelete && r.URL.Path == bucketPath+"/objects/versions" && r.URL.Query().Get("key") == key && r.URL.Query().Get("version_id") == versionID:
			versionPresent.Store(false)
			_ = json.NewEncoder(w).Encode(api.ObjectVersionDeleteResult{VersionID: versionID})
		default:
			t.Errorf("unexpected cleanup operation: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	client := api.NewClient(server.URL, "fixture")
	bucket := rehearsalBucket{app: "staging", id: bucketID}
	if result := cleanupRehearsalBucket(t, client, bucket, prefix, map[string]rehearsalObject{key: {}}, true); result != "verified" || versionPresent.Load() || uploadActive.Load() {
		t.Fatalf("unexpected cleanup result %q", result)
	}
}
