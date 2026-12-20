package s3replication

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type objectClient interface {
	BaseURL() string
	GetObjectBucketVersioning(context.Context, string, string) (api.ObjectBucketVersioning, error)
	CreateObjectDeletion(context.Context, string, string, api.ObjectDeletionRequest) (api.ObjectDeletion, error)
	GetObjectDeletion(context.Context, string, string, string) (api.ObjectDeletion, error)
	ListObjectBucketVersions(context.Context, string, string, api.ObjectVersionListRequest) (api.ObjectVersionList, error)
	BatchBucketObjectSyncHeadWithTags(context.Context, string, string, api.ObjectSyncHeadBatchRequest, api.ObjectSyncHeadTagScope) (api.ObjectSyncHeadBatch, error)
	SignBucketObject(context.Context, string, string, api.ObjectSignRequest) (api.ObjectSignedRequest, error)
	ListObjectBuckets(context.Context, string) (api.ObjectBucketList, error)
	CreateObjectMultipartUpload(context.Context, string, string, api.CreateObjectMultipartUploadRequest) (api.ObjectMultipartUpload, error)
	GetObjectMultipartUpload(context.Context, string, string, string) (api.ObjectMultipartUpload, error)
	ListObjectMultipartParts(context.Context, string, string, string, int, int) (api.ObjectMultipartPartList, error)
	SignObjectMultipartPart(context.Context, string, string, string, int, api.ObjectMultipartPartSignRequest) (api.ObjectSignedRequest, error)
	CompleteObjectMultipartUpload(context.Context, string, string, string, api.CompleteObjectMultipartUploadRequest) (api.ObjectMultipartUpload, error)
	AbortObjectMultipartUpload(context.Context, string, string, string) error
}

type APIPlacement struct {
	Client     objectClient
	ScratchDir string
}

func (p APIPlacement) CheckVersioning(ctx context.Context, policy Policy) error {
	if p.Client.BaseURL() != policy.APIBase {
		return errors.New("worker API endpoint differs from the enrolled endpoint")
	}
	for _, bucket := range []string{policy.SourceBucket, policy.TargetBucket} {
		if err := p.checkVersionedBucket(ctx, policy.App, bucket); err != nil {
			return err
		}
	}
	return nil
}

// SinglePutLimit returns zero when the target lacks checksummed signed PUTs.
func (p APIPlacement) SinglePutLimit(ctx context.Context, policy Policy) (int64, error) {
	if p.Client.BaseURL() != policy.APIBase {
		return 0, errors.New("worker API endpoint differs from the enrolled endpoint")
	}
	catalog, err := p.Client.ListObjectBuckets(ctx, policy.App)
	if err != nil {
		return 0, err
	}
	if catalog.MaxSinglePutBytes <= 0 {
		return 0, errors.New("placement did not report its single PUT limit")
	}
	for _, bucket := range catalog.Items {
		if bucket.ID == policy.TargetBucket && bucket.State == "ready" {
			if !bucket.SignedPutChecksumSHA256 {
				return 0, nil
			}
			return catalog.MaxSinglePutBytes, nil
		}
	}
	return 0, errors.New("replication target is missing from the ready bucket catalog")
}

func (p APIPlacement) CheckAuditTarget(ctx context.Context, policy Policy) error {
	if p.Client.BaseURL() != policy.APIBase {
		return errors.New("audit API endpoint differs from the enrolled endpoint")
	}
	return p.checkVersionedBucket(ctx, policy.App, policy.TargetBucket)
}

func (p APIPlacement) checkVersionedBucket(ctx context.Context, app, bucket string) error {
	state, err := p.Client.GetObjectBucketVersioning(ctx, app, bucket)
	if err != nil {
		return err
	}
	if state.State != "ready" || state.ObservedStatus != "Enabled" || state.DesiredStatus != "Enabled" {
		return errors.New("placement requires ready, enabled versioning")
	}
	return nil
}

