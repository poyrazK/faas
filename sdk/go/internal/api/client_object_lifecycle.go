package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

func objectLifecyclePath(slug, bucket string) string {
	return "/v1/apps/" + url.PathEscape(slug) + "/buckets/" + url.PathEscape(bucket) + "/lifecycle"
}
func (c *Client) GetObjectBucketLifecycle(ctx context.Context, slug, bucket string) (ObjectBucketLifecycle, error) {
	var out ObjectBucketLifecycle
	err := c.do(ctx, http.MethodGet, objectLifecyclePath(slug, bucket), nil, &out)
	return out, err
}
func (c *Client) PutObjectBucketLifecycle(ctx context.Context, slug, bucket string, in ObjectBucketLifecycleRequest) (ObjectBucketLifecycle, error) {
	var out ObjectBucketLifecycle
	err := c.do(ctx, http.MethodPut, objectLifecyclePath(slug, bucket), in, &out)
	return out, err
}
func (c *Client) DeleteObjectBucketLifecycle(ctx context.Context, slug, bucket string) (ObjectBucketLifecycle, error) {
	var out ObjectBucketLifecycle
	err := c.do(ctx, http.MethodDelete, objectLifecyclePath(slug, bucket), nil, &out)
	return out, err
}
func (c *Client) PreviewObjectBucketLifecycle(ctx context.Context, slug, bucket string, in ObjectBucketLifecycleRequest) (ObjectLifecyclePreview, error) {
	var out ObjectLifecyclePreview
	err := c.do(ctx, http.MethodPost, objectLifecyclePath(slug, bucket)+"/preview", in, &out)
	return out, err
}
func (c *Client) CreateObjectLifecycleScan(ctx context.Context, slug, bucket string) (ObjectLifecycleScan, error) {
	var out ObjectLifecycleScan
	err := c.do(ctx, http.MethodPost, objectLifecyclePath(slug, bucket)+"/scans", nil, &out)
	return out, err
}
func (c *Client) GetObjectLifecycleScan(ctx context.Context, slug, bucket, scan string) (ObjectLifecycleScan, error) {
	var out ObjectLifecycleScan
	err := c.do(ctx, http.MethodGet, objectLifecyclePath(slug, bucket)+"/scans/"+url.PathEscape(scan), nil, &out)
	return out, err
}

// ListObjectLifecycleScans reads retained runs newest first. Pass zero for the
// default page size and the previous page's NextCursor for older runs.
func (c *Client) ListObjectLifecycleScans(ctx context.Context, slug, bucket string, limit int, cursor string) (ObjectLifecycleScanList, error) {
	path := objectLifecyclePath(slug, bucket) + "/scans"
	query := url.Values{}
	if limit != 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	if len(query) != 0 {
		path += "?" + query.Encode()
	}
	var out ObjectLifecycleScanList
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

// ListObjectLifecycleDeletions reads stored receipts for one lifecycle scan.
func (c *Client) ListObjectLifecycleDeletions(ctx context.Context, slug, bucket, scan string, limit int, cursor, prefix, outcome string) (ObjectLifecycleDeletionList, error) {
	path := objectLifecyclePath(slug, bucket) + "/scans/" + url.PathEscape(scan) + "/deletions"
	query := url.Values{}
	if limit != 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	if prefix != "" {
		query.Set("prefix", prefix)
	}
	if outcome != "" {
		query.Set("outcome", outcome)
	}
	if len(query) != 0 {
		path += "?" + query.Encode()
	}
	var out ObjectLifecycleDeletionList
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}
