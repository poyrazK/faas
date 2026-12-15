//go:build linux

// Package builderd — drive1 preparation for ephemeral builder VMs.
//
// CreateBuildDrive1 materialises the per-VM ext4 that the builder VM boots
// with. It writes a 28 GiB image, formats it ext4 from an unprivileged
// staging directory, writes /etc/faas/build.json (the BuildManifest
// guest-init reads to know it's a build VM), and copies the customer source
// tarball in at /build/src.tar (issue #54). The same binary runs in app VMs
// with a different manifest (api.AppManifest); guest-init branches on which
// file exists at boot.
//
// vmmd is the only component that touches block devices (spec §11). The
// builderd service is intentionally unprivileged, so this path must not call
// mount(8) or require CAP_SYS_ADMIN. mke2fs's -d root-directory mode writes
// the staged tree directly into the ext4 image and preserves that privilege
// boundary.

package builderd

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"golang.org/x/sys/unix"
)

// mkfs utility + label used for the build drive1 image.
const (
	buildMkfs  = "mkfs.ext4"
	buildLabel = "faas-build"
)

// CreateBuildDrive1 writes a 28 GiB ext4 image at dest containing the
// BuildManifest at /etc/faas/build.json and (when sourcePath is non-empty)
// the customer's source tarball copied to /build/src.tar. Idempotent on
// host filesystem blocks — overwrites dest. Returns immediately on permission
// errors so unit tests that lack loopback rights can skip the path via
// os.Geteuid.
//
// sourcePath is required for any builder VM that runs a real build
// (tarball/dockerfile deploys). image: deploys never reach builderd at all,
// so passing "" here is a programmer error and is rejected explicitly — an
// empty drive1 would silently boot guest-init into `tar -xaf /build/src.tar`
// against a missing file and produce a no-op build.
func CreateBuildDrive1(ctx context.Context, dest string, m api.BuildManifest, sourcePath string) error {
	_, err := createBuildDrive1(ctx, dest, m, sourcePath, "")
	return err
}

// createBuildDrive1 optionally seeds BuildKit's local cache into /build/cache.
// Cache errors degrade to a cold build: source integrity and drive creation are
// still authoritative, while the cache is explicitly disposable.
func createBuildDrive1(ctx context.Context, dest string, m api.BuildManifest, sourcePath, dependencyCache string) (bool, error) {
	return createBuildDrive1WithCacheStager(ctx, dest, m, sourcePath, "", dependencyCache, func(src, dst string, maxBytes int64) error {
		return stageDependencyCacheForDrive(src, dst, maxBytes, os.Link)
	}, nil)
}

// stageServiceContextArchives places each service context image
// (ADR-20261209221722) where the guest reads it, linked when the download
// shares the staging filesystem and copied otherwise.
func stageServiceContextArchives(root string, archives map[int]string) error {
	for i, src := range archives {
		dst := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(api.DockerfileBuildServiceContextArchive(i), "/")))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.Link(src, dst); err == nil {
			continue
		}
		if err := copyRegularFile(src, dst); err != nil {
			return fmt.Errorf("stage service image %d: %w", i, err)
		}
	}
	return nil
}

func copyRegularFile(src, dst string) error {
	in, err := os.Open(src) //nolint:forbidigo // a builderd download under its own cache dir, not a customer path
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	return err
}

type dependencyCacheStager func(src, dst string, maxBytes int64) error