func (p APIPlacement) Current(ctx context.Context, app, bucket, key string) (Version, error) {
	item, err := p.currentVersion(ctx, app, bucket, key)
	return Version{ID: item.VersionID, ETag: item.ETag, Deleted: item.DeleteMarker}, err
}

func (p APIPlacement) currentVersion(ctx context.Context, app, bucket, key string) (api.ObjectVersion, error) {
	page, err := p.Client.ListObjectBucketVersions(ctx, app, bucket, api.ObjectVersionListRequest{Prefix: key, Limit: 1})
	if err != nil {
		return api.ObjectVersion{}, err
	}
	if len(page.CommonPrefixes) != 0 || len(page.Items) > 1 ||
		len(page.Items) == 0 && (page.NextKeyMarker != "" || page.NextVersionIDMarker != "") {
		return api.ObjectVersion{}, errors.New("invalid current version listing")
	}
	if len(page.Items) == 0 {
		return api.ObjectVersion{}, nil
	}
	item := page.Items[0]
	if !strings.HasPrefix(item.Key, key) || !item.IsLatest ||
		!immutableID(item.VersionID) && item.VersionID != "null" || !item.DeleteMarker && !validETag(item.ETag) {
		return api.ObjectVersion{}, errors.New("invalid current version identity")
	}
	if item.Key != key {
		return api.ObjectVersion{}, nil
	}
	return item, nil
}

func (p APIPlacement) HasVersion(ctx context.Context, app, bucket, key, version string, marker bool) (bool, error) {
	if marker {
		return p.hasDeleteMarker(ctx, app, bucket, key, version)
	}
	_, found, err := p.head(ctx, app, bucket, key, version, "")
	return found, err
}

func (p APIPlacement) head(ctx context.Context, app, bucket, key, version string, tags api.ObjectSyncHeadTagScope) (api.ObjectSyncHeadResult, bool, error) {
	target := api.ObjectSyncHeadTarget{Key: key, VersionID: version}
	result, err := p.Client.BatchBucketObjectSyncHeadWithTags(ctx, app, bucket,
		api.ObjectSyncHeadBatchRequest{Entries: []api.ObjectSyncHeadTarget{target}}, tags)
	if err != nil {
		return api.ObjectSyncHeadResult{}, false, err
	}
	if len(result.Entries) != 1 || result.Entries[0].ObjectSyncHeadTarget != target {
		return api.ObjectSyncHeadResult{}, false, errors.New("metadata result does not bind the requested version")
	}
	row := result.Entries[0]
	if row.Status == api.ObjectSyncHeadMissing && row.ETag == "" && row.SizeBytes == nil {
		return row, false, nil
	}
	if row.Status != api.ObjectSyncHeadObserved || !validETag(row.ETag) || row.SizeBytes == nil || *row.SizeBytes < 0 {
		return row, false, errors.New("version could not be verified")
	}
	if tags != "" && (!result.HTTPMetadataSupported || !result.EncodingAndLanguageSupported ||
		!result.UserMetadataSupported || !result.TagsSupported || row.HTTPMetadata == nil ||
		row.HTTPMetadata.ContentType == "" || row.UserMetadata == nil || row.Tags == nil) {
		return row, false, errors.New("placement does not expose verified headers, metadata, and tags")
	}
	return row, true, nil
}

