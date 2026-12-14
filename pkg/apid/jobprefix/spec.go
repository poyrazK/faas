// Package jobprefix turns a bucket prefix into a job run's object selection
// (ADR-20261211103408): it validates a prefix request, matches globs,
// renders output key templates and selects and batches objects.
package jobprefix

import (
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/prefixmatch"
	"github.com/onebox-faas/faas/pkg/state"
)

// Limits of a prefix request's fields.
const (
	MaxPrefixBytes   = prefixmatch.MaxPrefixBytes
	MaxIncludeGlobs  = prefixmatch.MaxIncludeGlobs
	MaxGlobBytes     = prefixmatch.MaxGlobBytes
	MaxTemplateBytes = prefixmatch.MaxTemplateBytes
)

// ErrInvalid wraps every validation failure; its message is safe to return
// to the caller.
var ErrInvalid = prefixmatch.ErrInvalid

// Glob and Template are prefixmatch's, kept here for the selector's callers.
type (
	Glob     = prefixmatch.Glob
	Template = prefixmatch.Template
)

var (
	// CompileGlob compiles one include glob.
	CompileGlob = prefixmatch.CompileGlob
	// ParseTemplate parses a skip_if_exists template.
	ParseTemplate = prefixmatch.ParseTemplate
	invalid       = prefixmatch.Invalid
	validPrefix   = prefixmatch.ValidPrefix
)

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
	perTask, err := prefixmatch.Validate(prefixmatch.Fields{Include: in.Include, MinSize: in.MinSize, MaxSize: in.MaxSize,
		SkipIfExists: in.SkipIfExists, PerTask: in.PerTask, OutputPrefix: in.OutputPrefix})
	if err != nil {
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
