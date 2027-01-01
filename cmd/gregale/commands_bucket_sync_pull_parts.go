package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
)

type bucketSyncPullParts struct {
	LayoutSHA256 string                             `json:"layout_sha256"`
	Completed    []byte                             `json:"completed"`
	Prefixes     map[int32]bucketDownloadPartPrefix `json:"prefixes,omitempty"`
}

type bucketSyncPullPreparation struct {
	stage     string
	plan      bucketDownloadPlan
	layout    string
	info      os.FileInfo
	markers   []byte
	prefixes  map[int32]bucketDownloadPartPrefix
	verified  []byte
	confirmed int64
	partial   int64
}

func (p *bucketSyncPullParts) valid() bool {
	for number, prefix := range p.Prefixes {
		if number < 1 || int(number) > len(p.Completed) || p.Completed[number-1] != 0 || !prefix.valid(api.MaxObjectUploadBytes) {
			return false
		}
	}
	return validBucketFileHash(p.LayoutSHA256) && len(p.Completed) > 0 && len(p.Completed) <= api.MaxMultipartParts &&
		len(p.Prefixes) <= 1 && !slices.ContainsFunc(p.Completed, func(marker byte) bool { return marker > 1 })
}

func (p *bucketSyncPullParts) matches(layout string, plan bucketDownloadPlan) bool {
	return p.LayoutSHA256 == layout && len(p.Completed) == len(plan.Manifest.Parts)
}

func bucketSyncPullReadError(err error) error {
	var problem *api.APIError
	if errors.Is(err, errBucketDownloadObjectChanged) || errors.Is(err, errBucketDownloadLayoutChanged) ||
		bucketSyncWriteConflict(err) || errors.As(err, &problem) && problem.Problem.Status == http.StatusNotFound {
		return errBucketSyncPullRemote
	}
	return err
}

func bucketSyncPullPartsUnavailable(err error) bool {
	return bucketDownloadPlanUnavailable(err) || objectStorageUnsupported(err)
}

// objectStorageUnsupported reports an operation the bucket's storage service
// does not offer.
func objectStorageUnsupported(err error) bool {
	var problem *api.APIError
	return errors.As(err, &problem) && problem.Problem.Code == "object_storage_unsupported"
}

func planBucketSyncPullParts(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, entry bucketSyncEntry, progress *bucketSyncFileProgress) (bucketDownloadPlan, string, error) {
	client, ok := c.(bucketDownloadPlanClient)
	// An S3 object with multiple nonempty parts must exceed the minimum
	// nonfinal part size. Small files can use a single guarded GET.
	if !ok || entry.Remote.SizeBytes <= api.MinMultipartPartBytes {
		return bucketDownloadPlan{}, "", nil
	}
	progress.update("checking_layout", 0)
	planned, err := fetchBucketDownloadPlan(ctx, client, o, entry.Remote.ETag)
	if err != nil {
		if bucketSyncPullPartsUnavailable(err) {
			return bucketDownloadPlan{}, "", nil
		}
		return bucketDownloadPlan{}, "", bucketSyncPullReadError(err)
	}
	if planned.SizeBytes != entry.Remote.SizeBytes {
		return bucketDownloadPlan{}, "", errBucketSyncPullRemote
	}
	download := bucketDownloadPlanFromProofs(client, planned)
	// This binds completion markers to offsets, part checksums and identity.
	// The serialized plan excludes expiring proofs and signed URLs.
	encoded, err := json.Marshal(download)
	if err != nil {
		return bucketDownloadPlan{}, "", err
	}
	digest := sha256.Sum256(encoded)
	return download, hex.EncodeToString(digest[:]), nil
}

func recheckBucketSyncPullPlan(ctx context.Context, o bucketTransferOptions, download bucketDownloadPlan, progress *bucketSyncFileProgress) error {
	progress.update("checking_layout", download.Size)
	planned, err := fetchBucketDownloadPlan(ctx, download.proofs.client, o, download.ETag)
	if bucketSyncPullPartsUnavailable(err) {
		return err
	}
	if err != nil {
		return bucketSyncPullReadError(err)
	}
	if !download.matchesLayout(planned.SizeBytes, &planned.Manifest) {
		return errBucketSyncPullRemote
	}
	return nil
}

