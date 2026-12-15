package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

const (
	backupPlanVersion = 1
	maxBackupPlanSize = 16 << 10
)

type backupPlan struct {
	Version            int       `json:"version"`
	SourceBucketSHA256 string    `json:"source_bucket_sha256"`
	SourcePrefix       *string   `json:"source_prefix"`
	AsOf               time.Time `json:"as_of,omitzero"`
	InventorySHA256    string    `json:"inventory_sha256"`
}

func readBackupPlan(path string) (*backupPlan, error) {
	body, err := readSnapshotFile(path, "backup plan", maxBackupPlanSize)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(body) {
		return nil, errors.New("backup plan must contain valid UTF-8")
	}
	var plan backupPlan
	if err := json.Unmarshal(body, &plan); err != nil {
		return nil, fmt.Errorf("decode backup plan: %w", err)
	}
	if plan.Version != backupPlanVersion ||
		!objectchecksum.ValidPart("SHA256", plan.SourceBucketSHA256) ||
		!objectchecksum.ValidPart("SHA256", plan.InventorySHA256) {
		return nil, errors.New("invalid backup plan version, source identity, or inventory checksum")
	}
	if plan.SourcePrefix == nil || !validSnapshotSourcePrefix(*plan.SourcePrefix) || plan.AsOf.After(time.Now()) {
		return nil, errors.New("invalid backup plan source prefix or recovery cutoff")
	}
	return &plan, nil
}

func saveBackupPlan(path, scope string, selection backupSelection, objects []listedObject) error {
	checksum, err := backupInventorySHA256(objects)
	if err != nil {
		return err
	}
	body, err := json.Marshal(backupPlan{
		Version: backupPlanVersion, SourceBucketSHA256: scope,
		SourcePrefix: &selection.prefix, AsOf: selection.asOf, InventorySHA256: checksum,
	})
	if err != nil {
		return err
	}
	body = append(body, '\n')
	if len(body) > maxBackupPlanSize {
		return errors.New("backup plan exceeds the file size limit")
	}
	if err := publishSnapshotFile(path, body); !errors.Is(err, os.ErrExist) {
		return err
	}
	existing, err := readSnapshotFile(path, "backup plan", maxBackupPlanSize)
	if err != nil {
		return err
	}
	if !bytes.Equal(existing, body) {
		return errors.New("backup plan path already contains a different record")
	}
	return syncSnapshotDirectory(filepath.Dir(path))
}

func (s backupSelection) verifyPlannedInventory(objects []listedObject) error {
	if s.plannedInventorySHA256 == "" {
		return nil
	}
	checksum, err := backupInventorySHA256(objects)
	if err != nil {
		return err
	}
	if checksum != s.plannedInventorySHA256 {
		return errors.New("source inventory differs from the backup plan, generate a fresh plan with --dry-run --save-plan")
	}
	return nil
}

// Version 1 hashes these fields in key order, including an empty array for an
// empty inventory. Both source inventory readers return entries in key order.
func backupInventorySHA256(objects []listedObject) (string, error) {
	type inventoryEntry struct {
		Key       string    `json:"key"`
		Bytes     int64     `json:"bytes"`
		ETag      string    `json:"etag"`
		VersionID string    `json:"version_id"`
		Modified  time.Time `json:"modified"`
	}
	entries := make([]inventoryEntry, 0, len(objects))
	for _, object := range objects {
		entries = append(entries, inventoryEntry{
			Key: object.Key, Bytes: object.Bytes, ETag: object.ETag,
			VersionID: object.SourceVersionID, Modified: object.Modified.UTC(),
		})
	}
	body, err := json.Marshal(entries)
	if err != nil {
		return "", fmt.Errorf("encode backup inventory: %w", err)
	}
	return digest(body), nil
}
