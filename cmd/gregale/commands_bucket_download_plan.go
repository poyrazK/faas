package main

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type bucketDownloadPlanClient interface {
	PlanBucketObjectDownload(context.Context, string, string, api.ObjectDownloadPlanRequest) (api.ObjectDownloadPlan, error)
	SignPlannedBucketObjectPart(context.Context, string, string, api.ObjectSignRequest, string) (api.ObjectSignedRequest, error)
}

var (
	errBucketDownloadObjectChanged = errors.New("the object changed since the download was saved")
	errBucketDownloadLayoutChanged = errors.New("the object's multipart layout changed during download")
)

// The plan proofs are kept in memory. A restarted download gets a fresh plan
// and compares its layout with the checkpoint before reusing any bytes.
type bucketDownloadProofCache struct {
	mu            sync.Mutex
	client        bucketDownloadPlanClient
	expires       time.Time
	proofs        []string
	batchRecovery bool
}

func fetchBucketDownloadPlan(ctx context.Context, c bucketDownloadPlanClient, o bucketTransferOptions, expectedETag string) (api.ObjectDownloadPlan, error) {
	request := api.ObjectDownloadPlanRequest{Key: o.key, VersionID: o.versionID}
	if request.VersionID == "" {
		request.IfMatch = expectedETag
	}
	planned, err := c.PlanBucketObjectDownload(ctx, o.app, o.bucket, request)
	if err != nil {
		var problem *api.APIError
		if expectedETag != "" && errors.As(err, &problem) && problem.Problem.Code == "object_storage_precondition_failed" {
			return api.ObjectDownloadPlan{}, errBucketDownloadObjectChanged
		}
		return api.ObjectDownloadPlan{}, err
	}
	if expectedETag != "" && planned.ETag != expectedETag || planned.VersionID != o.versionID {
		return api.ObjectDownloadPlan{}, errBucketDownloadObjectChanged
	}
	ifMatch := api.ObjectSignRequest{Method: http.MethodGet, IfMatch: planned.ETag, ChecksumMode: "ENABLED"}
	if !ifMatch.ValidSignedChecksumRead() || planned.SizeBytes > api.MaxObjectUploadBytes ||
		!validBucketDownloadManifest(&planned.Manifest, planned.SizeBytes) || !time.Now().Before(planned.ExpiresAt) ||
		len(planned.PartProofs) != len(planned.Manifest.Parts) ||
		slices.ContainsFunc(planned.PartProofs, func(proof string) bool {
			return len(proof) == 0 || len(proof) > api.MaxObjectDownloadPartProofBytes
		}) {
		return api.ObjectDownloadPlan{}, errors.New("invalid verified multipart download plan")
	}
	return planned, nil
}

func bucketDownloadPlanFromProofs(c bucketDownloadPlanClient, planned api.ObjectDownloadPlan) bucketDownloadPlan {
	return bucketDownloadPlan{
		ETag: planned.ETag, Size: planned.SizeBytes, Manifest: &planned.Manifest,
		proofs: &bucketDownloadProofCache{
			client: c, expires: planned.ExpiresAt, proofs: planned.PartProofs, batchRecovery: planned.BatchRecovery,
		},
		partRangeRetries: planned.PartRangeRetries,
	}
}

func bucketDownloadPlanUnavailable(err error) bool {
	var problem *api.APIError
	if !errors.As(err, &problem) {
		return false
	}
	return problem.Problem.Code == "object_download_plan_unavailable" ||
		problem.Problem.Code == "http_error" &&
			(problem.Problem.Status == http.StatusNotFound || problem.Problem.Status == http.StatusMethodNotAllowed)
}

func (p bucketDownloadPlan) matchesLayout(size int64, manifest *api.ObjectMultipartDownloadChecksum) bool {
	return p.Size == size && p.Manifest.ChecksumSHA256 == manifest.ChecksumSHA256 && slices.Equal(p.Manifest.Parts, manifest.Parts)
}

func (p bucketDownloadPlan) partProof(ctx context.Context, o bucketTransferOptions, number int32, expired string) (string, error) {
	cache := p.proofs
	cache.mu.Lock()
	defer cache.mu.Unlock()
	proof := cache.proofs[number-1]
	if time.Now().Before(cache.expires) && proof != expired {
		return proof, nil
	}
	if err := p.refreshPartProofs(ctx, o); err != nil {
		return "", err
	}
	return cache.proofs[number-1], nil
}

// refreshPartProofs runs with the proof cache locked.
func (p bucketDownloadPlan) refreshPartProofs(ctx context.Context, o bucketTransferOptions) error {
	cache := p.proofs
	planned, err := fetchBucketDownloadPlan(ctx, cache.client, o, p.ETag)
	if err != nil {
		return err
	}
	if !p.matchesLayout(planned.SizeBytes, &planned.Manifest) {
		return errBucketDownloadLayoutChanged
	}
	cache.expires, cache.proofs = planned.ExpiresAt, planned.PartProofs
	return nil
}

type bucketDownloadPartGrant struct {
	api.ObjectSignedRequest
	reusable bool
}

func (p bucketDownloadPlan) signPart(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, request api.ObjectSignRequest) (bucketDownloadPartGrant, error) {
	if p.proofs == nil {
		signed, err := signBucketDownload(ctx, c, o, request)
		return bucketDownloadPartGrant{ObjectSignedRequest: signed, reusable: request.PartResumeRange == nil}, err
	}
	request.ExpiresIn = bucketDownloadURLTTL
	sign := func(proof string) (bucketDownloadPartGrant, error) {
		signed, err := p.proofs.client.SignPlannedBucketObjectPart(ctx, o.app, o.bucket, request, proof)
		var problem *api.APIError
		if errors.As(err, &problem) && problem.Problem.Code == "object_download_plan_unavailable" {
			// A different API host can sign after checking the part at the provider.
			signed, err = c.SignBucketObject(ctx, o.app, o.bucket, request)
			return bucketDownloadPartGrant{ObjectSignedRequest: signed, reusable: request.PartResumeRange == nil}, err
		}
		return bucketDownloadPartGrant{ObjectSignedRequest: signed}, err
	}
	return retryBucketTransferSigning(ctx, p.signingSlot, func() (bucketDownloadPartGrant, error) {
		proof, err := p.partProof(ctx, o, *request.PartNumber, "")
		if err != nil {
			return bucketDownloadPartGrant{}, err
		}
		signed, err := sign(proof)
		var problem *api.APIError
		if !errors.As(err, &problem) || problem.Problem.Code != api.ObjectDownloadPlanExpiredCode {
			return signed, err
		}
		proof, err = p.partProof(ctx, o, *request.PartNumber, proof)
		if err != nil {
			return bucketDownloadPartGrant{}, err
		}
		return sign(proof)
	})
}
