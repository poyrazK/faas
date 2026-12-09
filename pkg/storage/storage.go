// Package storage is the artifact-manipulation surface introduced in
// issue #96 / ADR-025 axis 2 (slice 1). It abstracts local filesystem
// reads and writes for app/base layers, kernel images, and VM snapshot
// blobs behind a single interface so a future OCI or object-storage
// driver can serve the same logical keys without changing call sites
// in pkg/imaged, pkg/rootfs, pkg/fcvm, or pkg/sched.
//
// The local driver (LocalStorageBackend) is the reference implementation
// and preserves today's `/srv/fc` + `/var/lib/faas/apps` layout 1:1 —
// rolling the interface in does not require any ops change on a
// single-box deploy. Remote drivers are explicitly future per the
// issue; this slice ships the seam, not the remote backend.
//
// Key contract (see validateKey):
//
//   - slash-separated, non-empty, no leading slash, no backslashes,
//     no NUL bytes;
//   - no "." or ".." segments, no cleaned-to-empty / cleaned-to-dot;
//   - all components must be non-empty after split.
package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"strings"
)

// StorageBackend is the artifact-manipulation surface introduced in
// issue #96. LocalStorageBackend is the reference implementation in
// pkg/storage. OCIRegistryStorageBackend (future slice) serves the same
// keys from a registry-v2 / OCI distribution backend.
//
// All operations are context-aware; a cancelled context must propagate
// to the underlying I/O and surface as ctx.Err. The local driver does
// this by aborting mid-copy on ctx.Done() via copyContext.
//
// Errors:
//
//   - Get returns ErrNotFound (wrapped) when the key is absent — call
//     sites use errors.Is(err, ErrNotFound) to drive cold-boot fallback
//     (ADR-005) and the recovery path for missing snapshots;
//   - Put/Get/Delete wrap the underlying error with %w + an operation
//     tag (operation context) so a failure carries both the storage
//     operation and the upstream cause;
//   - Put/Delete reject invalid keys (empty, absolute, "..", etc.) with
//     ErrInvalidKey before touching disk.
type StorageBackend interface {
	Put(ctx context.Context, key string, r io.Reader) error
	Get(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
}

// ByteRangeReader is an optional fast path for reading part of an artifact.
type ByteRangeReader interface {
	GetRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error)
}

// ErrRangeUnsupported means the backend cannot seek to the requested bytes.
var ErrRangeUnsupported = errors.New("storage: direct byte-range reads unsupported")

// A fallback already opened the object and found it could not seek. Wrapper
// backends must propagate that result instead of fetching the full object again.
var errRangeCannotSeek = fmt.Errorf("%w: object reader cannot seek", ErrRangeUnsupported)

// GetRange returns the requested interval in the logical artifact.
func GetRange(ctx context.Context, backend StorageBackend, key string, offset, length int64) (io.ReadCloser, error) {
	if offset < 0 || length <= 0 || offset > math.MaxInt64-length {
		return nil, errors.New("storage: invalid byte range")
	}
	if reader, ok := backend.(ByteRangeReader); ok {
		body, err := reader.GetRange(ctx, key, offset, length)
		if err == nil {
			if r, ok := body.(*rangeReadCloser); ok {
				return r, nil
			}
			return &rangeReadCloser{Reader: body, Closer: body, resumable: true}, nil
		}
		if !errors.Is(err, ErrRangeUnsupported) || errors.Is(err, errRangeCannotSeek) {
			return nil, err
		}
	}
	body, err := backend.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	return rangeBody(body, offset, length)
}

// RangeCanResume reports whether a reader from GetRange can be reopened
// at a nonzero offset using the resolved storage path.
func RangeCanResume(body io.ReadCloser) bool {
	r, ok := body.(*rangeReadCloser)
	return ok && r.resumable
}

type rangeReadCloser struct {
	io.Reader
	io.Closer
	resumable bool
}

func rangeBody(body io.ReadCloser, offset, length int64) (io.ReadCloser, error) {
	seeker, seekable := body.(io.Seeker)
	if offset > 0 {
		if !seekable {
			_ = body.Close()
			return nil, errRangeCannotSeek
		}
		if _, err := seeker.Seek(offset, io.SeekStart); err != nil {
			_ = body.Close()
			return nil, err
		}
	}
	return &rangeReadCloser{Reader: io.LimitReader(body, length), Closer: body, resumable: seekable}, nil
}

