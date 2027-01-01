package outcomecheck

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// objectKeyMaxBytes is S3's limit on a key.
const objectKeyMaxBytes = 1024

var bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,62}$`)

func validateObject(c api.AgentOutcomeObjectCheck) error {
	if !bucketName.MatchString(c.Bucket) {
		return errors.New("bucket must name one of the app's buckets")
	}
	if c.MinBytes < 0 {
		return errors.New("min_bytes cannot be negative")
	}
	key, err := sample(c.Key)
	if err != nil {
		return fmt.Errorf("key: %w", err)
	}
	if err := validKey(key); err != nil {
		return fmt.Errorf("key %w", err)
	}
	return nil
}

// validKey accepts the keys Gregale sends to a bucket's provider, as
// objectstorage.ValidRequestKey does.
func validKey(key string) error {
	if key == "" || len(key) > objectKeyMaxBytes || !utf8.ValidString(key) || strings.ContainsFunc(key, unicode.IsControl) {
		return fmt.Errorf("must be 1 to %d bytes of text without control characters", objectKeyMaxBytes)
	}
	if dotSegment(key) {
		return errors.New("cannot have a . or .. segment")
	}
	return nil
}

// dotSegment reports whether a path has a segment that names its own or its
// parent folder.
func dotSegment(path string) bool {
	return slices.ContainsFunc(strings.Split(path, "/"), func(s string) bool { return s == "." || s == ".." })
}

// objectParams keep each value inside its segment of the key, so a run cannot
// pick an object outside the prefix that its check names.
func objectParams(c api.AgentOutcomeObjectCheck, r run) ([]string, error) {
	key, err := r.fill(c.Key, func(value string) (string, error) { return value, segment(value) })
	if err != nil {
		return nil, err
	}
	if err := validKey(key); err != nil {
		return nil, fmt.Errorf("the key with the run's values %w", err)
	}
	if c.AnyAge {
		return []string{key}, nil
	}
	return []string{key, startedAt(r.v)}, nil
}

// segment refuses a value that is not one part of a path.
func segment(value string) error {
	switch {
	case value == "":
		return errors.New("is empty")
	case strings.ContainsAny(value, `/\`):
		return errors.New(`cannot contain / or \`)
	}
	return nil
}

// InRunFolder reports whether an object check's key can only be under the
// folder that a bucket delivery with prefix makes for the run.
func InRunFolder(key, prefix string) bool {
	return strings.HasPrefix(runID.ReplaceAllString(key, "{{run.id}}"), prefix+"{{run.id}}/")
}

var runID = regexp.MustCompile(`\{\{\s*run\.id\s*\}\}`)

// Object is what a bucket says about one object.
type Object struct {
	SizeBytes int64
	WrittenAt time.Time
}

// EvaluateObject returns why an object does not hold; nil when it does.
// params are the check's; nil is an object that is not there. No message holds
// the key.
func EvaluateObject(c api.AgentOutcomeObjectCheck, params []string, found *Object) []string {
	if found == nil {
		return []string{"the bucket holds no object with this key"}
	}
	var failures []string
	if found.SizeBytes < c.MinBytes {
		failures = append(failures, fmt.Sprintf("the object has %d bytes, fewer than %d", found.SizeBytes, c.MinBytes))
	}
	// Providers report whole seconds, so an object of the run's first second
	// may look older than the run.
	if !c.AnyAge && !found.after(params) {
		failures = append(failures, "the object was written before the run started")
	}
	return failures
}

func (o Object) after(params []string) bool {
	if len(params) < 2 {
		return false
	}
	started, err := time.Parse(time.RFC3339Nano, params[1])
	return err == nil && !o.WrittenAt.Before(started.Truncate(time.Second))
}