func prepareBucketSyncPullStage(ctx context.Context, file *os.File, saved bucketSyncEntryCheckpoint, plan bucketDownloadPlan, layout string, previous *bucketSyncPullPreparation, progress *bucketSyncFileProgress) (*bucketSyncPullPreparation, error) {
	before, err := file.Stat()
	if err != nil {
		return nil, err
	}
	parts := saved.PullParts
	if previous != nil && sameBucketSyncStage(previous.info, before) &&
		slices.Equal(previous.markers, parts.Completed) && maps.Equal(previous.prefixes, parts.Prefixes) {
		copy(parts.Completed, previous.verified)
		return previous, nil
	}
	prepared := &bucketSyncPullPreparation{
		stage: saved.PullStage, plan: plan, layout: layout,
		markers: slices.Clone(parts.Completed), prefixes: maps.Clone(parts.Prefixes),
	}
	prepared.confirmed, prepared.partial, err = verifyBucketSyncPullParts(ctx, file, plan, parts.Completed, parts.Prefixes, progress)
	if err != nil {
		return nil, err
	}
	after, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if sameBucketSyncStage(before, after) {
		prepared.info, prepared.verified = after, slices.Clone(parts.Completed)
	}
	return prepared, nil
}

func verifyBucketSyncPullParts(ctx context.Context, file io.ReaderAt, plan bucketDownloadPlan, markers []byte, prefixes map[int32]bucketDownloadPartPrefix, progress *bucketSyncFileProgress) (completed, partial int64, err error) {
	progress.update("verifying", 0)
	for i, work := range bucketDownloadWorkParts(plan) {
		if markers[i] == 1 {
			verified, err := verifyBucketDownloadPart(ctx, file, work, nil)
			if err != nil {
				return 0, 0, err
			}
			if verified {
				completed += work.part.SizeBytes
				progress.update("verifying", completed+partial)
			} else {
				markers[i] = 0
			}
			continue
		}
		prefix := prefixes[work.part.PartNumber]
		if plan.partRangeRetries && prefix.valid(work.part.SizeBytes) {
			work.prefix = prefix
			saved := bucketPartDownloadProgress{digest: sha256.New()}
			if err := saved.restorePrefix(ctx, file, work); err != nil {
				return 0, 0, err
			}
			partial += saved.received
			progress.update("verifying", completed+partial)
		}
	}
	return completed, partial, nil
}

func downloadBucketSyncPullParts(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, file bucketSyncPullStage, plan bucketDownloadPlan, checkpoint string, saved bucketSyncEntryCheckpoint, confirmed int64, progress *bucketSyncFileProgress) (string, error) {
	parts := bucketDownloadWorkParts(plan)
	markers := saved.PullParts.Completed
	completed := make([]bool, len(parts))
	for i, marker := range markers {
		completed[i] = marker == 1
	}
	// Sync the stage before marking completed parts. Sync apply already
	// bounds file concurrency, so each file uses one part worker.
	writer := newBucketDownloadCheckpointWriter(file, o.parallel)
	if saved.PullParts.Prefixes != nil {
		writer.parts = saved.PullParts.Prefixes
	}
	if plan.partRangeRetries {
		plan.partial = writer
	}
	// There is one part worker per restore file and one retained prefix.
	writer.keepLastPrefix = true
	writer.writeState = func(numbers []int32, prefixes map[int32]bucketDownloadPartPrefix) error {
		// The same checkpoint records both forms of progress, so completing a
		// part also clears its saved prefix in the same write.
		for _, number := range numbers {
			markers[number-1] = 1
		}
		saved.PullParts.Prefixes = prefixes
		if err := writeBucketSyncCheckpoint(checkpoint, saved); err != nil {
			return err
		}
		for _, number := range numbers {
			confirmed += parts[number-1].part.SizeBytes
		}
		progress.update("downloading", confirmed)
		return nil
	}
	if err := transferBucketParts(ctx, c, o, file, plan, completed, writer.complete); err != nil {
		return "", bucketSyncPullReadError(err)
	}
	if err := file.Truncate(plan.Size); err != nil {
		return "", err
	}
	whole := sha256.New()
	progress.update("verifying", confirmed)
	for _, part := range parts {
		verified, err := verifyBucketDownloadPart(ctx, file, part, whole)
		if err != nil {
			return "", err
		}
		if !verified {
			return "", errors.New("staged download differs from its verified multipart layout")
		}
	}
	return hex.EncodeToString(whole.Sum(nil)), nil
}
