// commands_artifact.go — release artifact publication and verification.
//
// Multi-box compute nodes use a remote storage backend for every shared
// artifact. The release bundle carries the release-pinned Firecracker kernel,
// but carrying a file in the bundle is not enough: vmmd resolves the
// release-pinned kernel through StorageBackend at wake time. These commands
// make the release pipeline publish that exact key and make node adoption
// fail before a node can become schedulable when the key is absent.

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/manifest"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// errArtifactDigestMismatch marks an object that exists under a key but holds
// other bytes than the manifest pins.
var errArtifactDigestMismatch = errors.New("artifact digest mismatch")

const dispatchArtifact = "artifact"

var artifactBackendFromEnv = storage.BackendFromEnvContext

var storageEnvNames = []string{
	"FAAS_STORAGE_BACKEND",
	"FAAS_STORAGE_ROOT",
	"FAAS_APPS_ROOT",
	"FAAS_STORAGE_LOCAL_PREFIXES",
	"FAAS_STORAGE_CACHE_DIR",
	"FAAS_STORAGE_CACHE_MAX_BYTES",
	"FAAS_STORAGE_CACHE_SERVE_STALE",
	"FAAS_STORAGE_SNAPSHOT_COMPRESSION",
	"FAAS_STORAGE_SPARSE_EXTENTS",
	"FAAS_STORAGE_FALLBACK_BACKEND",
	"FAAS_GCS_BUCKET",
	"FAAS_S3_BUCKET",
	"FAAS_S3_ENDPOINT",
	"FAAS_S3_REGION",
	"FAAS_S3_ACCESS_KEY_ID",
	"FAAS_S3_SECRET_ACCESS_KEY",
	"FAAS_S3_PATH_STYLE",
	"FAAS_OCI_REGISTRY",
	"FAAS_OCI_REPO_PREFIX",
	"FAAS_OCI_USERNAME",
	"FAAS_OCI_PASSWORD",
	"FAAS_OCI_TIMEOUT_SECONDS",
	"FAAS_REQUIRE_SHARED_ARTIFACTS",
}

var storageEnvName = regexp.MustCompile(`^FAAS_(?:STORAGE_[A-Z0-9_]+|APPS_[A-Z0-9_]+|OCI_[A-Z0-9_]+|GCS_[A-Z0-9_]+|S3_[A-Z0-9_]+|REQUIRE_SHARED_ARTIFACTS)$`)

type artifactReport struct {
	Operation      string `json:"operation"`
	Key            string `json:"key"`
	Backend        string `json:"backend"`
	Bytes          int64  `json:"bytes"`
	SHA256         string `json:"sha256"`
	CachePinned    bool   `json:"cache_pinned,omitempty"`
	AlreadyPresent bool   `json:"already_present,omitempty"`
	// LegacyKey and LegacyKeyState report the version-only alias
	// kernel/<firecracker_version> that nodes without kernel_digest read
	// (ADR-20261112030000 amendment 1): "present" (same bytes), "published"
	// (it was absent), or "kept" (it holds an earlier release's kernel, which
	// stays for N-1 nodes and is never overwritten).
	LegacyKey      string `json:"legacy_key,omitempty"`
	LegacyKeyState string `json:"legacy_key_state,omitempty"`
}

// cmdArtifactDispatch exposes the small operator surface used by release
// automation and node_join. It intentionally does not require FAAS_PG_DSN or
// an API token: publishing a shared blob is a registry operation.
func cmdArtifactDispatch(args []string) int {
	if len(args) == 0 {
		printArtifactUsage(os.Stderr)
		return 1
	}
	switch args[0] {
	case "publish":
		return cmdArtifactPublish(args[1:])
	case "verify":
		return cmdArtifactVerify(args[1:])
	case "lifecycle-check":
		return cmdArtifactLifecycleCheck(args[1:])
	case "resign":
		return cmdArtifactResign(args[1:])
	case flagHelpShort, flagHelpLong:
		printArtifactUsage(os.Stderr)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "gregalectl artifact: unknown subcommand %q (expected: publish, verify, lifecycle-check, resign)\n", args[0])
		return 1
	}
}

func printArtifactUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, `usage: gregalectl artifact <publish|verify> --env-file PATH --manifest-file PATH [flags]
       gregalectl artifact lifecycle-check --env-file PATH --lifecycle-env-file PATH [flags]
       gregalectl artifact resign --env-file PATH [--db-env PATH] [--sign-key PATH] [--dry-run] [--json]

Publish copies the release-pinned kernel from --file into the shared storage
backend at kernel/<release.firecracker_version>-<release.kernel_digest>.
Existing content is accepted only when its digest matches
release.kernel_digest; it is never overwritten. The version-only alias
kernel/<release.firecracker_version> is written too when it is empty, and
kept as it is when it holds an earlier release's kernel. Verify checks the
content-addressed key.

Flags:
  --env-file PATH       storage.env containing the shared storage contract (required)
  --manifest-file PATH  signed production manifest (required)
  --file PATH           release vmlinux file (publish only)
  --no-cache            bypass the local read-through cache
  --refresh             fetch from shared storage, replace and pin the local cache (verify only)
  --json                emit a machine-readable report

Examples:
  gregalectl artifact publish --env-file=/etc/faas/storage.env --manifest-file=/etc/faas/manifest.yaml --file=/var/lib/faas/bootstrap/vmlinux
  gregalectl artifact verify --env-file=/etc/faas/storage.env --manifest-file=/etc/faas/manifest.yaml
  gregalectl artifact lifecycle-check --env-file=/etc/faas/storage.env --lifecycle-env-file=/etc/faas/imaged-storage.env
  gregalectl artifact resign --env-file=/etc/faas/storage.env --db-env=/etc/faas/sealed.env --dry-run

Resign converts every stored layer's v1 signature to a v2 one bound to its
storage key, signed with --sign-key, and records app layers for signd
(ADR-20261109170000). Run it once on the control plane before sign.key
leaves the compute nodes. It exits 2 when it left a layer alone.`)
}

type artifactOptions struct {
	envFile      string
	manifestFile string
	file         string
	noCache      bool
	refresh      bool
}

