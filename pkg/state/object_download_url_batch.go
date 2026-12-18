package state

import (
	"context"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// ObjectDownloadURLBatchStore admits a bounded batch of single-use download
// grants. The returned count is a nonempty prefix reserved and metered together.
type ObjectDownloadURLBatchStore interface {
	IssueObjectDownloadURLBatch(context.Context, []ObjectS3Credential, api.ObjectStoragePolicy) (int, error)
}

var (
	_ ObjectDownloadURLBatchStore = (*MemStore)(nil)
	_ ObjectDownloadURLBatchStore = (*PgStore)(nil)
)

func validateObjectDownloadURLBatch(batch []ObjectS3Credential, now time.Time) error {
	if len(batch) == 0 || len(batch) > api.MaxObjectDownloadPartBatch || batch[0].URL == nil {
		return ErrInvalidArgument
	}
	first := batch[0]
	ids := make(map[string]bool, len(batch))
	keys := make(map[string]bool, len(batch))
	parts := make(map[int32]bool, len(batch))
	for _, c := range batch {
		u := c.URL
		if !validObjectURLCredential(c, ObjectUploadCompletion{}, now) || !u.SingleUseDownload || !u.downloadClaimUntil.IsZero() || u.Request.Method != http.MethodGet {
			return ErrInvalidArgument
		}
		if c.AccountID != first.AccountID || c.BucketID != first.BucketID || c.Label != first.Label ||
			c.IssuerAccountID != first.IssuerAccountID || c.IssuerAccessRevision != first.IssuerAccessRevision ||
			u.APIKeyID != first.URL.APIKeyID || u.Request.Key != first.URL.Request.Key ||
			u.Request.IfMatch != first.URL.Request.IfMatch || u.Request.VersionID != first.URL.Request.VersionID {
			return ErrInvalidArgument
		}
		part := *u.Request.PartNumber
		if part > u.DownloadPart.PartsCount || ids[c.ID] || keys[c.AccessKeyID] || parts[part] {
			return ErrInvalidArgument
		}
		ids[c.ID], keys[c.AccessKeyID], parts[part] = true, true, true
	}
	return nil
}

func objectDownloadURLBatchCount(usage ObjectUsageSnapshot, bucket string, active int64, wanted int, p api.ObjectStoragePolicy, now time.Time) (int, error) {
	slots := api.MaxObjectURLCapabilitiesPerBucket - active
	if slots <= 0 {
		return 0, objectURLCapabilityLimitError(active)
	}
	if _, _, err := checkObjectAdmission(usage, bucket, 0, 0, false, false, p, now); err != nil {
		return 0, err
	}
	authorizations := usage.planPolicy(p).MaxMonthlyAuthorizations - usage.Authorizations
	return int(min(int64(wanted), slots, authorizations)), nil
}
