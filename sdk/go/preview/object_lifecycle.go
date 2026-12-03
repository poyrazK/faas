package preview

import "github.com/gregale-dev/gregale-go/internal/api"

// Public lifecycle wire types used by the embedded Client's configuration and
// discovery methods. Completed discovery does not imply completed cleanup.
type (
	ObjectBucketLifecycleRequest          = api.ObjectBucketLifecycleRequest
	ObjectBucketLifecycle                 = api.ObjectBucketLifecycle
	ObjectLifecycleRule                   = api.ObjectLifecycleRule
	ObjectLifecycleFilter                 = api.ObjectLifecycleFilter
	ObjectLifecycleExpiration             = api.ObjectLifecycleExpiration
	ObjectLifecycleNoncurrentExpiration   = api.ObjectLifecycleNoncurrentExpiration
	ObjectLifecycleScan                   = api.ObjectLifecycleScan
	ObjectLifecycleScanSummary            = api.ObjectLifecycleScanSummary
	ObjectLifecycleObjectOutcomes         = api.ObjectLifecycleObjectOutcomes
	ObjectLifecycleScanList               = api.ObjectLifecycleScanList
	ObjectLifecycleDeletionEntry          = api.ObjectLifecycleDeletionEntry
	ObjectLifecycleDeletionList           = api.ObjectLifecycleDeletionList
	ObjectLifecycleProtectionDeferral     = api.ObjectLifecycleProtectionDeferral
	ObjectLifecyclePreview                = api.ObjectLifecyclePreview
	ObjectLifecyclePreviewMatch           = api.ObjectLifecyclePreviewMatch
	ObjectLifecycleVersionPreview         = api.ObjectLifecycleVersionPreview
	ObjectLifecycleDeleteMarkerPreview    = api.ObjectLifecycleDeleteMarkerPreview
	ObjectLifecycleMultipartUploadPreview = api.ObjectLifecycleMultipartUploadPreview
)
