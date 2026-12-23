// adr: 20261216183900
package agents

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (a storageArgs) target() api.ObjectSyncHeadTarget {
	return api.ObjectSyncHeadTarget{Key: a.Key, VersionID: a.Version}
}

func (a storageArgs) readStorage(ctx context.Context, s StorageAccess, app state.App, op string) (any, error) {
	if op == listBuckets {
		buckets, err := s.Buckets(ctx, app)
		if err != nil {
			return nil, err
		}
		start := min(a.Offset, len(buckets))
		end := min(start+storagePageSize, len(buckets))
		items := make([]map[string]any, 0, end-start)
		for _, b := range buckets[start:end] {
			items = append(items, map[string]any{"bucket_id": b.ID, "name": b.Name, "region": b.Region, "public": b.PublicRead, "served": b.ServeAt != ""})
		}
		result := map[string]any{"app": app.Slug, "items": items}
		if end < len(buckets) {
			result["next_offset"] = end
		}
		return result, nil
	}
	if _, err := s.Bucket(ctx, app, a.Bucket, false); err != nil {
		return nil, err
	}
	switch op {
	case listObjects:
		return s.Objects(ctx, app, a.Bucket, a.Prefix, a.Cursor, a.Limit)
	case listObjectVersions:
		return s.Versions(ctx, app, a.Bucket, api.ObjectVersionListRequest{Prefix: a.Prefix, KeyMarker: a.KeyMarker, VersionIDMarker: a.VersionMarker, Limit: int32(a.Limit)})
	case getObjectMetadata:
		return s.Head(ctx, app, a.Bucket, a.target())
	case createDownloadLink:
		if strings.HasPrefix(a.Key, "postgres-backups/") {
			return nil, state.ErrNotFound
		}
		return a.download(ctx, s, app)
	}
	return nil, state.ErrNotFound
}

func (a storageArgs) download(ctx context.Context, s StorageAccess, app state.App) (any, error) {
	signed, err := s.Link(ctx, app, a.Bucket, a.target(), a.Expires)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(signed.URL)
	now := time.Now()
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || signed.Method != http.MethodGet ||
		len(signed.Headers) != 0 || signed.UploadID != "" || !signed.ExpiresAt.After(now) || signed.ExpiresAt.After(now.Add(time.Duration(a.Expires)*time.Second)) {
		return nil, state.ErrNotFound
	}
	return map[string]any{"method": http.MethodGet, "url": signed.URL, "expires_at": signed.ExpiresAt, "key": a.Key, "version_id": a.Version}, nil
}
