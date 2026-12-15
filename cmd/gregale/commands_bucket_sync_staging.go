package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"

	"github.com/onebox-faas/faas/pkg/api"
	"golang.org/x/sync/semaphore"
)

const bucketSyncStagingBudgetExceeded = "staging_budget_exceeded"

type bucketStagingLimitError struct {
	required int64
	allowed  int64
}

func (e bucketStagingLimitError) Error() string {
	return fmt.Sprintf("upload staging requires %d bytes. The staging allowance for this file is %d bytes", e.required, e.allowed)
}

func parseBucketSyncByteCount(value string) (int64, error) {
	number := strings.ToUpper(strings.TrimSpace(value))
	unit := int64(1)
	for _, suffix := range []struct {
		name  string
		bytes int64
	}{{"TIB", 1 << 40}, {"GIB", 1 << 30}, {"MIB", 1 << 20}, {"KIB", 1 << 10}, {"B", 1}} {
		if prefix, ok := strings.CutSuffix(number, suffix.name); ok {
			number, unit = strings.TrimSpace(prefix), suffix.bytes
			break
		}
	}
	count, err := strconv.ParseInt(number, 10, 64)
	if err != nil || count <= 0 || count > math.MaxInt64/unit {
		return 0, errors.New("must be a positive byte count such as 8192 or 8GiB")
	}
	return count * unit, nil
}

type bucketSyncStagingBudget struct {
	limit           int64
	space           *semaphore.Weighted
	catalog         func() (api.ObjectBucketList, error)
	streamMultipart bool
	restoreSpace    *bucketSyncRestoreSpaceBudget
}

func newBucketSyncStagingBudget(ctx context.Context, c bucketLister, app string, options bucketSyncApplyOptions) *bucketSyncStagingBudget {
	if options.stagingLimit == 0 && !options.streamMultipart && options.minFreeBytes == 0 {
		return nil
	}
	budget := &bucketSyncStagingBudget{
		limit:           options.stagingLimit,
		streamMultipart: options.streamMultipart,
		catalog: sync.OnceValues(func() (api.ObjectBucketList, error) {
			return c.ListObjectBuckets(ctx, app)
		}),
	}
	if options.stagingLimit > 0 {
		budget.space = semaphore.NewWeighted(options.stagingLimit)
	}
	if options.minFreeBytes > 0 {
		probe := options.spaceProbe
		if probe == nil {
			probe = probeBucketSyncRestorePool
		}
		budget.restoreSpace = &bucketSyncRestoreSpaceBudget{
			floor: uint64(options.minFreeBytes), probe: probe, wake: make(chan struct{}, 1),
			reserved: make(map[uint64]bucketSyncRestoreSpaceReservations),
		}
	}
	return budget
}

func (b *bucketSyncStagingBudget) reserve(ctx context.Context, base string, o *bucketTransferOptions, local bucketSyncLocalFile) (func(), error) {
	if b == nil {
		return func() {}, nil
	}
	if !b.streamMultipart && local.SizeBytes > b.limit {
		return nil, bucketStagingLimitError{required: local.SizeBytes, allowed: b.limit}
	}
	var partBytes int64
	if o.resumeID != "" {
		cp, err := bucketSyncMultipartCheckpoint(base, o.resumeID, *o, local)
		if err != nil {
			return nil, err
		}
		partBytes = min(local.SizeBytes, cp.PartSize)
	} else {
		catalog, err := b.catalog()
		if err != nil {
			return nil, err
		}
		if err := validateBucketUploadCatalog(catalog, local.SizeBytes); err != nil {
			return nil, err
		}
		o.uploadCatalog = &catalog
		if local.SizeBytes > catalog.MaxSinglePutBytes {
			maxPart := api.MaxObjectSinglePutBytes
			if catalog.MaxPartBytes > 0 {
				maxPart = min(maxPart, catalog.MaxPartBytes)
			}
			partBytes = min(local.SizeBytes, maxPart)
		}
	}
	if b.streamMultipart && partBytes > 0 {
		o.multipartSourceSHA256 = local.SHA256
	}
	if b.space == nil {
		return func() {}, nil
	}
	// Reserve both buffers together so workers never hold file staging space
	// while waiting for the part space that would let them finish.
	required := partBytes
	if o.multipartSourceSHA256 == "" {
		required += local.SizeBytes
	}
	release, err := b.reserveBytes(ctx, required)
	if err != nil {
		return nil, err
	}
	o.maxStagedPartBytes = partBytes
	return release, nil
}

func (b *bucketSyncStagingBudget) reserveBytes(ctx context.Context, required int64) (func(), error) {
	if b == nil || b.space == nil {
		return func() {}, nil
	}
	if required > b.limit {
		return nil, bucketStagingLimitError{required: required, allowed: b.limit}
	}
	if err := b.space.Acquire(ctx, required); err != nil {
		return nil, err
	}
	return func() { b.space.Release(required) }, nil
}