// createBuildDrive1WithCacheStager keeps the cache snapshot boundary injectable
// so VMMDriver can serialize it against cache publication without holding that
// lock across source staging or the comparatively expensive mke2fs operation.
func createBuildDrive1WithCacheStager(ctx context.Context, dest string, m api.BuildManifest, sourcePath, sourceSHA256, dependencyCache string, stageCache dependencyCacheStager, serviceContexts map[int]string) (bool, error) {
	if dest == "" {
		return false, fmt.Errorf("builderd: empty drive1 path")
	}
	if m.BuildID == "" {
		return false, fmt.Errorf("builderd: empty build_id")
	}
	if sourcePath == "" {
		return false, fmt.Errorf("builderd: empty source_path for build %s (image deploys must not reach builderd)", m.BuildID)
	}
	expectedSourceSHA256 := strings.TrimSpace(sourceSHA256)
	if expectedSourceSHA256 == "" {
		var err error
		expectedSourceSHA256, err = fileSHA256(sourcePath)
		if err != nil {
			return false, fmt.Errorf("builderd: hash source %s: %w", sourcePath, err)
		}
	}
	if err := checkBuildDriveCapacity(dest); err != nil {
		return false, err
	}

	// 1. Truncate the host file to BuildDriveSizeBytes.
	f, err := os.Create(dest)
	if err != nil {
		return false, fmt.Errorf("builderd: create drive1: %w", err)
	}
	if err := f.Truncate(BuildDriveSizeBytes); err != nil {
		_ = f.Close()
		return false, fmt.Errorf("builderd: truncate drive1: %w", err)
	}
	if err := f.Close(); err != nil {
		return false, fmt.Errorf("builderd: close drive1: %w", err)
	}

	// 2. Stage the guest-visible tree as plain files. This avoids a loopback
	// mount, which would require CAP_SYS_ADMIN and is unavailable to the
	// hardened faas-builderd systemd unit.
	// Keep staging beside the destination drive. Production dependency caches
	// live below the same drive root, so regular files can be hard-linked into
	// this short-lived tree before mke2fs copies them into the ext4 image.
	mp, err := os.MkdirTemp(filepath.Dir(dest), ".faas-buildstage-")
	if err != nil {
		return false, fmt.Errorf("builderd: mktemp staging: %w", err)
	}
	defer func() { _ = os.RemoveAll(mp) }()

	cacheRestored := false
	m.DependencyCacheImport = false
	if m.DependencyCache && dependencyCache != "" && stageCache != nil {
		cacheTarget := filepath.Join(mp, "build", "cache")
		if cacheErr := stageCache(dependencyCache, cacheTarget, dependencyCacheMaxBytes); cacheErr == nil {
			cacheRestored = true
			m.DependencyCacheImport = true
		} else {
			_ = os.RemoveAll(cacheTarget)
		}
	}
	if err := writeBuildManifest(mp, m); err != nil {
		return false, fmt.Errorf("builderd: write manifest: %w", err)
	}
	stagedSourceSHA256, err := copySourceTarballAndHash(mp, sourcePath)
	if err != nil {
		return false, fmt.Errorf("builderd: copy source: %w", err)
	}
	if stagedSourceSHA256 != expectedSourceSHA256 {
		return false, fmt.Errorf("builderd: staged tarball sha256 mismatch: got %s, want %s", stagedSourceSHA256, expectedSourceSHA256)
	}
	if err := writeBuildEntropy(mp); err != nil {
		return false, fmt.Errorf("builderd: write entropy seed: %w", err)
	}
	if err := stageServiceContextArchives(mp, serviceContexts); err != nil {
		return false, fmt.Errorf("builderd: %w", err)
	}
	// guest-init mounts drive1 at /overlay and uses /overlay/upper as the
	// overlay upperdir. Put the build manifest and source below upper/ so they
	// are visible from the merged root inside the builder VM.
	if err := wrapBuildUpper(mp); err != nil {
		return false, fmt.Errorf("builderd: wrap drive1 upper: %w", err)
	}
	// 3. Build the ext4 image directly from the staged tree. mke2fs creates
	// the filesystem and copies the tree in one operation; the image remains
	// sparse and keeps the existing 28 GiB builder scratch budget.
	if out, err := exec.CommandContext(ctx, buildMkfs, "-L", buildLabel, "-F", "-d", mp, dest).CombinedOutput(); err != nil {
		return false, fmt.Errorf("builderd: mkfs: %w (%s)", err, string(out))
	}
	return cacheRestored, nil
}

// driveFilesystemAvailable reports the free bytes an unprivileged writer can
// use on the filesystem holding dir. A variable so tests can drive the
// capacity check without filling a disk.
var driveFilesystemAvailable = func(dir string) (uint64, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(dir, &stat); err != nil {
		return 0, fmt.Errorf("builderd: stat drive filesystem: %w", err)
	}
	return uint64(stat.Bavail) * uint64(stat.Bsize), nil
}

