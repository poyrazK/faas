package imaged

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// digestScanArtifact hashes the exact ext4 blob handed to Grype. Remote
// storage is staged as a directory containing rootfs.ext4; local storage
// returns the ext4 path directly. The hash is evidence about the bytes that
// were selected for scanning, not a replacement for the OCI image digest.
func digestScanArtifact(path string) (string, error) {
	path, _, err := scanArtifactFile(path)
	if err != nil {
		return "", err
	}
	// The path is selected by the daemon's storage backend (local app
	// artifact or its freshly staged remote copy), not customer input.
	f, err := os.OpenFile(path, os.O_RDONLY, 0) // #nosec G304 -- storage backend selected the scan artifact.
	if err != nil {
		return "", fmt.Errorf("open scan artifact: %w", err)
	}
	defer func() { _ = f.Close() }() //nolint:errcheck // read-only hash; close is best-effort after EOF.
	return digestScanBytes(f)
}

// Revalidate a checkpoint against a fresh read of the stored bytes. No
// extractor needs a pathname here, so remote storage can stream straight
// into SHA-256 without creating and syncing a second ext4 staging file.
func (h *Handler) digestStoredScanArtifact(ctx context.Context, be storage.StorageBackend, app state.App, dep state.Deployment) (string, error) {
	if _, local := be.(*storage.LocalStorageBackend); local {
		path, cleanup, err := h.stageScanExt4(ctx, be, app, dep)
		if err != nil {
			return "", err
		}
		defer cleanup()
		return digestScanArtifact(path)
	}
	reader, err := be.Get(ctx, storagekey.AppLayer(scanLayer(app.Slug, dep)))
	if err != nil {
		return "", err
	}
	digest, err := digestScanBytes(reader)
	if err := errors.Join(err, reader.Close(), ctx.Err()); err != nil {
		return "", err
	}
	return digest, nil
}

func digestScanBytes(reader io.Reader) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, reader); err != nil {
		return "", fmt.Errorf("hash scan artifact: %w", err)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// scanArtifactFile resolves a scan artifact path to the ext4 file itself.
func scanArtifactFile(path string) (string, os.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", nil, fmt.Errorf("stat scan artifact: %w", err)
	}
	if info.IsDir() {
		path = filepath.Join(path, "rootfs.ext4")
		info, err = os.Stat(path)
		if err != nil {
			return "", nil, fmt.Errorf("stat staged rootfs: %w", err)
		}
		if info.IsDir() {
			return "", nil, fmt.Errorf("scan artifact %q is a directory", path)
		}
	}
	return path, info, nil
}
