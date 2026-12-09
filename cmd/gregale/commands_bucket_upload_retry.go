package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
)

const (
	bucketUploadPartAttempts = 3
	bucketUploadRetryWindow  = 30 * time.Second
)

func transferBucketUploadPart(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, u api.ObjectMultipartUpload, part int32, staged *os.File, size int64, fingerprint string) (string, error) {
	var request api.ObjectMultipartPartSignRequest
	if u.ChecksumAlgorithm != "" {
		request.ChecksumSHA256 = bucketUploadPartSHA256(fingerprint)
	}
	var retryUntil time.Time
	for attempt := 1; ; attempt++ {
		signed, err := signBucketUploadPart(ctx, c, o, u.ID, part, request)
		if err != nil {
			return "", err
		}
		if !retryUntil.IsZero() && !time.Now().Before(retryUntil) {
			return "", fmt.Errorf("multipart part %d remains throttled; resume the same upload", part)
		}
		response, err := sendBucketCapability(ctx, signed, http.MethodPut, io.NewSectionReader(staged, 0, size), size, "gzip")
		if err != nil {
			if request.ChecksumSHA256 != "" && ctx.Err() == nil && errors.Is(err, errBucketCapabilityInterrupted) {
				return recoverBucketUploadPart(ctx, c, o, u, part, size, request.ChecksumSHA256)
			}
			return "", err
		}
		_ = response.Body.Close()
		now := time.Now()
		retryAfter, throttled := bucketUploadPartRetryAfter(response, now)
		if !throttled {
			return acknowledgeBucketUploadPart(response, part, request.ChecksumSHA256)
		}
		if retryUntil.IsZero() {
			retryUntil = now.Add(bucketUploadRetryWindow)
			if deadline, ok := ctx.Deadline(); ok && deadline.Before(retryUntil) {
				retryUntil = deadline
			}
		}
		delay := max(retryAfter, 200*time.Millisecond*time.Duration(1<<(attempt-1)))
		delay += rand.N(min(delay/4, 250*time.Millisecond))
		if attempt >= bucketUploadPartAttempts || !now.Add(delay).Before(retryUntil) {
			return "", fmt.Errorf("multipart part %d remains throttled; resume the same upload", part)
		}
		if err := waitBucketTransfer(ctx, delay); err != nil {
			return "", err
		}
		if !time.Now().Before(retryUntil) {
			return "", fmt.Errorf("multipart part %d remains throttled; resume the same upload", part)
		}
	}
}

func signBucketUploadPart(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, id string, part int32, request api.ObjectMultipartPartSignRequest) (api.ObjectSignedRequest, error) {
	signed, err := retryBucketTransferSigning(ctx, nil, func() (api.ObjectSignedRequest, error) {
		return c.SignObjectMultipartPart(ctx, o.app, o.bucket, id, int(part), request)
	})
	if err != nil || request.ChecksumSHA256 == "" {
		return signed, err
	}
	headers := make(http.Header)
	for name, value := range signed.Headers {
		if strings.EqualFold(name, bucketUploadSHA256Header) {
			headers.Add(name, value)
		}
	}
	if !bucketPartHeaderMatches(headers, bucketUploadSHA256Header, request.ChecksumSHA256) {
		return api.ObjectSignedRequest{}, fmt.Errorf("signed checksum for part %d differs from the staged bytes", part)
	}
	return signed, nil
}

func acknowledgeBucketUploadPart(response *http.Response, part int32, checksum string) (string, error) {
	if err := checkBucketCapabilityResponse(response, http.MethodPut); err != nil {
		return "", err
	}
	etag, err := bucketTransferETag(response)
	if err != nil {
		return "", err
	}
	if checksum != "" && !bucketPartHeaderMatches(response.Header, bucketUploadSHA256Header, checksum) {
		return "", fmt.Errorf("checksum acknowledgment for part %d is missing or differs from the staged bytes; resume to check storage", part)
	}
	return etag, nil
}

func bucketUploadPartRetryAfter(response *http.Response, now time.Time) (time.Duration, bool) {
	if response.StatusCode != http.StatusServiceUnavailable || !bucketPartHeaderMatches(response.Header, objectstorage.MultipartPartRetryHeader, objectstorage.MultipartPartRetryBeforeWrite) {
		return 0, false
	}
	values := response.Header.Values("Retry-After")
	if len(values) == 0 {
		return 0, true
	}
	if len(values) != 1 {
		return 0, false
	}
	value := strings.TrimSpace(values[0])
	if seconds, err := strconv.ParseUint(value, 10, 64); err == nil {
		return time.Duration(min(seconds, uint64(bucketUploadRetryWindow/time.Second))) * time.Second, true
	}
	if at, err := http.ParseTime(value); err == nil {
		return min(max(0, at.Sub(now)), bucketUploadRetryWindow), true
	}
	return 0, false
}

func recoverBucketUploadPart(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, u api.ObjectMultipartUpload, part int32, size int64, checksum string) (string, error) {
	// List at most one part after the preceding number. An absent part does
	// not establish that the original PUT can no longer commit.
	page, err := c.ListObjectMultipartParts(ctx, o.app, o.bucket, u.ID, int(part-1), 1)
	if err != nil {
		return "", fmt.Errorf("could not confirm multipart part %d; resume the same upload: %w", part, err)
	}
	if len(page.Items) != 1 || page.Items[0].PartNumber != part {
		return "", fmt.Errorf("multipart part %d could not be confirmed; resume the same upload: %w", part, errBucketCapabilityInterrupted)
	}
	stored := page.Items[0]
	if stored.SizeBytes != size || stored.ChecksumSHA256 != checksum || !validBucketPartETag(stored.ETag) ||
		page.NextPartNumberMarker != 0 && (page.NextPartNumberMarker != part || part >= u.PartCount) {
		return "", fmt.Errorf("storage returned invalid confirmation for multipart part %d; inspect the upload session", part)
	}
	return stored.ETag, nil
}