// IsRemoteBackendKind reports whether kind selects a shared remote artifact
// store. Callers use this instead of hard-coding OCI so local-path shortcuts
// can never bypass publication when the canonical store is GCS or S3.
func IsRemoteBackendKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "oci", "gcs", "s3":
		return true
	default:
		return false
	}
}

// LocalPathResolver is an optional capability for storage backends whose
// object is already present as a local file. Callers may use the returned
// path to avoid copying a large blob into a temporary staging file. A false
// result means the backend can serve the key, but only through Get (for
// example an OCI registry or a cache miss).
type LocalPathResolver interface {
	LocalPath(key string) (path string, ok bool, err error)
}

// LocalFileLinker is an optional capability of a Get reader backed by an
// immutable local file. LinkTo creates a new hardlink to the exact file opened
// by that reader, without replacing an existing destination or consuming the
// stream. The caller owns the link and must remove it after use; it survives
// closing the reader, cache eviction and replacement of the storage key.
// On failure the destination is absent (or unchanged if it already existed),
// and the reader remains usable for the ordinary streaming copy fallback.
// Callers must never write through the link: writable VM drives still require
// a private copy or CoW clone. Cross-filesystem links may fail normally.
type LocalFileLinker interface {
	LinkTo(path string) error
}

// ExistenceChecker is an optional capability for backends that can answer
// whether a key exists without transferring its body. Request-path callers
// (for example apid's rollback precheck) use it to fail fast on a missing
// multi-GB artifact; a full Get of a rootfs from a remote registry cannot fit
// inside an HTTP request deadline (issue #3356).
type ExistenceChecker interface {
	Exists(ctx context.Context, key string) (bool, error)
}

// Exists probes key through b's ExistenceChecker capability. supported is
// false when b cannot answer cheaply; callers must then treat existence as
// unknown rather than fall back to a body-transferring Get.
func Exists(ctx context.Context, b StorageBackend, key string) (exists, supported bool, err error) {
	checker, ok := b.(ExistenceChecker)
	if !ok {
		return false, false, nil
	}
	exists, err = checker.Exists(ctx, key)
	if errors.Is(err, ErrExistenceUnsupported) {
		return false, false, nil
	}
	return exists, true, err
}

// ErrExistenceUnsupported is returned by wrapper backends whose delegate
// cannot answer an existence probe cheaply. Exists maps it to supported=false.
var ErrExistenceUnsupported = errors.New("storage: existence probe unsupported")

// LocalPathSource describes why a backend can expose an artifact as a local
// file. The values are stable telemetry vocabulary for snapshot restore
// diagnostics; callers must treat unknown future values as local hits.
type LocalPathSource string

const (
	LocalPathSourceBackend LocalPathSource = "backend_local"
	LocalPathSourceCache   LocalPathSource = "cache_hit"
)

// LocalPathSourceResolver extends LocalPathResolver with the source of the
// local file. Wrappers implement this optional capability so latency-sensitive
// callers can distinguish a cache hit from a backend-local artifact without a
// remote existence check.
type LocalPathSourceResolver interface {
	LocalPathResolver
	LocalPathWithSource(key string) (path string, source LocalPathSource, ok bool, err error)
}

// LocalArtifactLister is an OPTIONAL capability LocalStorageBackend
// implements. Remote drivers (future) are NOT required to implement it.
// Callers that need list semantics (e.g. imaged's nightly GC) type-
// assert before calling; absence is not an error, it just means the
// remote driver does its own garbage collection.
//
// List returns every key under prefix, in arbitrary order. An empty
// prefix lists the entire backend. The returned slice is owned by the
// caller and may be sorted or filtered as needed.
type LocalArtifactLister interface {
	List(ctx context.Context, prefix string) ([]string, error)
}

// SnapshotRepositoryIndexer is an optional capability for backends that map
// snapshots across per-deployment repositories. The caller supplies the
// authoritative deployment IDs so an upgrade can make repositories created by
// older daemons durably discoverable without a registry catalog.
type SnapshotRepositoryIndexer interface {
	ReconcileSnapshotRepositoryIndex(ctx context.Context, deploymentIDs []string) error
}