func parseArtifactFlags(args []string, operation string) (artifactOptions, int, bool) {
	fs := flag.NewFlagSet("gregalectl artifact "+operation, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var opts artifactOptions
	fs.StringVar(&opts.envFile, "env-file", "", "storage.env path (required)")
	fs.StringVar(&opts.manifestFile, "manifest-file", "", "production manifest path (required)")
	fs.StringVar(&opts.file, "file", "", "artifact file (required for publish)")
	fs.BoolVar(&opts.noCache, "no-cache", false, "bypass the local read-through cache")
	fs.BoolVar(&opts.refresh, "refresh", false, "fetch from shared storage and replace the local cache (verify only)")
	if err := fs.Parse(args); err != nil {
		return artifactOptions{}, 2, false
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(os.Stderr, "gregalectl artifact %s: unexpected positional argument %q\n", operation, fs.Arg(0))
		return artifactOptions{}, 2, false
	}
	if opts.envFile == "" || opts.manifestFile == "" {
		fmt.Fprintf(os.Stderr, "gregalectl artifact %s: --env-file and --manifest-file are required\n", operation)
		return artifactOptions{}, 2, false
	}
	if operation == "publish" && opts.file == "" {
		fmt.Fprintln(os.Stderr, "gregalectl artifact publish: --file is required")
		return artifactOptions{}, 2, false
	}
	if operation == "verify" && opts.file != "" {
		fmt.Fprintln(os.Stderr, "gregalectl artifact verify: --file is not supported")
		return artifactOptions{}, 2, false
	}
	if operation == "publish" && opts.refresh {
		fmt.Fprintln(os.Stderr, "gregalectl artifact publish: --refresh is only supported by verify")
		return artifactOptions{}, 2, false
	}
	return opts, 0, true
}

func cmdArtifactPublish(args []string) int {
	opts, code, ok := parseArtifactFlags(args, "publish")
	if !ok {
		return code
	}
	contract, err := loadArtifactContract(opts.manifestFile)
	if err != nil {
		return printErr("gregalectl artifact publish", err)
	}
	cleanup, err := loadStorageEnv(opts.envFile)
	if err != nil {
		return printErr("gregalectl artifact publish", err)
	}
	defer cleanup()
	if err := validateArtifactStorageContract(); err != nil {
		return printErr("gregalectl artifact publish", err)
	}
	if opts.noCache {
		if err := os.Setenv("FAAS_STORAGE_CACHE_DIR", ""); err != nil {
			return printErr("gregalectl artifact publish", err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	be, err := artifactBackendFromEnv(ctx)
	if err != nil {
		return printErr("gregalectl artifact publish", err)
	}
	report, err := publishArtifact(ctx, be, contract.key, contract.digest, opts.file)
	if err != nil {
		return printErr("gregalectl artifact publish", err)
	}
	state, err := publishLegacyKernelAlias(ctx, be, contract.legacyKey, contract.digest, opts.file)
	if err != nil {
		return printErr("gregalectl artifact publish", err)
	}
	report.LegacyKey, report.LegacyKeyState = contract.legacyKey, state
	report.Backend = os.Getenv("FAAS_STORAGE_BACKEND")
	if jsonEnabled() {
		jsonEmit(osStdout, report)
	} else {
		fmt.Printf("artifact publish: key=%s sha256=%s bytes=%d already_present=%t\n", report.Key, report.SHA256, report.Bytes, report.AlreadyPresent)
	}
	return 0
}

func cmdArtifactVerify(args []string) int {
	opts, code, ok := parseArtifactFlags(args, "verify")
	if !ok {
		return code
	}
	contract, err := loadArtifactContract(opts.manifestFile)
	if err != nil {
		return printErr("gregalectl artifact verify", err)
	}
	cleanup, err := loadStorageEnv(opts.envFile)
	if err != nil {
		return printErr("gregalectl artifact verify", err)
	}
	defer cleanup()
	if err := validateArtifactStorageContract(); err != nil {
		return printErr("gregalectl artifact verify", err)
	}
	if opts.noCache {
		if err := os.Setenv("FAAS_STORAGE_CACHE_DIR", ""); err != nil {
			return printErr("gregalectl artifact verify", err)
		}
	}
	if opts.refresh {
		previous, wasSet := os.LookupEnv("FAAS_STORAGE_CACHE_REFRESH")
		if err := os.Setenv("FAAS_STORAGE_CACHE_REFRESH", "true"); err != nil {
			return printErr("gregalectl artifact verify", err)
		}
		defer func() {
			if wasSet {
				_ = os.Setenv("FAAS_STORAGE_CACHE_REFRESH", previous)
			} else {
				_ = os.Unsetenv("FAAS_STORAGE_CACHE_REFRESH")
			}
		}()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	be, err := artifactBackendFromEnv(ctx)
	if err != nil {
		return printErr("gregalectl artifact verify", err)
	}
	report, err := verifyArtifact(ctx, be, contract.key, contract.digest)
	if err != nil {
		return printErr("gregalectl artifact verify", err)
	}
	if opts.refresh {
		if err := pinVerifiedArtifact(be, contract.key, contract.digest); err != nil {
			return printErr("gregalectl artifact verify", err)
		}
		report.CachePinned = true
	}
	report.Backend = os.Getenv("FAAS_STORAGE_BACKEND")
	if jsonEnabled() {
		jsonEmit(osStdout, report)
	} else {
		fmt.Printf("artifact verify: key=%s sha256=%s bytes=%d\n", report.Key, report.SHA256, report.Bytes)
	}
	return 0
}

type artifactLifecycleReport struct {
	Operation    string `json:"operation"`
	Key          string `json:"key"`
	Backend      string `json:"backend"`
	Bytes        int    `json:"bytes"`
	ReadVerified bool   `json:"read_verified"`
	Deleted      bool   `json:"deleted"`
	// Skipped says why no probe ran: a node on storage grants holds no
	// lifecycle key; the control plane decides its deletes.
	Skipped string `json:"skipped,omitempty"`
}

// grantedLifecycleSkip reports whether lifecycle-check has nothing to probe:
// imaged-storage.env is empty, which the compute gates allow only on an S3
// or GCS node with faas_storage_grants (ADR-20261117190000).
func grantedLifecycleSkip(envFile, lifecycleEnvFile string) (bool, error) {
	body, err := os.ReadFile(lifecycleEnvFile)
	if err != nil {
		return false, fmt.Errorf("read lifecycle env: %w", err)
	}
	for _, line := range strings.Split(string(body), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			return false, nil
		}
	}
	return grantableStorageEnv(envFile, true)
}

func cmdArtifactLifecycleCheck(args []string) int {
	fs := flag.NewFlagSet("gregalectl artifact lifecycle-check", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	envFile := fs.String("env-file", "", "shared read-only storage.env path (required)")
	lifecycleEnvFile := fs.String("lifecycle-env-file", "", "imaged-only lifecycle credential path (required)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 || *envFile == "" || *lifecycleEnvFile == "" {
		fmt.Fprintln(os.Stderr, "gregalectl artifact lifecycle-check: --env-file and --lifecycle-env-file are required")
		return 2
	}
	if skip, err := grantedLifecycleSkip(*envFile, *lifecycleEnvFile); err != nil {
		return printErr("gregalectl artifact lifecycle-check", err)
	} else if skip {
		report := artifactLifecycleReport{Operation: "lifecycle-check", Skipped: "no lifecycle key: the node reaches the store through secretd grants"}
		if jsonEnabled() {
			jsonEmit(osStdout, report)
		} else {
			fmt.Println("artifact lifecycle-check: skipped (" + report.Skipped + ")")
		}
		return 0
	}
	cleanupStorage, err := loadStorageEnv(*envFile)
	if err != nil {
		return printErr("gregalectl artifact lifecycle-check", err)
	}
	defer cleanupStorage()
	cleanupLifecycle, err := loadImagedStorageEnv(*lifecycleEnvFile)
	if err != nil {
		return printErr("gregalectl artifact lifecycle-check", err)
	}
	defer cleanupLifecycle()
	if err := validateArtifactStorageContract(); err != nil {
		return printErr("gregalectl artifact lifecycle-check", err)
	}
	// The probe must reach the registry on every operation. A node-local cache
	// could otherwise turn a missing write or delete grant into a false pass.
	if err := os.Setenv("FAAS_STORAGE_CACHE_DIR", ""); err != nil {
		return printErr("gregalectl artifact lifecycle-check", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	be, err := artifactBackendFromEnv(ctx)
	if err != nil {
		return printErr("gregalectl artifact lifecycle-check", err)
	}
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return printErr("gregalectl artifact lifecycle-check", fmt.Errorf("generate probe: %w", err))
	}
	key := "scans/gregale-lifecycle-check-" + hex.EncodeToString(random[:8]) + ".scan.json"
	report, err := verifyArtifactLifecycle(ctx, be, key, random)
	if err != nil {
		return printErr("gregalectl artifact lifecycle-check", err)
	}
	if jsonEnabled() {
		jsonEmit(osStdout, report)
	} else {
		fmt.Printf("artifact lifecycle-check: read_verified=%t deleted=%t bytes=%d\n", report.ReadVerified, report.Deleted, report.Bytes)
	}
	return 0
}

func verifyArtifactLifecycle(ctx context.Context, be storage.StorageBackend, key string, payload []byte) (artifactLifecycleReport, error) {
	backend := strings.ToLower(strings.TrimSpace(os.Getenv("FAAS_STORAGE_BACKEND")))
	if backend == "" {
		backend = "oci"
	}
	report := artifactLifecycleReport{Operation: "lifecycle-check", Key: key, Backend: backend, Bytes: len(payload)}
	if err := be.Put(ctx, key, bytes.NewReader(payload)); err != nil {
		return report, fmt.Errorf("write probe: %w", err)
	}
	reader, err := be.Get(ctx, key)
	if err != nil {
		return report, fmt.Errorf("read probe: %w", err)
	}
	got, readErr := io.ReadAll(io.LimitReader(reader, int64(len(payload)+1)))
	closeErr := reader.Close()
	if readErr != nil {
		return report, fmt.Errorf("read probe body: %w", readErr)
	}
	if closeErr != nil {
		return report, fmt.Errorf("close probe body: %w", closeErr)
	}
	if !bytes.Equal(got, payload) {
		return report, fmt.Errorf("read probe content mismatch")
	}
	report.ReadVerified = true

	// GHCR's Packages listing can lag the successful manifest PUT. Retry the
	// idempotent delete until a direct registry read confirms disappearance.
	for {
		if err := be.Delete(ctx, key); err != nil {
			return report, fmt.Errorf("delete probe: %w", err)
		}
		reader, err = be.Get(ctx, key)
		if storage.IsNotFound(err) {
			report.Deleted = true
			return report, nil
		}
		if err != nil {
			return report, fmt.Errorf("verify probe deletion: %w", err)
		}
		_ = reader.Close()
		select {
		case <-ctx.Done():
			return report, fmt.Errorf("verify probe deletion: %w", ctx.Err())
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// artifactContract is the release kernel's storage identity. key is the
// content-addressed kernel/<firecracker_version>-<digest> that vmmd boots when
// it has kernel_digest; legacyKey is the version-only kernel/<version> that
// older vmmds read.
type artifactContract struct {
	key       string
	legacyKey string
	digest    string
}

func loadArtifactContract(path string) (artifactContract, error) {
	m, err := manifest.Load(path)
	if err != nil {
		return artifactContract{}, fmt.Errorf("load manifest: %w", err)
	}
	if errs := m.Validate(); errs != nil {
		return artifactContract{}, fmt.Errorf("manifest validation: %w", errs)
	}
	version := strings.TrimSpace(m.Release.FirecrackerVersion)
	digest, err := normalizeArtifactDigest(m.Release.KernelDigest)
	if err != nil {
		return artifactContract{}, fmt.Errorf("release.kernel_digest: %w", err)
	}
	if version == "" || strings.ContainsAny(version, "/\\\x00") {
		return artifactContract{}, fmt.Errorf("release.firecracker_version %q is not a valid storage-key component", version)
	}
	return artifactContract{
		key:       storagekey.KernelForDigest(version, digest),
		legacyKey: storagekey.Kernel(version),
		digest:    digest,
	}, nil
}

func normalizeArtifactDigest(raw string) (string, error) {
	digest := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(digest), "sha256:") {
		digest = digest[len("sha256:"):]
	}
	if len(digest) != sha256.Size*2 {
		return "", fmt.Errorf("want 64 hexadecimal characters")
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return "", fmt.Errorf("want 64 hexadecimal characters")
	}
	return strings.ToLower(digest), nil
}

func publishArtifact(ctx context.Context, be storage.StorageBackend, key, expectedDigest, path string) (artifactReport, error) {
	expectedDigest, err := normalizeArtifactDigest(expectedDigest)
	if err != nil {
		return artifactReport{}, err
	}
	fileDigest, size, err := hashArtifactFile(path)
	if err != nil {
		return artifactReport{}, fmt.Errorf("hash %s: %w", path, err)
	}
	if fileDigest != expectedDigest {
		return artifactReport{}, fmt.Errorf("release kernel digest mismatch: file=%s manifest=%s", fileDigest, expectedDigest)
	}

	if report, err := verifyArtifact(ctx, be, key, expectedDigest); err == nil {
		report.Operation = "publish"
		report.AlreadyPresent = true
		return report, nil
	} else if !storage.IsNotFound(err) {
		return artifactReport{}, fmt.Errorf("check existing %s: %w", key, err)
	}

	f, err := os.Open(path) //nolint:forbidigo // path is an explicit, operator-supplied release artifact.
	if err != nil {
		return artifactReport{}, fmt.Errorf("open %s: %w", path, err)
	}
	putErr := be.Put(ctx, key, f)
	closeErr := f.Close()
	if putErr != nil {
		return artifactReport{}, fmt.Errorf("put %s: %w", key, putErr)
	}
	if closeErr != nil {
		return artifactReport{}, fmt.Errorf("close %s: %w", path, closeErr)
	}

	report, err := verifyArtifact(ctx, be, key, expectedDigest)
	if err != nil {
		return artifactReport{}, fmt.Errorf("verify published %s: %w", key, err)
	}
	report.Operation = "publish"
	report.Bytes = size
	return report, nil
}

// publishLegacyKernelAlias keeps kernel/<firecracker_version> readable for
// vmmds that boot the version-only key. It writes the release kernel there
// only when the key is empty. A key that already holds another release's
// kernel is kept, not an error: before ADR-20261112030000 amendment 1 that
// collision failed every release whose kernel bytes changed.
func publishLegacyKernelAlias(ctx context.Context, be storage.StorageBackend, key, digest, path string) (string, error) {
	_, err := verifyArtifact(ctx, be, key, digest)
	switch {
	case err == nil:
		return "present", nil
	case errors.Is(err, errArtifactDigestMismatch):
		return "kept", nil
	case !storage.IsNotFound(err):
		return "", fmt.Errorf("check legacy %s: %w", key, err)
	}
	if _, err := publishArtifact(ctx, be, key, digest, path); err != nil {
		return "", fmt.Errorf("legacy alias: %w", err)
	}
	return "published", nil
}

func verifyArtifact(ctx context.Context, be storage.StorageBackend, key, expectedDigest string) (artifactReport, error) {
	expectedDigest, err := normalizeArtifactDigest(expectedDigest)
	if err != nil {
		return artifactReport{}, err
	}
	r, err := be.Get(ctx, key)
	if err != nil {
		return artifactReport{}, err
	}
	got, size, readErr := hashArtifactReader(r)
	closeErr := r.Close()
	if readErr != nil {
		return artifactReport{}, fmt.Errorf("read %s: %w", key, readErr)
	}
	if closeErr != nil {
		return artifactReport{}, fmt.Errorf("close %s: %w", key, closeErr)
	}
	if got != expectedDigest {
		return artifactReport{}, fmt.Errorf("%w: key=%s got=%s manifest=%s", errArtifactDigestMismatch, key, got, expectedDigest)
	}
	return artifactReport{Operation: "verify", Key: key, Bytes: size, SHA256: got}, nil
}

// pinVerifiedArtifact turns an explicit release prewarm into a durable cache
// residency contract. A plain Get is not enough: the cache's byte-budget pass
// may evict the kernel after a rollout when large snapshot blobs arrive. The
// digest marker uses the same generation mechanism that protects verified
// runtime bases, so normal cache pressure cannot move the first customer wake
// back onto the remote-registry path.
func pinVerifiedArtifact(be storage.StorageBackend, key, digest string) error {
	cache, cacheKey, err := storage.CacheBackendForKey(be, key)
	if err != nil {
		return fmt.Errorf("resolve cache for %s: %w", key, err)
	}
	if cache == nil {
		return fmt.Errorf("prewarm %s: shared storage has no local cache", key)
	}
	generation := "sha256:" + digest
	if err := cache.MarkGeneration(cacheKey, generation); err != nil {
		return fmt.Errorf("pin prewarmed %s: %w", key, err)
	}
	got, ok, err := cache.CachedGeneration(cacheKey)
	if err != nil {
		return fmt.Errorf("verify pinned %s: %w", key, err)
	}
	if !ok || got != generation {
		return fmt.Errorf("verify pinned %s: generation=%q, want %q", key, got, generation)
	}
	path, source, local, err := cache.LocalPathWithSource(cacheKey)
	if err != nil {
		return fmt.Errorf("verify resident %s: %w", key, err)
	}
	if !local || path == "" || source != storage.LocalPathSourceCache {
		return fmt.Errorf("verify resident %s: source=%q local=%t", key, source, local)
	}
	return nil
}

func hashArtifactFile(path string) (string, int64, error) {
	f, err := os.Open(path) //nolint:forbidigo // path is an explicit, operator-supplied release artifact.
	if err != nil {
		return "", 0, err
	}
	digest, size, readErr := hashArtifactReader(f)
	closeErr := f.Close()
	if readErr != nil {
		return "", 0, readErr
	}
	if closeErr != nil {
		return "", 0, closeErr
	}
	return digest, size, nil
}

func hashArtifactReader(r io.Reader) (string, int64, error) {
	h := sha256.New()
	size, err := io.Copy(h, r)
	if err != nil {
		return "", size, err
	}
	return hex.EncodeToString(h.Sum(nil)), size, nil
}

// validateArtifactStorageContract keeps this command fail-closed even when
// it is invoked outside node_join or cd-compute. Publishing a kernel to a
// runner-local filesystem would report success while leaving split compute
// nodes unable to wake from the shared-artifact path.
func validateArtifactStorageContract() error {
	if !storage.IsRemoteBackendKind(os.Getenv("FAAS_STORAGE_BACKEND")) {
		return fmt.Errorf("shared artifact operations require a remote FAAS_STORAGE_BACKEND (oci, gcs, or s3)")
	}
	shared := strings.TrimSpace(os.Getenv("FAAS_REQUIRE_SHARED_ARTIFACTS"))
	if !strings.EqualFold(shared, "1") && !strings.EqualFold(shared, "true") {
		return fmt.Errorf("shared artifact operations require FAAS_REQUIRE_SHARED_ARTIFACTS=1")
	}
	if !strings.EqualFold(strings.TrimSpace(os.Getenv("FAAS_STORAGE_LOCAL_PREFIXES")), "none") {
		return fmt.Errorf("shared artifact operations require FAAS_STORAGE_LOCAL_PREFIXES=none")
	}
	return nil
}

// loadStorageEnv parses the small KEY=VALUE contract without invoking a
// shell. That keeps registry passwords opaque to shell expansion and avoids
// allowing a secret-bearing deployment file to execute code on the runner.
// The returned cleanup restores the process environment for in-process tests.
func loadStorageEnv(path string) (func(), error) {
	f, err := os.Open(path) //nolint:forbidigo // path is the explicit operator storage contract.
	if err != nil {
		return func() {}, fmt.Errorf("read storage env: %w", err)
	}
	defer func() { _ = f.Close() }()

	allowed := make(map[string]struct{}, len(storageEnvNames))
	for _, name := range storageEnvNames {
		allowed[name] = struct{}{}
	}
	previous := make(map[string]*string, len(storageEnvNames))
	for _, name := range storageEnvNames {
		if value, ok := os.LookupEnv(name); ok {
			valueCopy := value
			previous[name] = &valueCopy
		}
		if err := os.Unsetenv(name); err != nil {
			return func() {}, fmt.Errorf("clear %s: %w", name, err)
		}
	}
	restore := func() {
		for _, name := range storageEnvNames {
			if value, ok := previous[name]; ok {
				_ = os.Setenv(name, *value)
			} else {
				_ = os.Unsetenv(name)
			}
		}
	}

	scanner := bufio.NewScanner(f)
	seen := make(map[string]struct{}, len(storageEnvNames))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		name, value, ok := strings.Cut(line, "=")
		name = strings.TrimSpace(name)
		if !ok || !storageEnvName.MatchString(name) {
			restore()
			return func() {}, fmt.Errorf("invalid storage env assignment %q", name)
		}
		if _, ok := allowed[name]; !ok {
			restore()
			return func() {}, fmt.Errorf("unsupported storage env assignment %q", name)
		}
		if _, ok := seen[name]; ok {
			restore()
			return func() {}, fmt.Errorf("duplicate storage env assignment %q", name)
		}
		seen[name] = struct{}{}
		value = strings.TrimSpace(value)
		if len(value) >= 2 && ((value[0] == '\'' && value[len(value)-1] == '\'') || (value[0] == '"' && value[len(value)-1] == '"')) {
			value = value[1 : len(value)-1]
		}
		if err := os.Setenv(name, value); err != nil {
			restore()
			return func() {}, fmt.Errorf("set %s: %w", name, err)
		}
	}
	if err := scanner.Err(); err != nil {
		restore()
		return func() {}, fmt.Errorf("scan storage env: %w", err)
	}
	return restore, nil
}

// imagedLifecycleEnvNames are the only names imaged-storage.env may set: one
// OCI login or one S3 access key pair (validateImagedStorageEnv).
var imagedLifecycleEnvNames = []string{"FAAS_OCI_USERNAME", "FAAS_OCI_PASSWORD", "FAAS_S3_ACCESS_KEY_ID", "FAAS_S3_SECRET_ACCESS_KEY"}

// loadImagedStorageEnv overlays only the lifecycle identity. The shared file
// stays authoritative for store location and routing, while imaged gains the
// narrower write/delete authority needed for artifact lifecycle work.
func loadImagedStorageEnv(path string) (func(), error) {
	if err := validateImagedStorageEnv(path, false); err != nil {
		return func() {}, fmt.Errorf("read lifecycle env: %w", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return func() {}, fmt.Errorf("read lifecycle env: %w", err)
	}
	previous := make(map[string]*string, len(imagedLifecycleEnvNames))
	for _, name := range imagedLifecycleEnvNames {
		if value, ok := os.LookupEnv(name); ok {
			valueCopy := value
			previous[name] = &valueCopy
		}
	}
	restore := func() {
		for _, name := range imagedLifecycleEnvNames {
			if value, ok := previous[name]; ok {
				_ = os.Setenv(name, *value)
			} else {
				_ = os.Unsetenv(name)
			}
		}
	}
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		name, value, _ := strings.Cut(line, "=")
		name = strings.TrimSpace(name)
		value = strings.TrimSpace(value)
		if len(value) >= 2 && ((value[0] == '\'' && value[len(value)-1] == '\'') || (value[0] == '"' && value[len(value)-1] == '"')) {
			value = value[1 : len(value)-1]
		}
		if err := os.Setenv(name, value); err != nil {
			restore()
			return func() {}, fmt.Errorf("set %s: %w", name, err)
		}
	}
	return restore, nil
}
