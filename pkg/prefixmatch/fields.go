// Package prefixmatch validates and matches the fields of a job's bucket
// prefix (ADR-20261211103408): include globs, skip_if_exists templates and
// key prefixes. It has no state dependency, so both the API (through
// pkg/apid/jobprefix) and environment definitions (pkg/environmentsync)
// validate a prefix with the same rules.
package prefixmatch

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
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

// Invalid returns an error wrapping ErrInvalid.
func Invalid(format string, args ...any) error { return invalid(format, args...) }

// ValidPrefix checks a key prefix named field.
func ValidPrefix(field, p string) error {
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

// Fields are a prefix's filters and outputs, without the bucket.
type Fields struct {
	Include      []string
	MinSize      *int64
	MaxSize      *int64
	SkipIfExists string
	PerTask      int
	OutputPrefix string
}

// Validate checks f and returns the effective objects per task (0 means 1).
func Validate(f Fields) (perTask int, err error) {
	if len(f.Include) > MaxIncludeGlobs {
		return 0, invalid("include takes at most %d globs", MaxIncludeGlobs)
	}
	for _, g := range f.Include {
		if _, err := CompileGlob(g); err != nil {
			return 0, err
		}
	}
	if (f.MinSize != nil && *f.MinSize < 0) || (f.MaxSize != nil && *f.MaxSize < 0) ||
		(f.MinSize != nil && f.MaxSize != nil && *f.MinSize > *f.MaxSize) {
		return 0, invalid("min_size and max_size must be non-negative, with min_size <= max_size")
	}
	if f.SkipIfExists != "" {
		if _, err := ParseTemplate(f.SkipIfExists); err != nil {
			return 0, err
		}
	}
	perTask = f.PerTask
	if perTask == 0 {
		perTask = 1
	}
	if perTask < 1 || perTask > api.JobPrefixMaxObjectsPerTask {
		return 0, invalid("per_task must be between 1 and %d", api.JobPrefixMaxObjectsPerTask)
	}
	if err := ValidPrefix("output_prefix", f.OutputPrefix); err != nil {
		return 0, err
	}
	return perTask, nil
}
