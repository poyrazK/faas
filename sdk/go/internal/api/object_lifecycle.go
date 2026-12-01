package api

import "time"

type ObjectBucketLifecycleRequest struct {
	Rules []ObjectLifecycleRule `json:"rules"`
}

type ObjectLifecycleFilter struct {
	Prefix string            `json:"prefix,omitempty"`
	Tags   map[string]string `json:"tags,omitempty"`
}

type ObjectLifecycleExpiration struct {
	Days                      *int32     `json:"days,omitempty"`
	Date                      *time.Time `json:"date,omitempty"`
	ExpiredObjectDeleteMarker *bool      `json:"expired_object_delete_marker,omitempty"`
}

type ObjectLifecycleNoncurrentExpiration struct {
	NoncurrentDays          int32  `json:"noncurrent_days"`
	NewerNoncurrentVersions *int32 `json:"newer_noncurrent_versions,omitempty"`
}

type ObjectLifecycleRule struct {
	ID                           string                               `json:"id"`
	Status                       string                               `json:"status"`
	Filter                       ObjectLifecycleFilter                `json:"filter"`
	Expiration                   *ObjectLifecycleExpiration           `json:"expiration,omitempty"`
	NoncurrentVersionExpiration  *ObjectLifecycleNoncurrentExpiration `json:"noncurrent_version_expiration,omitempty"`
	AbortIncompleteMultipartDays *int32                               `json:"abort_incomplete_multipart_days,omitempty"`
}

type ObjectBucketLifecycle struct {
	BucketID  string                `json:"bucket_id"`
	Revision  int64                 `json:"revision"`
	Rules     []ObjectLifecycleRule `json:"rules"`
	UpdatedAt time.Time             `json:"updated_at"`
}

type ObjectLifecycleScan struct {
	ID             string     `json:"id"`
	BucketID       string     `json:"bucket_id"`
	Revision       int64      `json:"revision"`
	State          string     `json:"state"`
	Phase          string     `json:"phase"`
	ScannedKeys    int64      `json:"scanned_keys"`
	ScannedUploads int64      `json:"scanned_uploads"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
}

type ObjectLifecycleScanSummary struct {
	Scan                    ObjectLifecycleScan `json:"scan"`
	PendingMultipartAborts  int64               `json:"pending_multipart_aborts"`
	VerifiedMultipartAborts int64               `json:"verified_multipart_aborts"`
	// An exact decimal total. It is empty when any verified abort has no recorded release.
	ReleasedPartBytes string                         `json:"released_part_bytes,omitempty"`
	ObjectOutcomes    *ObjectLifecycleObjectOutcomes `json:"object_outcomes,omitempty"`
}

// ObjectLifecycleObjectOutcomes counts retained deletion receipts from a scan.
// ExactVersionAbsencesVerified is a subset of completed version deletions.
type ObjectLifecycleObjectOutcomes struct {
	PermanentDeletions              int64 `json:"permanent_deletions"`
	DeleteMarkersCreated            int64 `json:"delete_markers_created"`
	ExpiredDeleteMarkersRemoved     int64 `json:"expired_delete_markers_removed"`
	NoncurrentDeleteMarkersRemoved  int64 `json:"noncurrent_delete_markers_removed"`
	CurrentExpirationsWithoutMarker int64 `json:"current_expirations_without_marker"`
	UnclassifiedVersionRemovals     int64 `json:"unclassified_version_removals,omitempty"`
	ExactVersionAbsencesVerified    int64 `json:"exact_version_absences_verified"`
	Pending                         int64 `json:"pending"`
	DeferredByObjectLock            int64 `json:"deferred_by_object_lock"`
}

type ObjectLifecycleScanList struct {
	Items      []ObjectLifecycleScanSummary `json:"items"`
	NextCursor string                       `json:"next_cursor,omitempty"`
}

type ObjectLifecycleDeletionEntry struct {
	ID                 string                             `json:"id"`
	Key                string                             `json:"key"`
	RuleID             string                             `json:"rule_id"`
	RuleKind           string                             `json:"rule_kind"`
	VersionID          string                             `json:"version_id,omitempty"`
	Outcome            string                             `json:"outcome"`
	Effect             string                             `json:"effect,omitempty"`
	Verified           bool                               `json:"verified"`
	Reason             string                             `json:"reason,omitempty"`
	UpdatedAt          time.Time                          `json:"updated_at"`
	ProtectionDeferral *ObjectLifecycleProtectionDeferral `json:"protection_deferral,omitempty"`
}

type ObjectLifecycleProtectionDeferral struct {
	Reason      string     `json:"reason"`
	ObservedAt  time.Time  `json:"observed_at"`
	RetainUntil *time.Time `json:"retain_until,omitempty"`
}

type ObjectLifecycleDeletionList struct {
	Items      []ObjectLifecycleDeletionEntry `json:"items"`
	NextCursor string                         `json:"next_cursor,omitempty"`
}

type ObjectLifecyclePreview struct {
	EvaluatedAt          time.Time                               `json:"evaluated_at"`
	ScannedObjects       int                                     `json:"scanned_objects"`
	Partial              bool                                    `json:"partial"`
	Matches              []ObjectLifecyclePreviewMatch           `json:"matches"`
	ScannedVersions      *int                                    `json:"scanned_versions,omitempty"`
	OlderVersions        []ObjectLifecycleVersionPreview         `json:"older_versions,omitempty"`
	ScannedDeleteMarkers *int                                    `json:"scanned_delete_markers,omitempty"`
	DeleteMarkers        []ObjectLifecycleDeleteMarkerPreview    `json:"delete_markers,omitempty"`
	ScannedUploads       *int                                    `json:"scanned_uploads,omitempty"`
	MultipartUploads     []ObjectLifecycleMultipartUploadPreview `json:"multipart_uploads,omitempty"`
}

type ObjectLifecyclePreviewMatch struct {
	Key    string `json:"key"`
	RuleID string `json:"rule_id"`
	Action string `json:"action"`
}

type ObjectLifecycleVersionPreview struct {
	Key             string     `json:"key"`
	LastModified    time.Time  `json:"last_modified"`
	SizeBytes       int64      `json:"size_bytes"`
	RuleID          string     `json:"rule_id,omitempty"`
	NoncurrentSince *time.Time `json:"noncurrent_since,omitempty"`
	Status          string     `json:"status"`
	Reason          string     `json:"reason,omitempty"`
	RetainUntil     *time.Time `json:"retain_until,omitempty"`
}

type ObjectLifecycleDeleteMarkerPreview struct {
	Key          string    `json:"key"`
	LastModified time.Time `json:"last_modified"`
	RuleID       string    `json:"rule_id,omitempty"`
	Status       string    `json:"status"`
	Reason       string    `json:"reason,omitempty"`
}

type ObjectLifecycleMultipartUploadPreview struct {
	UploadID          string    `json:"upload_id"`
	Key               string    `json:"key"`
	CreatedAt         time.Time `json:"created_at"`
	RuleID            string    `json:"rule_id"`
	Status            string    `json:"status"`
	ReservedPartBytes int64     `json:"reserved_part_bytes"`
}
