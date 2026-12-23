package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

type bucketBackupVerificationReceipt struct {
	Version           int                     `json:"version"`
	Policy            string                  `json:"policy"`
	Destination       bucketBackupDestination `json:"destination"`
	BackupID          string                  `json:"backup_id"`
	ManifestSHA256    string                  `json:"manifest_sha256"`
	ManifestVersionID string                  `json:"manifest_version_id,omitempty"`
	VerifiedAt        time.Time               `json:"verified_at"`
	Objects           int                     `json:"objects"`
	Bytes             int64                   `json:"bytes"`
}

func readBucketBackupVerificationReceipt(path, policy string, destination bucketBackupDestination) (bucketBackupVerificationReceipt, error) {
	var receipt bucketBackupVerificationReceipt
	file, err := openCustomerFile(path)
	if err != nil {
		return receipt, err
	}
	defer closeBucketResource(file)
	raw, err := io.ReadAll(io.LimitReader(file, bucketBackupPolicyRecordMax+1))
	if err != nil {
		return receipt, err
	}
	if len(raw) > bucketBackupPolicyRecordMax {
		return receipt, errors.New("backup verification receipt exceeds its size limit")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&receipt); err != nil {
		return receipt, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return receipt, errors.New("backup verification receipt contains trailing data")
	}
	if receipt.Version != 1 || receipt.Policy != policy || receipt.Destination != destination ||
		!validBucketUploadID(receipt.BackupID) || !validBucketFileHash(receipt.ManifestSHA256) ||
		receipt.ManifestVersionID != "" && !s3backup.ValidVersionID(receipt.ManifestVersionID) ||
		receipt.VerifiedAt.IsZero() || receipt.VerifiedAt.After(time.Now()) ||
		receipt.Objects < 0 || receipt.Objects > bucketBackupPolicyMaxObjects ||
		receipt.Bytes < 0 || receipt.Bytes > int64(receipt.Objects)*api.MaxObjectUploadBytes {
		return receipt, errors.New("invalid backup verification receipt or mismatched policy or destination")
	}
	return receipt, nil
}
