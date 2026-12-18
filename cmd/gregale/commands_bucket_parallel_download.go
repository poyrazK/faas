package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"hash"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"golang.org/x/sync/errgroup"
)

const (
	bucketDownloadMaxWorkers         = api.MaxObjectDownloadPartBatch
	bucketDownloadAttempts           = 3
	bucketDownloadURLTTL             = 60               // Each signed request is opened immediately.
	bucketDownloadSigningRetryBudget = 65 * time.Second // Allow abandoned download URLs to expire.
	bucketDownloadSigningMaxBackoff  = 2 * time.Second
)

type bucketDownloadPlan struct {
	ETag             string                               `json:"etag"`
	Size             int64                                `json:"size_bytes"`
	Manifest         *api.ObjectMultipartDownloadChecksum `json:"manifest"`
	proofs           *bucketDownloadProofCache
	signingSlot      chan struct{}
	partRangeRetries bool
	partial          *bucketDownloadCheckpointWriter
}

func planBucketDownload(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, expectedETag string) (bucketDownloadPlan, error) {
	if client, ok := c.(bucketDownloadPlanClient); ok {
		planned, err := fetchBucketDownloadPlan(ctx, client, o, expectedETag)
		if err == nil {
			return bucketDownloadPlanFromProofs(client, planned), nil
		}
		if !bucketDownloadPlanUnavailable(err) {
			return bucketDownloadPlan{}, err
		}
	}
	etag, size, err := headBucketDownload(ctx, c, o)
	if err != nil {
		return bucketDownloadPlan{}, err
	}
	if expectedETag != "" && etag != expectedETag {
		return bucketDownloadPlan{}, errBucketDownloadObjectChanged
	}
	request := api.ObjectSignRequest{Method: http.MethodGet, Key: o.key, VersionID: o.versionID, ChecksumMode: "ENABLED", VerifyMultipart: true}
	if o.versionID == "" {
		request.IfMatch = etag
	}
	signed, err := signBucketDownload(ctx, c, o, request)
	if err != nil {
		return bucketDownloadPlan{}, err
	}
	// The control API verifies the manifest while issuing this capability.
	// Only the independent part capabilities are redeemed for data.
	if !validBucketDownloadManifest(signed.MultipartChecksum, size) {
		return bucketDownloadPlan{}, errors.New("parallel download requires a verified SHA-256 multipart layout covering the object")
	}
	return bucketDownloadPlan{ETag: etag, Size: size, Manifest: signed.MultipartChecksum}, nil
}

func downloadBucketParts(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, file *os.File) (bucketTransferResult, error) {
	plan, err := planBucketDownload(ctx, c, o, "")
	if err != nil {
		return bucketTransferResult{}, err
	}
	if err := transferBucketParts(ctx, c, o, file, plan, nil, nil); err != nil {
		return bucketTransferResult{}, err
	}
	return bucketTransferResult{Bytes: plan.Size, ETag: plan.ETag, VersionID: o.versionID}, nil
}

type bucketDownloadWorkPart struct {
	part   api.ObjectMultipartDownloadPart
	offset int64
	prefix bucketDownloadPartPrefix
}

// Snapshot the saved prefixes before any transfer worker updates them.
func bucketDownloadWorkParts(plan bucketDownloadPlan) []bucketDownloadWorkPart {
	parts := make([]bucketDownloadWorkPart, 0, len(plan.Manifest.Parts))
	var offset int64
	for _, part := range plan.Manifest.Parts {
		parts = append(parts, bucketDownloadWorkPart{part: part, offset: offset, prefix: plan.partial.prefix(part)})
		offset += part.SizeBytes
	}
	return parts
}

// Only the transfer scheduler mutates the queue. The verifier supplies
// repairs through its channel after finishing all reads of those parts.
type bucketDownloadQueue struct {
	ranges  []bucketDownloadWorkPart
	whole   []bucketDownloadWorkPart
	repairs <-chan bucketDownloadWorkPart
}

