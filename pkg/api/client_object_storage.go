package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// GetObjectStorageUsage reports actual observations separately from reserved capacity.
func (c *Client) GetObjectStorageUsage(ctx context.Context) (ObjectStorageUsageResponse, error) {
	var out ObjectStorageUsageResponse
	err := c.do(ctx, http.MethodGet, "/v1/account/object-storage-usage", nil, &out)
	return out, err
}

func (c *Client) GetObjectBucketUploadCapacity(ctx context.Context, slug, bucket string) (ObjectBucketUploadCapacity, error) {
	var out ObjectBucketUploadCapacity
	path := "/v1/apps/" + url.PathEscape(slug) + "/buckets/" + url.PathEscape(bucket) + "/upload-capacity"
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

// RecordObjectStorageUsage requires an authenticated operator session with
// recent step-up; ordinary bearer API keys cannot import provider accounting.
func (c *Client) RecordObjectStorageUsage(ctx context.Context, report ObjectStorageUsageReport) error {
	return c.do(ctx, http.MethodPost, "/v1/admin/object-storage/usage-reports", report, nil)
}

// CreateObjectBucketRequest describes logical placement. Empty scope/region
// select the server defaults; retries use the same app, scope and name.
type CreateObjectBucketRequest struct {
	Name    string `json:"name"`
	Scope   string `json:"scope,omitempty"`
	Region  string `json:"region,omitempty"`
	Public  bool   `json:"public,omitempty"`
	ServeAt string `json:"serve_at,omitempty"`
	// ObjectLock creates the bucket with Object Lock (ADR-20261119065000).
	ObjectLock bool `json:"object_lock,omitempty"`
	// Versioning creates the bucket on its region's always-versioned backend,
	// versioned from creation and never suspendable (ADR-20261220081023).
	Versioning bool `json:"versioning,omitempty"`
}

// BucketObject is one item from the upstream object listing, not a usage bill.
type BucketObject struct {
	Key          string    `json:"key"`
	ETag         string    `json:"etag,omitempty"`
	SizeBytes    int64     `json:"size_bytes"`
	LastModified time.Time `json:"last_modified"`
}

type BucketObjectPage struct {
	Items      []BucketObject `json:"items"`
	NextCursor string         `json:"next_cursor,omitempty"`
}

func (c *Client) ListObjectBuckets(ctx context.Context, slug string) (ObjectBucketList, error) {
	var out ObjectBucketList
	err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/buckets", nil, &out)
	return out, err
}

func (c *Client) CreateObjectBucket(ctx context.Context, slug string, req CreateObjectBucketRequest) (ObjectBucket, error) {
	var out ObjectBucket
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/buckets", req, &out)
	return out, err
}

func (c *Client) DeleteObjectBucket(ctx context.Context, slug, bucket string) error {
	return c.do(ctx, http.MethodDelete, "/v1/apps/"+url.PathEscape(slug)+"/buckets/"+url.PathEscape(bucket), nil, nil)
}

// ListObjectUploadRoutes returns the policy-controlled upload endpoints for an app.
func (c *Client) ListObjectUploadRoutes(ctx context.Context, slug string) (ObjectUploadRouteList, error) {
	var out ObjectUploadRouteList
	err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/upload-routes", nil, &out)
	return out, err
}

// CreateObjectUploadRoute creates or updates an authenticated upload endpoint.
func (c *Client) CreateObjectUploadRoute(ctx context.Context, slug string, req CreateObjectUploadRouteRequest) (ObjectUploadRoute, error) {
	var out ObjectUploadRoute
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/upload-routes", req, &out)
	return out, err
}

// DeleteObjectUploadRoute stops new uploads for the named endpoint without
// deleting objects already written through it.
func (c *Client) DeleteObjectUploadRoute(ctx context.Context, slug, route string) error {
	return c.do(ctx, http.MethodDelete, "/v1/apps/"+url.PathEscape(slug)+"/upload-routes/"+url.PathEscape(route), nil, nil)
}

func (c *Client) ListObjectS3Credentials(ctx context.Context, slug, bucket string) (ObjectS3CredentialList, error) {
	var out ObjectS3CredentialList
	path := "/v1/apps/" + url.PathEscape(slug) + "/buckets/" + url.PathEscape(bucket) + "/s3-credentials"
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

func (c *Client) CreateObjectS3Credential(ctx context.Context, slug, bucket string, req CreateObjectS3CredentialRequest) (ObjectS3CredentialSecret, error) {
	var out ObjectS3CredentialSecret
	path := "/v1/apps/" + url.PathEscape(slug) + "/buckets/" + url.PathEscape(bucket) + "/s3-credentials"
	err := c.do(ctx, http.MethodPost, path, req, &out)
	return out, err
}

func (c *Client) RevokeObjectS3Credential(ctx context.Context, slug, bucket, credential string) error {
	path := "/v1/apps/" + url.PathEscape(slug) + "/buckets/" + url.PathEscape(bucket) + "/s3-credentials/" + url.PathEscape(credential)
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

func (c *Client) ListObjectStorageComputeBindings(ctx context.Context, slug, bucket string) (ObjectStorageComputeBindingList, error) {
	var out ObjectStorageComputeBindingList
	path := "/v1/apps/" + url.PathEscape(slug) + "/buckets/" + url.PathEscape(bucket) + "/compute-bindings"
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

func (c *Client) CreateObjectStorageComputeBinding(ctx context.Context, slug, bucket string, req CreateObjectStorageComputeBindingRequest) (ObjectStorageComputeBinding, error) {
	var out ObjectStorageComputeBinding
	path := "/v1/apps/" + url.PathEscape(slug) + "/buckets/" + url.PathEscape(bucket) + "/compute-bindings"
	err := c.do(ctx, http.MethodPost, path, req, &out)
	return out, err
}

func (c *Client) DeleteObjectStorageComputeBinding(ctx context.Context, slug, bucket, binding string) error {
	path := "/v1/apps/" + url.PathEscape(slug) + "/buckets/" + url.PathEscape(bucket) + "/compute-bindings/" + url.PathEscape(binding)
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

func (c *Client) RotateObjectStorageComputeBinding(ctx context.Context, slug, bucket, binding string) (ObjectStorageComputeBinding, error) {
	var out ObjectStorageComputeBinding
	path := "/v1/apps/" + url.PathEscape(slug) + "/buckets/" + url.PathEscape(bucket) + "/compute-bindings/" + url.PathEscape(binding) + "/rotate"
	err := c.do(ctx, http.MethodPost, path, struct{}{}, &out)
	return out, err
}

// ConvertObjectStorageComputeBindingToKeyless switches a binding from a
// stored key to workload-identity credentials (ADR-20261208152756).
func (c *Client) ConvertObjectStorageComputeBindingToKeyless(ctx context.Context, slug, bucket, binding string) (ObjectStorageComputeBinding, error) {
	var out ObjectStorageComputeBinding
	path := "/v1/apps/" + url.PathEscape(slug) + "/buckets/" + url.PathEscape(bucket) + "/compute-bindings/" + url.PathEscape(binding) + "/keyless"
	err := c.do(ctx, http.MethodPost, path, struct{}{}, &out)
	return out, err
}

func (c *Client) ListObjectBucketAccessGrants(ctx context.Context, slug, bucket string) (ObjectBucketAccessGrantList, error) {
	var out ObjectBucketAccessGrantList
	err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/buckets/"+url.PathEscape(bucket)+"/access-grants", nil, &out)
	return out, err
}

func (c *Client) SetObjectBucketAccessGrant(ctx context.Context, slug, bucket, key string, req SetObjectBucketAccessGrantRequest) (ObjectBucketAccessGrant, error) {
	var out ObjectBucketAccessGrant
	err := c.do(ctx, http.MethodPut, "/v1/apps/"+url.PathEscape(slug)+"/buckets/"+url.PathEscape(bucket)+"/access-grants/"+url.PathEscape(key), req, &out)
	return out, err
}

func (c *Client) DeleteObjectBucketAccessGrant(ctx context.Context, slug, bucket, key string) error {
	return c.do(ctx, http.MethodDelete, "/v1/apps/"+url.PathEscape(slug)+"/buckets/"+url.PathEscape(bucket)+"/access-grants/"+url.PathEscape(key), nil, nil)
}

func (c *Client) ListBucketObjects(ctx context.Context, slug, bucket, prefix, cursor string, limit int) (BucketObjectPage, error) {
	query := url.Values{"prefix": {prefix}, "cursor": {cursor}}
	if limit != 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	var out BucketObjectPage
	err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/buckets/"+url.PathEscape(bucket)+"/objects?"+query.Encode(), nil, &out)
	return out, err
}

func (c *Client) GetBucketObjectSyncChecksum(ctx context.Context, slug, bucket, key, etag string) (ObjectSyncChecksum, error) {
	query := url.Values{"key": {key}}
	headers := http.Header{"If-Match": {etag}}
	return c.getBucketObjectSyncChecksum(ctx, slug, bucket, query, headers)
}

// GetBucketObjectVersionSyncChecksum reads checksum metadata for one owned immutable version.
func (c *Client) GetBucketObjectVersionSyncChecksum(ctx context.Context, slug, bucket, key, versionID string) (ObjectSyncChecksum, error) {
	query := url.Values{"key": {key}, "version_id": {versionID}}
	return c.getBucketObjectSyncChecksum(ctx, slug, bucket, query, nil)
}

func (c *Client) getBucketObjectSyncChecksum(ctx context.Context, slug, bucket string, query url.Values, headers http.Header) (ObjectSyncChecksum, error) {
	var out ObjectSyncChecksum
	err := c.doWithHeaders(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/buckets/"+url.PathEscape(bucket)+"/objects/checksum?"+query.Encode(), nil, &out, headers)
	return out, err
}

// BatchBucketObjectSyncHead reads metadata without issuing transfer capabilities.
func (c *Client) BatchBucketObjectSyncHead(ctx context.Context, slug, bucket string, req ObjectSyncHeadBatchRequest) (ObjectSyncHeadBatch, error) {
	return c.BatchBucketObjectSyncHeadWithTags(ctx, slug, bucket, req, "")
}

// BatchBucketObjectSyncHeadWithTags optionally reads the tag set from the
// observed provider revision. Older servers ignore the query parameter.
func (c *Client) BatchBucketObjectSyncHeadWithTags(ctx context.Context, slug, bucket string, req ObjectSyncHeadBatchRequest, scope ObjectSyncHeadTagScope) (ObjectSyncHeadBatch, error) {
	var out ObjectSyncHeadBatch
	path := "/v1/apps/" + url.PathEscape(slug) + "/buckets/" + url.PathEscape(bucket) + "/objects/sync-head"
	if scope != "" {
		path += "?" + url.Values{"tag_scope": {string(scope)}}.Encode()
	}
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, path, req, &out)
	return out, err
}

func (c *Client) DeleteBucketObject(ctx context.Context, slug, bucket, key string) error {
	return c.do(ctx, http.MethodDelete, "/v1/apps/"+url.PathEscape(slug)+"/buckets/"+url.PathEscape(bucket)+"/objects?"+url.Values{"key": {key}}.Encode(), nil, nil)
}

// SignBucketObject only contacts Gregale. Execute the returned capability with
// a separate HTTP client; never send the Gregale token to its provider URL.
func (c *Client) SignBucketObject(ctx context.Context, slug, bucket string, req ObjectSignRequest) (ObjectSignedRequest, error) {
	return c.signBucketObject(ctx, slug, bucket, req, nil)
}

func (c *Client) SignPlannedBucketObjectPart(ctx context.Context, slug, bucket string, req ObjectSignRequest, proof string) (ObjectSignedRequest, error) {
	headers := http.Header{}
	headers.Set(ObjectDownloadPartProofHeader, proof)
	return c.signBucketObject(ctx, slug, bucket, req, headers)
}

func (c *Client) signBucketObject(ctx context.Context, slug, bucket string, req ObjectSignRequest, headers http.Header) (ObjectSignedRequest, error) {
	var out ObjectSignedRequest
	err := c.doWithHeaders(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/buckets/"+url.PathEscape(bucket)+"/signed-url", req, &out, headers)
	return out, err
}

func (c *Client) PlanBucketObjectDownload(ctx context.Context, slug, bucket string, req ObjectDownloadPlanRequest) (ObjectDownloadPlan, error) {
	var out ObjectDownloadPlan
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/buckets/"+url.PathEscape(bucket)+"/download-plan", req, &out)
	return out, err
}

func (c *Client) SignPlannedBucketObjectParts(ctx context.Context, slug, bucket string, req ObjectDownloadPartBatchRequest) (ObjectDownloadPartBatch, error) {
	var out ObjectDownloadPartBatch
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/buckets/"+url.PathEscape(bucket)+"/download-plan/parts", req, &out)
	return out, err
}

// ReleasePlannedBucketObjectParts revokes the caller's unused download grants.
func (c *Client) ReleasePlannedBucketObjectParts(ctx context.Context, slug, bucket string, req ObjectDownloadPartBatchReleaseRequest) (ObjectDownloadPartBatchRelease, error) {
	var out ObjectDownloadPartBatchRelease
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/buckets/"+url.PathEscape(bucket)+"/download-plan/parts/release", req, &out)
	return out, err
}

func (c *Client) CreateObjectMultipartUpload(ctx context.Context, slug, bucket string, req CreateObjectMultipartUploadRequest) (ObjectMultipartUpload, error) {
	var out ObjectMultipartUpload
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/buckets/"+url.PathEscape(bucket)+"/multipart-uploads", req, &out)
	return out, err
}

// ListObjectMultipartUploads lists durable upload sessions so clients can
// recover an upload after losing their local session identifier.
func (c *Client) ListObjectMultipartUploads(ctx context.Context, slug, bucket string, limit int, cursor string) (ObjectMultipartUploadList, error) {
	query := url.Values{"cursor": {cursor}}
	if limit != 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	var out ObjectMultipartUploadList
	err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/buckets/"+url.PathEscape(bucket)+"/multipart-uploads?"+query.Encode(), nil, &out)
	return out, err
}

// ListObjectMultipartParts lists provider-confirmed parts for a resumable
// upload so clients can reconstruct the completion request after a retry.
func (c *Client) ListObjectMultipartParts(ctx context.Context, slug, bucket, upload string, partNumberMarker, limit int) (ObjectMultipartPartList, error) {
	query := url.Values{}
	if partNumberMarker != 0 {
		query.Set("part_number_marker", strconv.Itoa(partNumberMarker))
	}
	if limit != 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	var out ObjectMultipartPartList
	err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/buckets/"+url.PathEscape(bucket)+"/multipart-uploads/"+url.PathEscape(upload)+"/parts?"+query.Encode(), nil, &out)
	return out, err
}

func (c *Client) GetObjectMultipartUpload(ctx context.Context, slug, bucket, upload string) (ObjectMultipartUpload, error) {
	var out ObjectMultipartUpload
	err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/buckets/"+url.PathEscape(bucket)+"/multipart-uploads/"+url.PathEscape(upload), nil, &out)
	return out, err
}

func (c *Client) SignObjectMultipartPart(ctx context.Context, slug, bucket, upload string, part int, req ObjectMultipartPartSignRequest) (ObjectSignedRequest, error) {
	var out ObjectSignedRequest
	path := "/v1/apps/" + url.PathEscape(slug) + "/buckets/" + url.PathEscape(bucket) + "/multipart-uploads/" + url.PathEscape(upload) + "/parts/" + strconv.Itoa(part) + "/signed-url"
	err := c.do(ctx, http.MethodPost, path, req, &out)
	return out, err
}

func (c *Client) CompleteObjectMultipartUpload(ctx context.Context, slug, bucket, upload string, req CompleteObjectMultipartUploadRequest) (ObjectMultipartUpload, error) {
	var out ObjectMultipartUpload
	path := "/v1/apps/" + url.PathEscape(slug) + "/buckets/" + url.PathEscape(bucket) + "/multipart-uploads/" + url.PathEscape(upload) + "/complete"
	err := c.do(ctx, http.MethodPost, path, req, &out)
	return out, err
}

func (c *Client) AbortObjectMultipartUpload(ctx context.Context, slug, bucket, upload string) error {
	path := "/v1/apps/" + url.PathEscape(slug) + "/buckets/" + url.PathEscape(bucket) + "/multipart-uploads/" + url.PathEscape(upload)
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

func objectCapacityPath(slug, bucket string) string {
	return "/v1/apps/" + url.PathEscape(slug) + "/buckets/" + url.PathEscape(bucket) + "/capacity-reconciliations"
}
func (c *Client) CreateObjectCapacityReconciliation(ctx context.Context, slug, bucket string) (ObjectCapacityReconciliation, error) {
	var out ObjectCapacityReconciliation
	err := c.do(ctx, http.MethodPost, objectCapacityPath(slug, bucket), nil, &out)
	return out, err
}
func (c *Client) GetObjectCapacityReconciliation(ctx context.Context, slug, bucket, id string) (ObjectCapacityReconciliation, error) {
	var out ObjectCapacityReconciliation
	err := c.do(ctx, http.MethodGet, objectCapacityPath(slug, bucket)+"/"+url.PathEscape(id), nil, &out)
	return out, err
}
func (c *Client) CancelObjectCapacityReconciliation(ctx context.Context, slug, bucket, id string) (ObjectCapacityReconciliation, error) {
	var out ObjectCapacityReconciliation
	err := c.do(ctx, http.MethodDelete, objectCapacityPath(slug, bucket)+"/"+url.PathEscape(id), nil, &out)
	return out, err
}

// GetObjectBucketCORS reads a bucket's CORS rules (ADR-20261025202805).
func (c *Client) GetObjectBucketCORS(ctx context.Context, slug, bucket string) (ObjectBucketCORS, error) {
	var out ObjectBucketCORS
	err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/buckets/"+url.PathEscape(bucket)+"/cors", nil, &out)
	return out, err
}

// PutObjectBucketCORS replaces a bucket's CORS rules.
func (c *Client) PutObjectBucketCORS(ctx context.Context, slug, bucket string, rules []ObjectBucketCORSRule) (ObjectBucketCORS, error) {
	var out ObjectBucketCORS
	err := c.do(ctx, http.MethodPut, "/v1/apps/"+url.PathEscape(slug)+"/buckets/"+url.PathEscape(bucket)+"/cors", ObjectBucketCORSRequest{Rules: rules}, &out)
	return out, err
}

// DeleteObjectBucketCORS removes a bucket's CORS rules.
func (c *Client) DeleteObjectBucketCORS(ctx context.Context, slug, bucket string) error {
	return c.do(ctx, http.MethodDelete, "/v1/apps/"+url.PathEscape(slug)+"/buckets/"+url.PathEscape(bucket)+"/cors", nil, nil)
}

func (c *Client) GetObjectBucketVersioning(ctx context.Context, slug, bucket string) (ObjectBucketVersioning, error) {
	var out ObjectBucketVersioning
	err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/buckets/"+url.PathEscape(bucket)+"/versioning", nil, &out)
	return out, err
}
func (c *Client) PutObjectBucketVersioning(ctx context.Context, slug, bucket, status string) (ObjectBucketVersioning, error) {
	var out ObjectBucketVersioning
	err := c.do(ctx, http.MethodPut, "/v1/apps/"+url.PathEscape(slug)+"/buckets/"+url.PathEscape(bucket)+"/versioning", ObjectBucketVersioningRequest{Status: status}, &out)
	return out, err
}
