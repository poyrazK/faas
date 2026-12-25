package api

import "time"

// Jobs over a bucket prefix (ADR-20261211103408).

// JobPrefixCapability gates prefix runs and stored job prefixes.
const JobPrefixCapability = "job-object-prefix-runs"

// Stable problem codes of prefix runs.
const (
	CodeJobPrefixUnavailable       = "job_prefix_unavailable"
	CodeJobPrefixInvalid           = "job_prefix_invalid"
	CodeJobPrefixTooLarge          = "job_prefix_too_large"
	CodeJobPrefixTooManyTasks      = "job_prefix_too_many_tasks"
	CodeJobPrefixReplayUnsupported = "job_prefix_replay_unsupported"
	CodeJobPrefixListingFailed     = "input_listing_failed"
	CodeJobPrefixRuntimeRefused    = "job_task_runtime_refused"
)

// JobPrefixPresignMaxTTL bounds a presigned GET URL in a task's object list.
const JobPrefixPresignMaxTTL = time.Hour

// JobPrefixInput is a bucket prefix a run (or a job's runs) lists.
type JobPrefixInput struct {
	// URI is obj://<app-id>/<bucket-id>/<prefix>; the prefix may be empty.
	URI string `json:"uri"`
	// Include selects keys, relative to the prefix, matching any glob: `*`
	// and `?` stay within a segment, `**` crosses segments.
	Include []string `json:"include,omitempty"`
	// MinSize and MaxSize bound object sizes in bytes, inclusive.
	MinSize *int64 `json:"min_size,omitempty"`
	MaxSize *int64 `json:"max_size,omitempty"`
	// ModifiedAfter skips objects last modified at or before it.
	ModifiedAfter *time.Time `json:"modified_after,omitempty"`
	// SkipIfExists is an output key template ({key} {dir} {name} {stem}
	// {ext}); an object whose output exists gets no task.
	SkipIfExists string `json:"skip_if_exists,omitempty"`
	// PerTask is how many objects one task handles; default 1.
	PerTask int `json:"per_task,omitempty"`
	// OutputPrefix is the only key prefix the run's credential may write.
	OutputPrefix string `json:"output_prefix,omitempty"`
	// Presign adds presigned GET URLs to each task's object list.
	Presign bool `json:"presign,omitempty"`
	// Incremental, on a job, lists only objects modified at or after the
	// job's checkpoint (its last successful prefix run).
	Incremental bool `json:"incremental,omitempty"`
}

// JobRunInputListing reports a prefix run's listing.
type JobRunInputListing struct {
	URI             string     `json:"uri"`
	Status          string     `json:"status"` // listing | listed | empty | failed | cancelled
	Listed          int        `json:"listed"`
	Selected        int        `json:"selected"`
	SkippedExisting int        `json:"skipped_existing"`
	Tasks           int        `json:"tasks"`
	PerTask         int        `json:"per_task"`
	Versioned       bool       `json:"versioned"`
	Incremental     bool       `json:"incremental,omitempty"`
	ListedAt        *time.Time `json:"listed_at,omitempty"`
	ErrorCode       string     `json:"error_code,omitempty"`
	ErrorDetail     string     `json:"error_detail,omitempty"`
}

// JobPrefixTaskObject is one object of a task's list.
type JobPrefixTaskObject struct {
	Ordinal      int        `json:"ordinal"`
	Key          string     `json:"key"`
	VersionID    string     `json:"version_id,omitempty"`
	Size         int64      `json:"size"`
	ETag         string     `json:"etag,omitempty"`
	LastModified *time.Time `json:"last_modified,omitempty"`
	// URL is a presigned GET, present when the run asked for presign.
	URL          string     `json:"url,omitempty"`
	URLExpiresAt *time.Time `json:"url_expires_at,omitempty"`
}

// JobPrefixTaskObjectsResponse is GET /v1/runtime/job-runs/{run}/tasks/{index}/objects.
type JobPrefixTaskObjectsResponse struct {
	RunID        string                `json:"run_id"`
	TaskIndex    int                   `json:"task_index"`
	Bucket       string                `json:"bucket"`
	Prefix       string                `json:"prefix"`
	OutputPrefix string                `json:"output_prefix,omitempty"`
	Endpoint     string                `json:"endpoint"`
	Region       string                `json:"region"`
	Objects      []JobPrefixTaskObject `json:"objects"`
}

// JobPrefixTaskCredentialResponse is the AWS container credentials document
// GET /v1/runtime/job-runs/{run}/tasks/{index}/object-credentials returns.
type JobPrefixTaskCredentialResponse struct {
	AccessKeyID     string    `json:"AccessKeyId"`
	SecretAccessKey string    `json:"SecretAccessKey"`
	Token           string    `json:"Token"`
	Expiration      time.Time `json:"Expiration"`
}

// JobPrefixTaskCredentialsPath is the guest-init loopback route a prefix
// run's task reads its credential from (ADR-20261211103408 amendment 3).
// botocore and the AWS CLI fetch container credentials only from loopback or
// AWS's own hosts, so schedd cannot point AWS_CONTAINER_CREDENTIALS_FULL_URI
// at the public API: guest-init forwards this route to
// JobPrefixTaskCredentialsURLEnv with the caller's Authorization header.
const JobPrefixTaskCredentialsPath = "/v1/credentials/job-task"

// JobPrefixTaskCredentialsEndpoint is the loopback URL schedd stamps as a
// prefix task's AWS_CONTAINER_CREDENTIALS_FULL_URI.
const JobPrefixTaskCredentialsEndpoint = "http://127.0.0.1:2773" + JobPrefixTaskCredentialsPath

// JobPrefixTaskCredentialsURLEnv names the task's public
// .../object-credentials URL, which guest-init forwards the loopback route
// to. Its presence is what starts the job VM's loopback listener.
const JobPrefixTaskCredentialsURLEnv = "GREGALE_INPUT_CREDENTIALS_URL"
