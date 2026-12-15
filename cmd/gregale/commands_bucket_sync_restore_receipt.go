package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

const bucketSyncRestoreReceiptVersion = 1

type bucketSyncRestoreReceipt struct {
	Version    int                   `json:"version"`
	PlanSHA256 string                `json:"plan_sha256"`
	Files      []bucketSyncLocalFile `json:"files"`
}

func readBucketSyncRestoreReceipt(path string, plan bucketSyncPlan, digest string) (map[string]string, error) {
	file, err := openCustomerFile(path)
	if err != nil {
		return nil, err
	}
	defer closeBucketResource(file)
	var receipt bucketSyncRestoreReceipt
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&receipt); err != nil {
		return nil, fmt.Errorf("decode receipt: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("receipt must contain exactly one JSON object")
	}
	if receipt.Version != bucketSyncRestoreReceiptVersion || receipt.Files == nil {
		return nil, errors.New("invalid restore receipt format")
	}
	if receipt.PlanSHA256 != digest {
		return nil, errors.New("restore receipt does not match the saved plan SHA-256")
	}
	files := make(map[string]bucketSyncLocalFile, len(receipt.Files))
	for _, file := range receipt.Files {
		if _, duplicate := files[file.Path]; duplicate {
			return nil, fmt.Errorf("duplicate restore receipt path %q", file.Path)
		}
		files[file.Path] = file
	}
	checksums := make(map[string]string, len(files))
	for _, entry := range plan.Entries {
		if entry.Action != "would_download" {
			continue
		}
		file, found := files[entry.Path]
		if !found || file.SizeBytes != entry.Remote.SizeBytes || !validBucketFileHash(file.SHA256) {
			return nil, fmt.Errorf("invalid or missing restore receipt entry for %q", entry.Path)
		}
		checksums[entry.Path] = file.SHA256
	}
	if len(checksums) != len(files) {
		return nil, errors.New("restore receipt contains paths outside the saved downloads")
	}
	return checksums, nil
}

func bucketSyncReceiptRepairDigest(plan bucketSyncPlan, digest string, checksums map[string]string, candidateDirectory string) string {
	hash := sha256.New()
	if candidateDirectory != "" {
		_, _ = fmt.Fprintf(hash, "stage-changed\x00%s\x00", candidateDirectory)
	}
	_, _ = fmt.Fprintf(hash, "gregale-bucket-sync-receipt-repair-v1\x00%s\x00%s\x00", digest, plan.Directory)
	// The plan digest binds the path order. Every checksum has the same
	// length, so a reordered receipt preserves the run's identity.
	for _, entry := range plan.Entries {
		if entry.Action == "would_download" {
			_, _ = io.WriteString(hash, checksums[entry.Path])
		}
	}
	return hex.EncodeToString(hash.Sum(nil))
}