// checkBuildDriveCapacity requires BuildDriveMinFreeBytes on the drive's
// filesystem. The developer dependency cache shares the drive directory and
// only saves dependency installs, so its oldest entries are given back before
// the build is refused. Production nodes failed every source build at about
// 20 GB free while that cache held 13 GB.
func checkBuildDriveCapacity(dest string) error {
	dir := filepath.Dir(dest)
	available, err := driveFilesystemAvailable(dir)
	if err != nil {
		return err
	}
	if available >= BuildDriveMinFreeBytes {
		return nil
	}
	reclaimDependencyCaches(dir, int64(BuildDriveMinFreeBytes-available), time.Now())
	if available, err = driveFilesystemAvailable(dir); err != nil {
		return err
	}
	if available < BuildDriveMinFreeBytes {
		// A BuildKit seed only saves the platform image unpack
		// (ADR-20261030122204); a build never waits for disk because of it.
		removeBuildKitSeeds(dir)
		if available, err = driveFilesystemAvailable(dir); err != nil {
			return err
		}
	}
	if available < BuildDriveMinFreeBytes {
		return fmt.Errorf("%w: available=%d bytes, required=%d bytes", ErrBuildDiskFull, available, BuildDriveMinFreeBytes)
	}
	return nil
}

// writeBuildEntropy stages fresh host-generated entropy for the guest's cold
// boot. Firecracker snapshots the VM's early entropy state, and virtio-rng
// may not seed the guest before BuildKit's RSA proxy-CA generation calls
// crypto/rand. The seed is consumed and removed by guest-init before any
// customer build command runs.
func writeBuildEntropy(mountPoint string) error {
	dir := filepath.Join(mountPoint, filepath.Dir(api.BuildEntropyPath))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}
	seed := make([]byte, 256)
	if _, err := rand.Read(seed); err != nil {
		return fmt.Errorf("generate seed: %w", err)
	}
	if err := os.WriteFile(filepath.Join(mountPoint, api.BuildEntropyPath[1:]), seed, 0o600); err != nil {
		return fmt.Errorf("write seed: %w", err)
	}
	return nil
}

// wrapBuildUpper moves the staged drive contents under upper/, preserving the
// overlayfs layout guest-init expects while keeping build.json and src.tar on
// the same ext4 image as the overlay work directory.
func wrapBuildUpper(mountPoint string) error {
	upper := filepath.Join(mountPoint, "upper")
	if err := os.MkdirAll(upper, 0o755); err != nil {
		return fmt.Errorf("mkdir upper: %w", err)
	}
	entries, err := os.ReadDir(mountPoint)
	if err != nil {
		return fmt.Errorf("read drive: %w", err)
	}
	for _, entry := range entries {
		if entry.Name() == "upper" {
			continue
		}
		if err := os.Rename(filepath.Join(mountPoint, entry.Name()), filepath.Join(upper, entry.Name())); err != nil {
			return fmt.Errorf("wrap %s in upper: %w", entry.Name(), err)
		}
	}
	return nil
}

// copySourceTarballAndHash computes the digest from the same bytes written to
// /build/src.tar in the plain staging tree. io.Copy and fsync remain the
// torn-write/ENOSPC boundary, while the digest comparison in
// createBuildDrive1WithCacheStager proves the staged stream is the source
// archive ProcessOne already verified.
func copySourceTarballAndHash(mountPoint, sourcePath string) (string, error) {
	buildDir := filepath.Join(mountPoint, "build")
	if err := os.MkdirAll(buildDir, 0o755); err != nil {
		return "", fmt.Errorf("mkdir build: %w", err)
	}
	//nolint:forbidigo // sourcePath is the apid-spooled tarball that already passed apid's validateTarballShape (in cmd/apid/deploy_inputs.go) — same rationale as pkg/rootfs/build.go:ApplyTarball; symmetric validation chain.
	in, err := os.Open(sourcePath)
	if err != nil {
		return "", fmt.Errorf("open source: %w", err)
	}
	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(filepath.Join(buildDir, "src.tar"), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return "", fmt.Errorf("create dst: %w", err)
	}
	defer func() { _ = out.Close() }()

	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(out, h), in); err != nil {
		return "", fmt.Errorf("copy: %w", err)
	}
	if err := out.Sync(); err != nil {
		return "", fmt.Errorf("sync dst: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// fileSHA256 returns the hex sha256 of path, hex-encoded. Legacy callers that
// do not supply ProcessOne's verified source digest use it before staging.
//
//nolint:forbidigo // path is the platform-owned apid-spooled source archive; apid validated its shape and builderd installs split-box downloads atomically without replacing an existing spool file.
func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// writeBuildManifest materialises /etc/faas/build.json inside an already-
// mounted build drive1. Split out so tests can drive it without a loopback
// mount (using a plain tmp dir as mount surrogate).
func writeBuildManifest(mountPoint string, m api.BuildManifest) error {
	dir := filepath.Join(mountPoint, "etc", "faas")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	target := filepath.Join(dir, "build.json")
	if err := os.WriteFile(target, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", target, err)
	}
	return nil
}