func (q *bucketDownloadQueue) add(work bucketDownloadWorkPart) {
	if work.prefix.Size != 0 {
		q.ranges = append(q.ranges, work)
	} else {
		q.whole = append(q.whole, work)
	}
}

func (q *bucketDownloadQueue) len() int {
	return len(q.ranges) + len(q.whole)
}

func (q *bucketDownloadQueue) acceptRepair(work bucketDownloadWorkPart, ok bool) {
	if ok {
		q.add(work)
	} else {
		q.repairs = nil
	}
}

type bucketDownloadPartFile interface {
	io.ReaderAt
	io.WriterAt
}

func transferBucketParts(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, file bucketDownloadPartFile, plan bucketDownloadPlan, completed []bool, markComplete func(int32) error) error {
	var queue bucketDownloadQueue
	for i, work := range bucketDownloadWorkParts(plan) {
		if completed == nil || !completed[i] {
			queue.add(work)
		}
	}
	return transferBucketDownloadQueue(ctx, c, o, file, plan, &queue, markComplete)
}

func transferBucketDownloadQueue(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, file bucketDownloadPartFile, plan bucketDownloadPlan, queue *bucketDownloadQueue, markComplete func(int32) error) error {
	if plan.proofs != nil && o.parallel > 1 && (queue.len() > 1 || queue.repairs != nil) {
		if client, ok := plan.proofs.client.(bucketDownloadBatchClient); ok {
			if err := transferBucketPartBatches(ctx, c, client, o, file, plan, queue, markComplete); err != nil {
				return err
			}
		}
	}
	return transferBucketPartsIndividually(ctx, c, o, file, plan, queue, markComplete)
}

func transferBucketPartsIndividually(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, file bucketDownloadPartFile, plan bucketDownloadPlan, queue *bucketDownloadQueue, markComplete func(int32) error) error {
	group, partCtx := errgroup.WithContext(ctx)
	group.SetLimit(o.parallel)
	for partCtx.Err() == nil && (queue.len() != 0 || queue.repairs != nil) {
		if queue.len() == 0 {
			select {
			case work, ok := <-queue.repairs:
				queue.acceptRepair(work, ok)
			case <-partCtx.Done():
			}
			continue
		}
		var work bucketDownloadWorkPart
		if len(queue.ranges) != 0 {
			work, queue.ranges = queue.ranges[0], queue.ranges[1:]
		} else {
			work, queue.whole = queue.whole[0], queue.whole[1:]
		}
		group.Go(func() error {
			return downloadAndMarkBucketPart(partCtx, c, o, file, plan, work, api.ObjectSignedRequest{}, markComplete)
		})
	}
	if err := group.Wait(); err != nil {
		return err
	}
	return ctx.Err()
}

func downloadAndMarkBucketPart(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, file bucketDownloadPartFile, plan bucketDownloadPlan, work bucketDownloadWorkPart, grant api.ObjectSignedRequest, markComplete func(int32) error) error {
	if err := downloadBucketPart(ctx, c, o, file, plan, work, grant); err != nil {
		return err
	}
	if markComplete != nil {
		return markComplete(work.part.PartNumber)
	}
	return nil
}

func openBucketDownloadHead(ctx context.Context, c bucketTransferClient, o bucketTransferOptions) (*http.Response, error) {
	signed, err := signBucketDownload(ctx, c, o, api.ObjectSignRequest{Method: http.MethodHead, Key: o.key, VersionID: o.versionID})
	if err != nil {
		return nil, err
	}
	return sendBucketCapability(ctx, signed, http.MethodHead, nil, 0, "identity")
}

