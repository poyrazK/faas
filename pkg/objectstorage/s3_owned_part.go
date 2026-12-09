package objectstorage

import (
	"context"
	"encoding/hex"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
)

func SupportsOwnedMultipartPartProof(provider Provider) bool {
	p, ok := provider.(*S3)
	return ok && p.ownedNodeReceipts
}

func ProveOwnedMultipartPart(ctx context.Context, provider Provider, request objectrecovery.MultipartPart) (objectrecovery.MultipartPartProof, error) {
	return resolveOwnedMultipartPart(ctx, provider, request, time.Time{})
}

func CancelOwnedMultipartPart(ctx context.Context, provider Provider, request objectrecovery.MultipartPartCancellation) (objectrecovery.MultipartPartProof, error) {
	if request.ExpiresAt.IsZero() {
		return objectrecovery.MultipartPartProof{}, ErrInvalid
	}
	return resolveOwnedMultipartPart(ctx, provider, request.MultipartPart, request.ExpiresAt)
}

func resolveOwnedMultipartPart(ctx context.Context, provider Provider, request objectrecovery.MultipartPart, expiry time.Time) (objectrecovery.MultipartPartProof, error) {
	if !SupportsOwnedMultipartPartProof(provider) || !objectrecovery.ValidPartAttempt(request.AttemptID) || !ValidKey(request.Key) ||
		request.UploadID != ownedMultipartID(request.ReceiptID) || request.PartNumber < 1 || request.PartNumber > api.MaxMultipartParts {
		return objectrecovery.MultipartPartProof{}, ErrConfiguration
	}
	ctx, cancel := context.WithTimeout(ctx, api.ObjectNodeReplicaWaitTimeout+api.ObjectNodeRecoveryAckTimeout)
	defer cancel()
	operation, input := objectrecovery.ProveMultipartPart, any(request)
	if !expiry.IsZero() {
		operation, input = objectrecovery.CancelMultipartPart, objectrecovery.MultipartPartCancellation{MultipartPart: request, ExpiresAt: expiry.UTC()}
	}
	var proof objectrecovery.MultipartPartProof
	if err := provider.(*S3).ownedRecoveryRequest(ctx, operation, input, &proof, api.ObjectNodeRecoveryRequestMaxBytes); err != nil {
		return objectrecovery.MultipartPartProof{}, err
	}
	generation, generationErr := uuid.Parse(proof.Generation)
	if proof.Version != 1 || proof.MultipartPart != request || generationErr != nil || generation == uuid.Nil || generation.String() != proof.Generation {
		return objectrecovery.MultipartPartProof{}, ErrUnavailable
	}
	if proof.Cancelled {
		if expiry.IsZero() || proof.Size != 0 || proof.SHA256 != "" || proof.ETag != "" || proof.CopySource != nil {
			return objectrecovery.MultipartPartProof{}, ErrUnavailable
		}
		return proof, nil
	}
	sum, hashErr := hex.DecodeString(proof.SHA256)
	if proof.Size < 1 || proof.Size > api.MaxObjectSinglePutBytes || hashErr != nil || len(sum) != 32 || strings.ToLower(proof.SHA256) != proof.SHA256 || !validUploadETag(proof.ETag) {
		return objectrecovery.MultipartPartProof{}, ErrUnavailable
	}
	if source := proof.CopySource; source != nil && (!objectrecovery.ValidPartAttempt(source.ObjectID) ||
		!ValidKey(source.Key) || source.Size != proof.Size || source.First < 0 || source.First > api.MaxObjectUploadBytes-proof.Size ||
		source.Bucket == "" && source.BucketGeneration != "" || source.Bucket != "" && !objectrecovery.ValidPartAttempt(source.BucketGeneration)) {
		return objectrecovery.MultipartPartProof{}, ErrUnavailable
	}
	return proof, nil
}
