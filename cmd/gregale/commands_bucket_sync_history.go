package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
)

const bucketSyncMaxVersionPages = 100

type bucketSyncVersionLister interface {
	ListObjectBucketVersions(context.Context, string, string, api.ObjectVersionListRequest) (api.ObjectVersionList, error)
}

type bucketSyncVersionPosition struct {
	key, version string
}

type bucketSyncHistoricalVersion struct {
	object    api.ObjectVersion
	ambiguous bool
}

func listBucketSyncHistory(ctx context.Context, c bucketSyncVersionLister, plan *bucketSyncPlan) error {
	request := api.ObjectVersionListRequest{Prefix: plan.Prefix, Limit: api.MaxObjectS3ListItems}
	seenVersions := make(map[bucketSyncVersionPosition]bool)
	seenCursors := make(map[bucketSyncVersionPosition]bool)
	selected := make(map[string]bucketSyncHistoricalVersion)
	for range bucketSyncMaxVersionPages {
		page, err := c.ListObjectBucketVersions(ctx, plan.App, plan.Bucket, request)
		if err != nil {
			return fmt.Errorf("list retained object versions: %w", err)
		}
		if len(page.Items) > int(request.Limit) || len(page.CommonPrefixes) != 0 {
			return errors.New("version listing returned an invalid page")
		}
		lastKey := request.KeyMarker
		for _, object := range page.Items {
			if !objectstorage.ValidKey(object.Key) || !strings.HasPrefix(object.Key, request.Prefix) ||
				object.Key < request.KeyMarker || !validBucketSyncHistoryID(object.VersionID) ||
				object.LastModified.IsZero() || object.SizeBytes < 0 || object.DeleteMarker && (object.SizeBytes != 0 || object.ETag != "") {
				return errors.New("version listing returned invalid revision metadata")
			}
			identity := bucketSyncVersionPosition{object.Key, object.VersionID}
			if seenVersions[identity] {
				return fmt.Errorf("version listing returned a duplicate revision for %q", object.Key)
			}
			seenVersions[identity] = true
			lastKey = max(lastKey, object.Key)
			if object.LastModified.After(plan.AsOf) {
				continue
			}
			prior, found := selected[object.Key]
			switch {
			case !found || object.LastModified.After(prior.object.LastModified):
				selected[object.Key] = bucketSyncHistoricalVersion{object: object}
			case object.LastModified.Equal(prior.object.LastModified):
				prior.ambiguous = true
				selected[object.Key] = prior
			}
		}
		next := bucketSyncVersionPosition{page.NextKeyMarker, page.NextVersionIDMarker}
		if next == (bucketSyncVersionPosition{}) {
			return addBucketSyncHistoricalVersions(plan, selected)
		}
		if len(page.Items) == 0 || !objectstorage.ValidKey(next.key) || !strings.HasPrefix(next.key, request.Prefix) ||
			next.key < lastKey || next.version != "" && !validBucketSyncHistoryID(next.version) || seenCursors[next] {
			return errors.New("version listing returned an invalid continuation")
		}
		seenCursors[next] = true
		request.KeyMarker, request.VersionIDMarker = next.key, next.version
	}
	return fmt.Errorf("version listing exceeded %d pages", bucketSyncMaxVersionPages)
}

func validBucketSyncHistoryID(id string) bool {
	return id == "null" || validBucketImmutableVersion(id)
}

func addBucketSyncHistoricalVersions(plan *bucketSyncPlan, selected map[string]bucketSyncHistoricalVersion) error {
	for key, candidate := range selected {
		if candidate.ambiguous {
			return fmt.Errorf("ambiguous retained history for %q at the cutoff", key)
		}
		object := candidate.object
		if !validBucketImmutableVersion(object.VersionID) {
			return fmt.Errorf("the selected revision of %q has a mutable null version", key)
		}
		entry := bucketSyncEntry{
			Key: key, Path: bucketSyncPullPath(plan.Prefix, key),
			Remote: &bucketSyncRemoteObject{
				SizeBytes: object.SizeBytes, ETag: object.ETag, VersionID: object.VersionID,
				LastModified: object.LastModified.UTC(), DeleteMarker: object.DeleteMarker,
			},
		}
		if object.DeleteMarker {
			entry.Action = "deleted_at_cutoff"
		}
		plan.Entries = append(plan.Entries, entry)
	}
	return nil
}