func headBucketDownload(ctx context.Context, c bucketTransferClient, o bucketTransferOptions) (string, int64, error) {
	response, err := openBucketDownloadHead(ctx, c, o)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		if o.versionID != "" && (response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusMethodNotAllowed) {
			return "", 0, errors.New("the selected object version is unavailable")
		}
		return "", 0, fmt.Errorf("could not inspect the object (HTTP %d)", response.StatusCode)
	}
	if !bucketDownloadVersionMatches(response, o.versionID) {
		return "", 0, errors.New("parallel download received a different object version")
	}
	etag, err := bucketTransferETag(response)
	pinned := api.ObjectSignRequest{Method: http.MethodGet, IfMatch: etag, ChecksumMode: "ENABLED"}
	if err != nil || !pinned.ValidSignedChecksumRead() || response.ContentLength <= 0 || response.ContentLength > api.MaxObjectUploadBytes {
		return "", 0, errors.New("parallel download requires the selected object's quoted ETag and size")
	}
	return etag, response.ContentLength, nil
}

func validBucketDownloadManifest(manifest *api.ObjectMultipartDownloadChecksum, size int64) bool {
	if manifest == nil || len(manifest.Parts) == 0 || len(manifest.Parts) > api.MaxMultipartParts {
		return false
	}
	parts := make([]objectchecksum.Part, 0, len(manifest.Parts))
	var total int64
	for _, part := range manifest.Parts {
		if part.SizeBytes < 1 || part.SizeBytes > size-total {
			return false
		}
		total += part.SizeBytes
		parts = append(parts, objectchecksum.Part{Number: part.PartNumber, Size: part.SizeBytes, Value: part.ChecksumSHA256})
	}
	checksum, err := objectchecksum.Build(objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}, parts)
	return err == nil && total == size && checksum.Value == manifest.ChecksumSHA256
}

func signBucketDownload(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, request api.ObjectSignRequest) (api.ObjectSignedRequest, error) {
	if err := ctx.Err(); err != nil {
		return api.ObjectSignedRequest{}, err
	}
	request.ExpiresIn = bucketDownloadURLTTL
	return retryBucketTransferSigning(ctx, nil, func() (api.ObjectSignedRequest, error) {
		return c.SignBucketObject(ctx, o.app, o.bucket, request)
	})
}

func retryBucketTransferSigning[T any](ctx context.Context, slot chan struct{}, sign func() (T, error)) (T, error) {
	backoff := 100 * time.Millisecond
	var retryUntil time.Time
	for {
		signed, err := attemptBucketDownloadSigning(ctx, slot, sign)
		var problem *api.APIError
		if !errors.As(err, &problem) || problem.Problem.Status != http.StatusConflict || problem.Problem.LimitKind != "active_url_capabilities" {
			return signed, err
		}
		if err := ctx.Err(); err != nil {
			return signed, err
		}
		if retryUntil.IsZero() {
			retryUntil = time.Now().Add(bucketDownloadSigningRetryBudget)
		}
		delay := backoff
		if hint := problem.Problem.RetryAfterSeconds; hint != nil && *hint > 0 {
			if *hint > int64(bucketDownloadSigningRetryBudget/time.Second) {
				return signed, err
			}
			delay = max(delay, time.Duration(*hint)*time.Second)
		}
		// Jitter spreads out clients without retrying sooner than the server hint.
		delay += rand.N(min(delay/4, 500*time.Millisecond))
		if delay >= time.Until(retryUntil) {
			return signed, err
		}
		if err := waitBucketTransfer(ctx, delay); err != nil {
			return signed, err
		}
		if !time.Now().Before(retryUntil) {
			return signed, err
		}
		backoff = min(2*backoff, bucketDownloadSigningMaxBackoff)
	}
}

