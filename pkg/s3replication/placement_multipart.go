package s3replication

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectmultipart"
)

var errMultipartUnsupported = errors.New("destination lacks guarded SHA-256 multipart uploads for this object")

func multipartFingerprint(w Work, proof Proof) string {
	identity := "gregale-replication\x00" + w.ID
	if w.Repair != nil {
		identity = "gregale-replication-repair\x00" + w.ID + "\x00" + w.Repair.ID
	}
	digest := sha256.Sum256([]byte(identity + "\x00" + w.SourceVersion + "\x00" + proof.SHA256))
	return hex.EncodeToString(digest[:])
}

func multipartConditions(w Work) api.ObjectWriteConditions {
	if w.Prior.TargetETag == "" || (w.Repair != nil && w.Repair.Corruption == nil) {
		return api.ObjectWriteConditions{IfNoneMatch: "*"}
	}
	return api.ObjectWriteConditions{IfMatch: w.Prior.TargetETag}
}

func (p APIPlacement) BeginMultipart(ctx context.Context, w Work, proof Proof) (api.ObjectMultipartUpload, error) {
	catalog, err := p.Client.ListObjectBuckets(ctx, w.App)
	if err != nil {
		return api.ObjectMultipartUpload{}, err
	}
	_, _, validLayout := objectmultipart.PlanLayout(w.Size, catalog.MaxPartBytes)
	if !catalog.Enabled || catalog.MaxUploadBytes < w.Size || !hasGuardedMultipart(catalog, w.TargetBucket) ||
		catalog.MaxPartBytes != 0 && !validLayout {
		return api.ObjectMultipartUpload{}, errMultipartUnsupported
	}
	conditions := multipartConditions(w)
	req := api.CreateObjectMultipartUploadRequest{
		Key: w.Key, SizeBytes: w.Size, ContentType: proof.ContentType, CacheControl: proof.CacheControl,
		ContentDisposition: proof.ContentDisposition, ContentEncoding: proof.ContentEncoding, ContentLanguage: proof.ContentLanguage,
		Metadata: proof.UserMetadata, Tags: proof.Tags, ChecksumAlgorithm: "SHA256",
		ResumeFingerprint: multipartFingerprint(w, proof), IfMatch: conditions.IfMatch, IfNoneMatch: conditions.IfNoneMatch,
	}
	return p.Client.CreateObjectMultipartUpload(ctx, w.App, w.TargetBucket, req)
}

func hasGuardedMultipart(catalog api.ObjectBucketList, bucketID string) bool {
	return slices.ContainsFunc(catalog.Items, func(bucket api.ObjectBucket) bool {
		return bucket.ID == bucketID && bucket.State == "ready" && bucket.ConditionalMultipart && bucket.MultipartChecksumSHA256
	})
}

func (p APIPlacement) GetMultipart(ctx context.Context, w Work) (api.ObjectMultipartUpload, error) {
	return p.Client.GetObjectMultipartUpload(ctx, w.App, w.TargetBucket, w.UploadID)
}

func (p APIPlacement) ListParts(ctx context.Context, w Work, marker int32) (api.ObjectMultipartPartList, error) {
	return p.Client.ListObjectMultipartParts(ctx, w.App, w.TargetBucket, w.UploadID, int(marker), api.MaxObjectS3ListItems)
}

func (p APIPlacement) SendPart(ctx context.Context, w Work, number int32, body io.Reader, size int64, checksum string) (VerifiedPart, error) {
	signed, err := p.Client.SignObjectMultipartPart(ctx, w.App, w.TargetBucket, w.UploadID, int(number),
		api.ObjectMultipartPartSignRequest{ExpiresIn: 120, ChecksumSHA256: checksum})
	if err != nil {
		return VerifiedPart{}, err
	}
	headers, err := capabilityHeaders(signed, http.MethodPut)
	if err != nil {
		return VerifiedPart{}, err
	}
	if headers.Get("X-Amz-Checksum-Sha256") != checksum {
		return VerifiedPart{}, errors.New("multipart capability did not bind the part checksum")
	}
	response, err := transfer(ctx, signed, headers, io.LimitReader(body, size), size)
	if err != nil {
		return VerifiedPart{}, err
	}
	defer func() { _ = response.Body.Close() }()
	etags, checksums := response.Header.Values("ETag"), response.Header.Values("X-Amz-Checksum-Sha256")
	if response.StatusCode != http.StatusOK || len(etags) != 1 || !validETag(etags[0]) ||
		len(checksums) != 1 || checksums[0] != checksum {
		return VerifiedPart{}, errors.New("multipart part was not acknowledged with its verified checksum")
	}
	return VerifiedPart{ETag: etags[0], SHA256: checksum}, nil
}

func (p APIPlacement) CompleteMultipart(ctx context.Context, w Work, parts []api.ObjectMultipartCompletedPart) (api.ObjectMultipartUpload, error) {
	return p.Client.CompleteObjectMultipartUpload(ctx, w.App, w.TargetBucket, w.UploadID,
		api.CompleteObjectMultipartUploadRequest{Parts: parts})
}

func (p APIPlacement) AbortMultipart(ctx context.Context, w Work) error {
	return p.Client.AbortObjectMultipartUpload(ctx, w.App, w.TargetBucket, w.UploadID)
}
