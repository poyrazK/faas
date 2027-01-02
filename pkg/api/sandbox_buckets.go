package api

import (
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Buckets a sandbox session reads as folders (ADR-20261231182920).

const (
	// CodeSandboxBucketsDisabled: bucket folders are not switched on for this
	// installation.
	CodeSandboxBucketsDisabled = "sandbox_buckets_disabled"
	// CodeSandboxBucketNotFound: no ready bucket of that name in the app's
	// environment.
	CodeSandboxBucketNotFound = "sandbox_bucket_not_found"
	// CodeSandboxBucketUnavailable: the session's node or guest could not
	// mount a bucket; the session ends with the reason.
	CodeSandboxBucketUnavailable = "sandbox_bucket_unavailable"
	// CodeSandboxBucketAttached: a session with a bucket cannot be
	// checkpointed or published as a tool.
	CodeSandboxBucketAttached = "sandbox_bucket_attached"
)

// Why a mount's reads last failed, in SandboxBucket.LastError.
const (
	// SandboxBucketErrorDenied: the bucket is gone, or the key that attached
	// it was revoked, expired or lost storage:read.
	SandboxBucketErrorDenied = "denied"
	// SandboxBucketErrorLimit: the bucket reached a monthly storage limit.
	SandboxBucketErrorLimit = "limit"
	// SandboxBucketErrorUnavailable: the store did not answer.
	SandboxBucketErrorUnavailable = "unavailable"
)

// SandboxBucket is a bucket, or a prefix of one, a session reads as a folder.
type SandboxBucket struct {
	// App owns the bucket.
	App string `json:"app"`
	// Environment is the app's environment; empty is production.
	Environment string `json:"environment,omitempty"`
	Bucket      string `json:"bucket"`
	// Prefix limits the folder to the keys under it. It ends with a slash.
	Prefix string `json:"prefix,omitempty"`
	// MountPath is where the folder is: absolute, outside the system
	// directories and /workspace.
	MountPath string `json:"mount_path"`
	// LastError is why a read last failed, one of denied, limit and
	// unavailable, and LastErrorAt is when. In answers only.
	LastError   string     `json:"last_error,omitempty"`
	LastErrorAt *time.Time `json:"last_error_at,omitempty"`
}

// NormalizeSandboxBuckets validates a session's buckets, whose named volumes
// are volumes, and fills in the defaults.
func NormalizeSandboxBuckets(in []SandboxBucket, volumes []SandboxVolumeAttach) ([]SandboxBucket, *Problem) {
	var out []SandboxBucket
	for i, b := range in {
		if !ValidAppSlug(b.App) {
			return nil, ErrValidation(fmt.Sprintf("buckets[%d].app %q is not an app name", i, b.App))
		}
		if b.Bucket == "" || len(b.Bucket) > 63 {
			return nil, ErrValidation(fmt.Sprintf("buckets[%d].bucket is not a bucket name", i))
		}
		environment, problem := sandboxPrivateEnvironment(b.Environment)
		if problem != nil {
			return nil, problem
		}
		if detail := sandboxBucketPrefixProblem(b.Prefix); detail != "" {
			return nil, ErrValidation(fmt.Sprintf("buckets[%d].%s", i, detail))
		}
		if detail := SandboxVolumeMountPathProblem(b.MountPath); detail != "" {
			return nil, ErrValidation(fmt.Sprintf("buckets[%d].%s", i, detail))
		}
		for _, other := range out {
			if SandboxVolumeMountsNest(other.MountPath, b.MountPath) {
				return nil, ErrValidation("two buckets cannot mount on or inside each other: " + other.MountPath + " and " + b.MountPath)
			}
		}
		for _, v := range volumes {
			if SandboxVolumeMountsNest(v.MountPath, b.MountPath) {
				return nil, ErrValidation("a bucket and a volume cannot mount on or inside each other: " + b.MountPath + " and " + v.MountPath)
			}
		}
		out = append(out, SandboxBucket{App: b.App, Environment: environment, Bucket: b.Bucket, Prefix: b.Prefix, MountPath: b.MountPath})
	}
	return out, nil
}

// sandboxBucketPrefixProblem says why a prefix is refused, or "".
func sandboxBucketPrefixProblem(p string) string {
	switch {
	case p == "":
		return ""
	case len(p) > SandboxBucketPrefixMaxBytes:
		return fmt.Sprintf("prefix is longer than %d bytes", SandboxBucketPrefixMaxBytes)
	case strings.HasPrefix(p, "/"), !strings.HasSuffix(p, "/"):
		return "prefix must end with a slash and not start with one"
	case strings.ContainsFunc(p, func(r rune) bool { return r < 0x20 || r == 0x7f || r == '\uFFFD' }):
		return "prefix must be UTF-8 text without control characters"
	}
	return ""
}

// ErrSandboxBucketsDisabled refuses a bucket folder where they are off.
func ErrSandboxBucketsDisabled() *Problem {
	return NewProblem(http.StatusUnprocessableEntity, CodeSandboxBucketsDisabled, "Bucket folders are off",
		"buckets is not on for this installation yet")
}

// ErrSandboxBucketNotFound names the bucket a create asked for.
func ErrSandboxBucketNotFound(app, environment, bucket string) *Problem {
	return NewProblem(http.StatusNotFound, CodeSandboxBucketNotFound, "Bucket not found",
		fmt.Sprintf("app %s has no ready bucket %q in %s, or the app is not in your personal account", app, bucket, SandboxPrivateEnvironmentName(environment)))
}

// ErrSandboxBucketAttached refuses what a session with a bucket cannot be.
func ErrSandboxBucketAttached(what string) *Problem {
	return NewProblem(http.StatusConflict, CodeSandboxBucketAttached, "A bucket is attached",
		"a session that reads a bucket cannot be "+what+": others would start from its data")
}