func attemptBucketDownloadSigning[T any](ctx context.Context, slot chan struct{}, sign func() (T, error)) (T, error) {
	if slot != nil {
		select {
		case slot <- struct{}{}:
			defer func() { <-slot }()
		case <-ctx.Done():
			var zero T
			return zero, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, err
	}
	return sign()
}

func downloadBucketPart(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, file bucketDownloadPartFile, plan bucketDownloadPlan, work bucketDownloadWorkPart, signed api.ObjectSignedRequest) error {
	progress := bucketPartDownloadProgress{digest: sha256.New(), checkpoint: plan.partial}
	grant := bucketDownloadPartGrant{ObjectSignedRequest: signed}
	part := work.part
	if err := progress.restorePrefix(ctx, file, work); err != nil {
		return fmt.Errorf("download part %d: %w", part.PartNumber, err)
	}
	resumable := plan.partRangeRetries
	for attempt := 1; ; attempt++ {
		if grant.URL != "" && !grant.ExpiresAt.After(time.Now()) {
			grant = bucketDownloadPartGrant{}
		}
		if !resumable || grant.reusable {
			progress.reset()
		}
		replayingGrant := attempt > 1 && grant.URL != ""
		retry, err := downloadBucketPartAttempt(ctx, c, o, file, plan, part, work.offset, &progress, &grant)
		if replayingGrant && errors.Is(err, errBucketPartForbidden) {
			// The original request may have claimed the single-use grant.
			grant = bucketDownloadPartGrant{}
			retry, err = downloadBucketPartAttempt(ctx, c, o, file, plan, part, work.offset, &progress, &grant)
		}
		if errors.Is(err, errBucketPartRangeUnsupported) {
			resumable = false
			progress.checkpoint = nil
			progress.reset()
			grant = bucketDownloadPartGrant{}
			retry, err = downloadBucketPartAttempt(ctx, c, o, file, plan, part, work.offset, &progress, &grant)
		}
		// A reusable full-part grant can restart the part without another slot.
		reuseAfterShortBody := grant.reusable && errors.Is(err, errBucketPartInterrupted)
		if !reuseAfterShortBody && !errors.Is(err, errBucketCapabilityInterrupted) && !errors.Is(err, errBucketPartTemporary) {
			grant = bucketDownloadPartGrant{}
		}
		if err == nil {
			return nil
		}
		if !retry || attempt == bucketDownloadAttempts {
			return fmt.Errorf("download part %d: %w", part.PartNumber, err)
		}
		if err := waitBucketTransfer(ctx, time.Second); err != nil {
			return err
		}
	}
}

var (
	errBucketPartRangeUnsupported = errors.New("part range reads are unavailable")
	errBucketPartTemporary        = errors.New("temporary transfer failure")
	errBucketPartForbidden        = errors.New("part transfer rejected (HTTP 403)")
	errBucketPartInterrupted      = errors.New("part transfer interrupted")
)

type bucketPartDownloadProgress struct {
	received   int64
	digest     hash.Hash
	checkpoint *bucketDownloadCheckpointWriter
}

func (p *bucketPartDownloadProgress) reset() {
	p.received = 0
	p.digest.Reset()
}

func downloadBucketPartAttempt(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, file io.WriterAt, plan bucketDownloadPlan, part api.ObjectMultipartDownloadPart, offset int64, progress *bucketPartDownloadProgress, grant *bucketDownloadPartGrant) (bool, error) {
	resuming := progress.received != 0
	remaining := part.SizeBytes - progress.received
	interval := api.ObjectDownloadPartResumeRange{Start: offset + progress.received, End: offset + part.SizeBytes - 1}
	if grant.URL == "" {
		request := api.ObjectSignRequest{Method: http.MethodGet, Key: o.key, PartNumber: &part.PartNumber, VersionID: o.versionID}
		if o.versionID == "" {
			request.IfMatch, request.ChecksumMode = plan.ETag, "ENABLED"
		}
		if resuming {
			request.PartResumeRange, request.ChecksumMode = &interval, ""
		}
		signed, err := plan.signPart(ctx, c, o, request)
		if err != nil {
			var problem *api.APIError
			if resuming && errors.As(err, &problem) && problem.Problem.Code == "object_storage_unsupported" {
				return false, errBucketPartRangeUnsupported
			}
			return false, err
		}
		*grant = signed
	}
	response, err := sendBucketCapability(ctx, grant.ObjectSignedRequest, http.MethodGet, nil, 0, "identity")
	if err != nil {
		return errors.Is(err, errBucketCapabilityInterrupted) || errors.Is(err, errBucketCapabilityExpired), err
	}
	defer func() { _ = response.Body.Close() }()
	switch response.StatusCode {
	case http.StatusPartialContent:
	case http.StatusForbidden:
		// The URL can expire in flight even on its first request.
		return !grant.ExpiresAt.After(time.Now()), errBucketPartForbidden
	case http.StatusPreconditionFailed, http.StatusNotFound:
		return false, errBucketDownloadObjectChanged
	case http.StatusMethodNotAllowed:
		if o.versionID != "" {
			return false, errBucketDownloadObjectChanged
		}
		return false, fmt.Errorf("part transfer rejected (HTTP %d)", response.StatusCode)
	case http.StatusRequestTimeout, http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true, fmt.Errorf("%w (HTTP %d)", errBucketPartTemporary, response.StatusCode)
	case http.StatusNotImplemented:
		if resuming {
			return false, errBucketPartRangeUnsupported
		}
		return false, fmt.Errorf("part transfer rejected (HTTP %d)", response.StatusCode)
	default:
		return false, fmt.Errorf("part transfer rejected (HTTP %d)", response.StatusCode)
	}
	if !bucketPartHeaderMatches(response.Header, "ETag", plan.ETag) || !bucketDownloadVersionMatches(response, o.versionID) {
		return false, fmt.Errorf("part response differs from the verified layout: %w", errBucketDownloadObjectChanged)
	}
	if response.Uncompressed || response.ContentLength != remaining ||
		!bucketPartHeaderMatches(response.Header, "Content-Range", interval.ContentRangeHeader(plan.Size)) {
		return false, errors.New("part response differs from the verified layout")
	}
	if !resuming && (!bucketPartHeaderMatches(response.Header, "X-Amz-Mp-Parts-Count", strconv.Itoa(len(plan.Manifest.Parts))) ||
		o.versionID == "" && !bucketPartHeaderMatches(response.Header, "X-Amz-Checksum-Sha256", part.ChecksumSHA256)) {
		return false, errors.New("part response differs from the verified layout")
	}
	writer := io.MultiWriter(io.NewOffsetWriter(file, interval.Start), progress.digest)
	for progress.received < part.SizeBytes {
		end := part.SizeBytes
		if progress.checkpoint != nil {
			next := (progress.received/bucketDownloadCheckpointInterval + 1) * bucketDownloadCheckpointInterval
			end = min(next, end)
		}
		written, err := io.CopyN(writer, response.Body, end-progress.received)
		progress.received += written
		if err != nil {
			var diskError *os.PathError
			if errors.As(err, &diskError) || errors.Is(err, io.ErrShortWrite) {
				return false, fmt.Errorf("write staged file: %w", err)
			}
			return true, errBucketPartInterrupted
		}
		if end < part.SizeBytes {
			prefix := bucketDownloadPartPrefix{Size: end, SHA256: base64.StdEncoding.EncodeToString(progress.digest.Sum(nil))}
			if err := progress.checkpoint.save(part.PartNumber, prefix); err != nil {
				return false, fmt.Errorf("save download prefix: %w", err)
			}
		}
	}
	if base64.StdEncoding.EncodeToString(progress.digest.Sum(nil)) != part.ChecksumSHA256 {
		err := errors.New("part SHA-256 does not match the verified layout")
		return false, errors.Join(err, plan.partial.forget(part.PartNumber))
	}
	return false, nil
}

func bucketDownloadVersionMatches(response *http.Response, expected string) bool {
	version, err := bucketTransferVersion(response, expected)
	return err == nil && version == expected
}

func bucketPartHeaderMatches(header http.Header, name, expected string) bool {
	values := header.Values(name)
	return len(values) == 1 && values[0] == expected
}

func waitBucketTransfer(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
