package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

const (
	snapshotReceiptVersion = 1
	maxSnapshotReceiptSize = 16 << 10
)

type snapshotReceipt struct {
	Version          int       `json:"version"`
	SnapshotID       string    `json:"snapshot_id"`
	VaultScopeSHA256 string    `json:"vault_scope_sha256"`
	ManifestSHA256   string    `json:"manifest_sha256"`
	FinishedAt       time.Time `json:"finished_at"`
}

func snapshotReceiptForManifest(manifest snapshotManifest, vaultScope string) snapshotReceipt {
	return snapshotReceipt{
		Version: snapshotReceiptVersion, SnapshotID: manifest.ID, FinishedAt: manifest.FinishedAt.UTC(),
		VaultScopeSHA256: vaultScope, ManifestSHA256: manifest.manifestSHA256,
	}
}

func readSnapshotReceipt(path string) (snapshotReceipt, error) {
	var receipt snapshotReceipt
	body, err := readSnapshotFile(path, "snapshot receipt", maxSnapshotReceiptSize)
	if err != nil {
		return receipt, err
	}
	if err := json.Unmarshal(body, &receipt); err != nil {
		return receipt, fmt.Errorf("decode snapshot receipt: %w", err)
	}
	if receipt.Version != snapshotReceiptVersion || !validSnapshotID(receipt.SnapshotID) || receipt.FinishedAt.IsZero() {
		return receipt, errors.New("invalid snapshot receipt version, identity, or finish time")
	}
	for _, checksum := range []string{receipt.VaultScopeSHA256, receipt.ManifestSHA256} {
		sum, err := base64.StdEncoding.DecodeString(checksum)
		if err != nil || len(sum) != sha256.Size || base64.StdEncoding.EncodeToString(sum) != checksum {
			return receipt, errors.New("invalid SHA-256 value in snapshot receipt")
		}
	}
	receipt.FinishedAt = receipt.FinishedAt.UTC()
	return receipt, nil
}

func readSnapshotFile(path, description string, maxBytes int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s must be a regular file", description)
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("%s exceeds the file size limit", description)
	}
	file, err := os.Open(path) //nolint:forbidigo // Verify the same regular file before reading its bounded contents.
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, opened) {
		return nil, fmt.Errorf("%s changed while opening it", description)
	}
	body, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > maxBytes {
		return nil, fmt.Errorf("%s exceeds the file size limit", description)
	}
	return body, nil
}

func readSnapshotFileFollowingSymlinks(path, description string, maxBytes int64) ([]byte, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	return readSnapshotFile(resolved, description, maxBytes)
}

func checkSnapshotReceiptPath(path, id, vaultScope string) error {
	existing, err := readSnapshotReceipt(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if existing.SnapshotID != id || existing.VaultScopeSHA256 != vaultScope {
		return errors.New("receipt path already contains a record for a different snapshot or vault")
	}
	return nil
}

func writeSnapshotReceipt(path string, receipt snapshotReceipt) error {
	body, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	if err := publishSnapshotFile(path, append(body, '\n')); !errors.Is(err, os.ErrExist) {
		return err
	}
	existing, err := readSnapshotReceipt(path)
	if err != nil {
		return fmt.Errorf("check existing snapshot receipt: %w", err)
	}
	if existing != receipt {
		return errors.New("receipt path already contains a different record")
	}
	dir, _ := splitSnapshotFilePath(path)
	return syncSnapshotDirectory(dir)
}

func splitSnapshotFilePath(path string) (dir, name string) {
	// Keep symlinks and ".." for the filesystem to resolve in order.
	dir, name = filepath.Split(path)
	if dir == "" {
		dir = "."
	}
	return dir, name
}

func publishSnapshotFile(path string, body []byte) error {
	staged, err := stageSnapshotFile(path, body)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(staged) }()
	return linkSnapshotFile(staged, path)
}

func stageSnapshotFile(path string, body []byte) (string, error) {
	dir, _ := splitSnapshotFilePath(path)
	temp, err := os.CreateTemp(dir, ".s3-snapshot-record-*")
	if err != nil {
		return "", err
	}
	_, err = temp.Write(body)
	if err == nil {
		err = temp.Sync()
	}
	if err = errors.Join(err, temp.Close()); err != nil {
		_ = os.Remove(temp.Name())
		return "", err
	}
	return temp.Name(), nil
}

func linkSnapshotFile(staged, path string) error {
	// Publish the complete record without replacing an existing file.
	if err := os.Link(staged, path); err != nil {
		return err
	}
	dir, _ := splitSnapshotFilePath(path)
	return syncSnapshotDirectory(dir)
}
