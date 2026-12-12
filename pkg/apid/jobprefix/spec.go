// Package jobprefix turns a bucket prefix into a job run's object selection
// (ADR-20261211103408): it validates a prefix request, matches globs,
// renders output key templates and selects and batches objects.
package jobprefix

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Limits of a prefix request's fields.
const (
	MaxPrefixBytes   = 512
	MaxIncludeGlobs  = 20
	MaxGlobBytes     = 256
	MaxTemplateBytes = 512
)

// ErrInvalid wraps every validation failure; its message is safe to return
// to the caller.
var ErrInvalid = errors.New("invalid input_prefix")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// ParseURI splits obj://<app-id>/<bucket-id>/<prefix>. The prefix may be
// empty (the whole bucket).
func ParseURI(raw string) (appID, bucketID, prefix string, err error) {
	if len(raw) > 2048 || strings.Contains(raw, "%") {
		return "", "", "", invalid("uri must be obj://<app-id>/<bucket-id>/<prefix>")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "obj" || u.User != nil || u.Port() != "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", "", "", invalid("uri must be obj://<app-id>/<bucket-id>/<prefix>")
	}
	appID = u.Hostname()
	rest := strings.TrimPrefix(u.Path, "/")
	bucketID, prefix, _ = strings.Cut(rest, "/")
	if _, err := uuid.Parse(appID); err != nil {
		return "", "", "", invalid("uri names an invalid app id")
	}
	if _, err := uuid.Parse(bucketID); err != nil {
		return "", "", "", invalid("uri names an invalid bucket id")
	}
	if err := validPrefix("prefix", prefix); err != nil {
		return "", "", "", err
	}
	return appID, bucketID, prefix, nil
}

// ObjectRef names one listed object for a task: its obj:// URI, with the
// pinned version on a versioned bucket.
func ObjectRef(appID, bucketID, key, versionID string) string {
	ref := "obj://" + appID + "/" + bucketID + "/" + key
	if versionID != "" {
		ref += "?versionId=" + versionID
	}
	return ref
}

// URI is the inverse of ParseURI.
func URI(appID, bucketID, prefix string) string {
	return "obj://" + appID + "/" + bucketID + "/" + prefix
}

func validPrefix(field, p string) error {
	if len(p) > MaxPrefixBytes || !utf8.ValidString(p) || strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\x00\r\n") {
		return invalid("%s must be at most %d bytes of UTF-8, without a leading /", field, MaxPrefixBytes)
	}
	for _, segment := range strings.Split(p, "/") {
		if segment == "." || segment == ".." {
			return invalid("%s must not contain . or .. segments", field)
		}
	}
	return nil
}

// Resolve validates in and returns the spec a listing stores. job is true for
// a job's stored prefix, which may set incremental and not per-run extras.
func Resolve(in api.JobPrefixInput, job bool) (state.JobPrefixSpec, error) {
	appID, bucketID, prefix, err := ParseURI(in.URI)
	if err != nil {
		return state.JobPrefixSpec{}, err
	}
	if in.Incremental && !job {
		return state.JobPrefixSpec{}, invalid("incremental is set on a job's stored prefix, not on one run")
	}
	if len(in.Include) > MaxIncludeGlobs {
		return state.JobPrefixSpec{}, invalid("include takes at most %d globs", MaxIncludeGlobs)
	}
	for _, g := range in.Include {
		if _, err := CompileGlob(g); err != nil {
			return state.JobPrefixSpec{}, err
		}
	}
	if (in.MinSize != nil && *in.MinSize < 0) || (in.MaxSize != nil && *in.MaxSize < 0) ||
		(in.MinSize != nil && in.MaxSize != nil && *in.MinSize > *in.MaxSize) {
		return state.JobPrefixSpec{}, invalid("min_size and max_size must be non-negative, with min_size <= max_size")
	}
	if in.SkipIfExists != "" {
		if _, err := ParseTemplate(in.SkipIfExists); err != nil {
			return state.JobPrefixSpec{}, err
		}
	}
	perTask := in.PerTask
	if perTask == 0 {
		perTask = 1
	}
	if perTask < 1 || perTask > api.JobPrefixMaxObjectsPerTask {
		return state.JobPrefixSpec{}, invalid("per_task must be between 1 and %d", api.JobPrefixMaxObjectsPerTask)
	}
	if err := validPrefix("output_prefix", in.OutputPrefix); err != nil {
		return state.JobPrefixSpec{}, err
	}
	var modifiedAfter *time.Time
	if in.ModifiedAfter != nil {
		t := in.ModifiedAfter.UTC()
		modifiedAfter = &t
	}
	return state.JobPrefixSpec{
		AppID: appID, BucketID: bucketID, Prefix: prefix, Include: append([]string(nil), in.Include...),
		MinSize: in.MinSize, MaxSize: in.MaxSize, ModifiedAfter: modifiedAfter, SkipIfExists: in.SkipIfExists,
		PerTask: perTask, OutputPrefix: in.OutputPrefix, Presign: in.Presign,
	}, nil
}

// Input is the wire form of a stored spec.
func Input(spec state.JobPrefixSpec, incremental bool) api.JobPrefixInput {
	return api.JobPrefixInput{
		URI: URI(spec.AppID, spec.BucketID, spec.Prefix), Include: append([]string(nil), spec.Include...),
		MinSize: spec.MinSize, MaxSize: spec.MaxSize, ModifiedAfter: spec.ModifiedAfter, SkipIfExists: spec.SkipIfExists,
		PerTask: spec.PerTask, OutputPrefix: spec.OutputPrefix, Presign: spec.Presign, Incremental: incremental,
	}
}