func (p APIPlacement) Stage(ctx context.Context, w Work) (StagedPayload, error) {
	row, found, err := p.head(ctx, w.App, w.SourceBucket, w.Key, w.SourceVersion, api.ObjectSyncHeadVersionedTags)
	if err != nil {
		return StagedPayload{}, err
	}
	if !found || row.ETag != w.ETag || *row.SizeBytes != w.Size {
		return StagedPayload{}, errRevisionChanged
	}
	file, err := os.CreateTemp(p.ScratchDir, ".gregale-replication-*")
	if err != nil {
		return StagedPayload{}, err
	}
	unlinked := os.Remove(file.Name()) == nil
	closeFile := func() {
		_ = file.Close()
		if !unlinked {
			_ = os.Remove(file.Name())
		}
	}
	digest, err := p.read(ctx, w.App, w.SourceBucket, w.Key, w.SourceVersion, w.ETag, w.Size, file)
	if err != nil {
		closeFile()
		return StagedPayload{}, err
	}
	proof := Proof{ObjectHTTPMetadata: *row.HTTPMetadata, UserMetadata: row.UserMetadata, Tags: row.Tags, SHA256: digest}
	return StagedPayload{
		Proof: proof,
		Data:  file,
		Close: closeFile,
		Prepare: func(ctx context.Context, match string) (PreparedWrite, error) {
			return p.prepare(ctx, w, proof, file, match)
		},
	}, nil
}

func (p APIPlacement) prepare(ctx context.Context, w Work, proof Proof, file *os.File, match string) (PreparedWrite, error) {
	req := api.ObjectSignRequest{
		Method: http.MethodPut, Key: w.Key, SizeBytes: &w.Size, ExpiresIn: 120, IfMatch: match, ChecksumSHA256: proof.SHA256,
		ContentType: proof.ContentType, CacheControl: proof.CacheControl, ContentDisposition: proof.ContentDisposition,
		ContentEncoding: proof.ContentEncoding, ContentLanguage: proof.ContentLanguage, Metadata: proof.UserMetadata, Tags: proof.Tags,
	}
	if match == "" {
		req.IfNoneMatch = "*"
	}
	signed, err := p.Client.SignBucketObject(ctx, w.App, w.TargetBucket, req)
	if err != nil {
		return PreparedWrite{}, err
	}
	headers, err := capabilityHeaders(signed, http.MethodPut)
	if err != nil {
		return PreparedWrite{}, err
	}
	if !immutableID(signed.UploadID) || !verifyPutHeaders(headers, req) {
		return PreparedWrite{}, errors.New("destination capability did not bind the write condition and payload")
	}
	return PreparedWrite{ID: signed.UploadID, Send: func(ctx context.Context) error {
		var body io.Reader
		if w.Size != 0 {
			body = io.LimitReader(io.NewSectionReader(file, 0, w.Size), w.Size)
		}
		response, err := transfer(ctx, signed, headers, body, w.Size)
		if err != nil {
			return err
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
			return errors.New("destination write was not acknowledged")
		}
		return nil
	}}, nil
}

func verifyPutHeaders(h http.Header, req api.ObjectSignRequest) bool {
	for key, expected := range map[string]string{
		"If-Match": req.IfMatch, "If-None-Match": req.IfNoneMatch, "X-Amz-Checksum-Sha256": req.ChecksumSHA256,
		"Content-Type": req.ContentType, "Cache-Control": req.CacheControl, "Content-Disposition": req.ContentDisposition,
		"Content-Encoding": req.ContentEncoding, "Content-Language": req.ContentLanguage,
	} {
		value, ok := h[http.CanonicalHeaderKey(key)]
		if expected == "" && ok || expected != "" && (len(value) != 1 || value[0] != expected) {
			return false
		}
	}
	metadata := make(map[string]string)
	for name, values := range h {
		if key, ok := strings.CutPrefix(strings.ToLower(name), "x-amz-meta-"); ok {
			metadata[key] = values[0]
		}
	}
	tags, err := url.ParseQuery(h.Get("X-Amz-Tagging"))
	if err != nil || !maps.Equal(metadata, req.Metadata) || len(tags) != len(req.Tags) {
		return false
	}
	for key, value := range req.Tags {
		if values := tags[key]; len(values) != 1 || values[0] != value {
			return false
		}
	}
	return true
}

