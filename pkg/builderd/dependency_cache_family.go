package builderd

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

// dependencyCacheFamiliesDir holds one small pointer file per cache family,
// naming the dependency cache most recently published in it. The sweep
// ignores the directory; a pointer to an evicted cache is simply not used.
const dependencyCacheFamiliesDir = "families"

// dependencyCacheFamilyKey groups an account's apps that build with the same
// framework on the same runtime base. A new app (a fresh slug, or a
// project's next service) has no dependency cache of its own, so every
// service of a Compose project used to build cold even when its stages
// matched a sibling's (retail-store feedback A4, 2026-11-17). Seeding from
// the family's latest cache lets BuildKit reuse identical layers; it still
// validates every imported layer against its exact inputs, so different
// stages simply miss. The account is in the key: tenants never share.
func dependencyCacheFamilyKey(app state.App, framework Framework, runtimeBaseRef string) string {
	if app.AccountID == "" || app.PreviewPrNumber != 0 {
		return ""
	}
	h := sha256.New()
	for _, value := range []string{"dependency-cache-family", app.AccountID, string(framework), runtimeBaseRef} {
		_, _ = io.WriteString(h, value)
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func dependencyCacheFamilyPath(driveDir, family string) (string, bool) {
	if !validDependencyCacheKey(family) {
		return "", false
	}
	return filepath.Join(driveDir, devDependencyCacheDir, dependencyCacheFamiliesDir, family), true
}

// dependencyCacheStagePath returns the cache to stage into a build: its own
// when it exists, else the family's latest when that exists, else own (a
// cold build). The caller holds dependencyCacheMu.
func dependencyCacheStagePath(driveDir, ownPath, family, ownKey string) string {
	if _, err := os.Stat(ownPath); !errors.Is(err, fs.ErrNotExist) || family == "" {
		return ownPath
	}
	pointer, ok := dependencyCacheFamilyPath(driveDir, family)
	if !ok {
		return ownPath
	}
	raw, err := os.ReadFile(pointer)
	if err != nil {
		return ownPath
	}
	sibling := strings.TrimSpace(string(raw))
	if sibling == ownKey {
		return ownPath
	}
	siblingPath, err := dependencyCachePath(driveDir, sibling)
	if err != nil {
		return ownPath
	}
	if info, err := os.Lstat(siblingPath); err != nil || !info.IsDir() {
		return ownPath
	}
	return siblingPath
}

// A family pointer can move while a build runs. Remember the directory
// used for this import, never a later generation of the sibling's cache.
type dependencyCacheSeed struct {
	path  string
	info  os.FileInfo
	index os.FileInfo
}

// The caller holds dependencyCacheMu across selection and staging.
func stageBuildDependencyCache(driveDir, ownPath, family, ownKey, dst string, maxBytes int64) (*dependencyCacheSeed, error) {
	src := dependencyCacheStagePath(driveDir, ownPath, family, ownKey)
	if err := stageDependencyCacheForDrive(src, dst, maxBytes, os.Link); err != nil {
		return nil, err
	}
	if src == ownPath {
		return nil, nil
	}
	return stagedDependencySeed(src), nil
}

// The import already succeeded. If its identity cannot be established,
// skip optional retention without discarding the staged cache.
func stagedDependencySeed(src string) *dependencyCacheSeed {
	info, err := os.Lstat(src)
	if err != nil || !info.IsDir() {
		return nil
	}
	// A hit refreshes the directory mtime. The immutable index identifies
	// the generation even after another service refreshes its TTL.
	index, err := os.Lstat(filepath.Join(src, "index.json"))
	if err != nil || !index.Mode().IsRegular() {
		return nil
	}
	return &dependencyCacheSeed{path: src, info: info, index: index}
}

// refreshDependencyCache finishes an unchanged import under dependencyCacheMu.
// Only a new set of links needs a sweep. A local hit just renews its TTL.
func (h BuildHandle) refreshDependencyCache(driveDir, ownPath string, now time.Time) error {
	if h.dependencySeed == nil {
		return os.Chtimes(ownPath, now, now)
	}
	retained, err := h.dependencySeed.retain(ownPath, dependencyCacheMaxBytes)
	if err != nil || !retained {
		return err
	}
	return sweepDependencyCaches(driveDir, now)
}

// After a successful build kept an unchanged family import, retain it for
// this app even if another service publishes next. Link only immutable
// files, never copy a second payload. GC counts shared inodes once. A
// concurrent publish wins and an evicted or rotated seed is disposable.
// The caller holds dependencyCacheMu.
func (s *dependencyCacheSeed) retain(ownPath string, maxBytes int64) (bool, error) {
	if s == nil {
		return false, nil
	}
	if _, err := os.Lstat(ownPath); !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	info, err := os.Lstat(s.path)
	if err != nil || !os.SameFile(info, s.info) {
		return false, nil
	}
	index, err := os.Lstat(filepath.Join(s.path, "index.json"))
	if err != nil || !os.SameFile(index, s.index) || index.Size() != s.index.Size() || !index.ModTime().Equal(s.index.ModTime()) {
		return false, nil
	}
	tmp, err := os.MkdirTemp(filepath.Dir(ownPath), ".publish-*")
	if err != nil {
		return false, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	staged := filepath.Join(tmp, "cache")
	if err := linkDependencyCache(s.path, staged, maxBytes, os.Link); err != nil {
		return false, err
	}
	if err := os.Rename(staged, ownPath); err != nil {
		return false, err
	}
	return true, nil
}

// recordDependencyCacheFamily points family at key after key's cache was
// published. Best effort: a failure only loses the next app's warm start.
// The caller holds dependencyCacheMu.
func recordDependencyCacheFamily(driveDir, family, key string) {
	pointer, ok := dependencyCacheFamilyPath(driveDir, family)
	if !ok || !validDependencyCacheKey(key) {
		return
	}
	if err := os.MkdirAll(filepath.Dir(pointer), 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(pointer), ".pointer-*")
	if err != nil {
		return
	}
	_, writeErr := tmp.WriteString(key)
	closeErr := tmp.Close()
	if writeErr != nil || closeErr != nil || os.Rename(tmp.Name(), pointer) != nil {
		_ = os.Remove(tmp.Name())
	}
}