// ErrNotFound is the canonical sentinel for a missing key. Callers
// across the imaged + vmmdgrpc packages used errors.Is(err, os.ErrNotExist)
// in single-box mode; the local backend still wraps os.ErrNotExist
// with %w so the existing idioms keep working, but new code MUST
// branch on errors.Is(err, ErrNotFound) to stay portable across the
// future remote driver.
var ErrNotFound = errors.New("storage: key not found")

// ErrInvalidKey is the canonical sentinel for a key that fails
// validation. Callers must not retry with the same key; correcting
// the key is the only fix. This is returned from every Put/Get/Delete
// before the operation touches disk or network, so a misuse never
// partially succeeds.
var ErrInvalidKey = errors.New("storage: invalid key")

// ErrDeleteUnsupported reports that a backend can read and write artifacts
// but its remote service does not implement deletion. Callers must retain a
// durable cleanup record and retry through a supported retention mechanism;
// this error never means the remote object is gone.
var ErrDeleteUnsupported = errors.New("storage: delete unsupported")

// ErrDeleteQuarantined reports a remote service refusal that will not change
// on retry. Callers may move the object to a manual-retention disposition only
// after recording a durable audit event; the remote object may still exist.
var ErrDeleteQuarantined = errors.New("storage: delete quarantined")

// ErrIncompleteEnumeration reports that a backend cannot prove a prefix list
// is complete. Callers must not interpret the accompanying empty key set as an
// authoritative inventory. OCI snapshot storage uses this while upgrading
// registries that predate its durable repository index.
var ErrIncompleteEnumeration = errors.New("storage: incomplete enumeration")

// IsNotFound reports whether err is (or wraps) ErrNotFound. Use this
// in cold-boot-fallback code paths so callers stay agnostic of the
// underlying driver — the local backend's underlying os.ErrNotExist
// also satisfies the predicate via its %w chain.
func IsNotFound(err error) bool {
	return errors.Is(err, ErrNotFound)
}

// IsInvalidKey reports whether err is (or wraps) ErrInvalidKey.
func IsInvalidKey(err error) bool {
	return errors.Is(err, ErrInvalidKey)
}

// validateKey enforces the key contract documented at the package
// level. It returns ErrInvalidKey wrapped with the offending key when
// any rule fails. The check is split into two passes:
//
//  1. cheap rejections (empty, absolute, separator, NUL, "..");
//  2. structural clean (filepath.Clean) + per-segment rejection so
//     cleaned-to-empty / cleaned-to-dot keys are also caught.
//
// After both passes pass, the caller is still responsible for the
// defense-in-depth check that filepath.Join(root, key) starts with
// root+separator — LocalStorageBackend does that explicitly because
// the cost is dominated by disk anyway.
func validateKey(key string) error {
	if key == "" {
		return fmt.Errorf("%w: empty", ErrInvalidKey)
	}
	if key[0] == '/' || key[0] == filepath.Separator {
		return fmt.Errorf("%w: %q starts with separator", ErrInvalidKey, key)
	}
	if strings.ContainsAny(key, "\\\x00") {
		return fmt.Errorf("%w: %q contains backslash or NUL", ErrInvalidKey, key)
	}
	if strings.Contains(key, "..") {
		return fmt.Errorf("%w: %q contains '..' segment", ErrInvalidKey, key)
	}
	cleaned := filepath.ToSlash(filepath.Clean(key))
	if cleaned == "" || cleaned == "." || cleaned == "/" {
		return fmt.Errorf("%w: %q cleans to %q", ErrInvalidKey, key, cleaned)
	}
	if cleaned != key {
		// filepath.Clean collapses "a//b" → "a/b" and "a/./b" → "a/b";
		// rejecting those keeps keys canonical so List + Delete agree
		// on the canonical form. The ".." check above catches the
		// only other transformation Clean applies.
		return fmt.Errorf("%w: %q is not canonical", ErrInvalidKey, key)
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == "" {
			return fmt.Errorf("%w: %q has empty segment", ErrInvalidKey, key)
		}
	}
	return nil
}