func (p APIPlacement) Verify(ctx context.Context, w Work, receipt Receipt) error {
	row, found, err := p.head(ctx, w.App, w.TargetBucket, w.Key, receipt.Version, api.ObjectSyncHeadVersionedTags)
	if err != nil {
		return err
	}
	if !found || row.ETag != receipt.ETag || *row.SizeBytes != w.Size || *row.HTTPMetadata != w.Proof.ObjectHTTPMetadata ||
		!maps.Equal(row.UserMetadata, w.Proof.UserMetadata) || !maps.Equal(row.Tags, w.Proof.Tags) {
		return errRevisionChanged
	}
	digest, err := p.read(ctx, w.App, w.TargetBucket, w.Key, receipt.Version, receipt.ETag, w.Size, io.Discard)
	if err != nil {
		return err
	}
	if digest != w.Proof.SHA256 {
		return errRevisionChanged
	}
	return nil
}

func (p APIPlacement) read(ctx context.Context, app, bucket, key, version, etag string, size int64, dst io.Writer) (string, error) {
	signed, err := p.Client.SignBucketObject(ctx, app, bucket, api.ObjectSignRequest{
		Method: http.MethodGet, Key: key, VersionID: version, ExpiresIn: 120,
	})
	if err != nil {
		return "", err
	}
	headers, err := capabilityHeaders(signed, http.MethodGet)
	if err != nil {
		return "", err
	}
	if headers.Get("Accept-Encoding") != "" && headers.Get("Accept-Encoding") != "identity" {
		return "", errors.New("signed read can transform stored bytes")
	}
	headers.Set("Accept-Encoding", "identity")
	resp, err := transfer(ctx, signed, headers, nil, 0)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusPreconditionFailed {
		return "", errRevisionChanged
	}
	if resp.StatusCode != http.StatusOK {
		return "", errors.New("versioned object read failed")
	}
	if etags, versions := resp.Header.Values("ETag"), resp.Header.Values("X-Amz-Version-Id"); len(etags) != 1 || etags[0] != etag ||
		len(versions) != 1 || versions[0] != version || resp.Uncompressed || resp.ContentLength >= 0 && resp.ContentLength != size {
		return "", errRevisionChanged
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, hash), io.LimitReader(resp.Body, size+1))
	if err != nil {
		return "", err
	}
	if n != size {
		return "", errRevisionChanged
	}
	return base64.StdEncoding.EncodeToString(hash.Sum(nil)), ctx.Err()
}

func capabilityHeaders(signed api.ObjectSignedRequest, method string) (http.Header, error) {
	u, err := url.Parse(signed.URL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || signed.Method != method ||
		!signed.ExpiresAt.After(time.Now()) || (u.Scheme != "https" &&
		(u.Scheme != "http" || u.Hostname() != "127.0.0.1" && u.Hostname() != "::1" && u.Hostname() != "localhost")) {
		return nil, errors.New("invalid transfer capability")
	}
	headers := make(http.Header)
	for name, value := range signed.Headers {
		key := http.CanonicalHeaderKey(name)
		if _, seen := headers[key]; seen || key == "Authorization" || key == "Cookie" || key == "Host" {
			return nil, errors.New("invalid transfer capability headers")
		}
		headers.Set(key, value)
	}
	return headers, nil
}

func transfer(ctx context.Context, signed api.ObjectSignedRequest, headers http.Header, body io.Reader, size int64) (*http.Response, error) {
	if !signed.ExpiresAt.After(time.Now()) {
		return nil, errors.New("transfer capability expired")
	}
	if expected := headers.Get("Content-Length"); expected != "" && expected != strconv.FormatInt(size, 10) {
		return nil, errors.New("transfer capability length differs from its payload")
	}
	request, err := http.NewRequestWithContext(ctx, signed.Method, signed.URL, body)
	if err != nil {
		return nil, errors.New("invalid transfer request")
	}
	request.Header, request.ContentLength = headers.Clone(), size
	request.Header.Del("Content-Length")
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return nil, errors.New("transfer request ended without an acknowledgment")
	}
	return response, nil
}
