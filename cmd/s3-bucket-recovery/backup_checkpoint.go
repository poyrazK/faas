package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

var (
	backupCheckpointBucket = []byte("backup-v1")
	backupInventoryKey     = []byte("inventory")
	backupManifestKey      = []byte("manifest")
)

type backupCheckpointState struct {
	Scope                  string         `json:"scope"`
	SnapshotID             string         `json:"snapshot_id"`
	SourceBucketSHA256     string         `json:"source_bucket_sha256,omitempty"`
	SourcePrefix           string         `json:"source_prefix,omitempty"`
	AsOf                   time.Time      `json:"as_of,omitzero"`
	StartedAt              time.Time      `json:"started_at"`
	Inventory              []listedObject `json:"inventory"`
	SigningKeySHA256       string         `json:"signing_key_sha256,omitempty"`
	PlannedInventorySHA256 string         `json:"planned_inventory_sha256,omitempty"`
}

type backupCheckpoint struct {
	snapshotMultipartCheckpoint
	scope    string
	state    backupCheckpointState
	manifest []byte
}

func openBackupCheckpoint(path, scope string) (*backupCheckpoint, error) {
	common, err := openSnapshotMultipartCheckpoint(path, backupCheckpointBucket)
	if err != nil {
		return nil, err
	}
	checkpoint := &backupCheckpoint{snapshotMultipartCheckpoint: common, scope: scope}
	err = checkpoint.db.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(backupCheckpointBucket)
		if bucket == nil {
			return nil
		}
		data := bucket.Get(backupInventoryKey)
		if len(data) > maxSnapshotCheckpointBytes/4 {
			return errors.New("backup checkpoint inventory exceeds the size limit")
		}
		if err := json.Unmarshal(data, &checkpoint.state); err != nil ||
			!validSnapshotID(checkpoint.state.SnapshotID) || !validSnapshotSourcePrefix(checkpoint.state.SourcePrefix) || checkpoint.state.StartedAt.IsZero() ||
			len(checkpoint.state.Inventory) > maxSnapshotObjects {
			return errors.New("invalid backup checkpoint inventory")
		}
		if checkpoint.state.SourceBucketSHA256 != "" && !objectchecksum.ValidPart("SHA256", checkpoint.state.SourceBucketSHA256) {
			return errors.New("invalid backup checkpoint source bucket identity")
		}
		if !checkpoint.state.AsOf.IsZero() &&
			(checkpoint.state.SourceBucketSHA256 == "" || checkpoint.state.AsOf.After(checkpoint.state.StartedAt)) {
			return errors.New("invalid backup checkpoint cutoff")
		}
		if sum := checkpoint.state.PlannedInventorySHA256; sum != "" {
			if !objectchecksum.ValidPart("SHA256", sum) || checkpoint.state.SourceBucketSHA256 == "" {
				return errors.New("invalid backup checkpoint plan checksum")
			}
			if err := (backupSelection{plannedInventorySHA256: sum}).verifyPlannedInventory(checkpoint.state.Inventory); err != nil {
				return fmt.Errorf("validate backup checkpoint plan: %w", err)
			}
		}
		if checkpoint.state.Scope != scope {
			return errors.New("backup checkpoint belongs to a different source or vault bucket")
		}
		manifest := bucket.Get(backupManifestKey)
		if len(manifest) > maxManifestBytes {
			return errors.New("backup checkpoint manifest exceeds the size limit")
		}
		checkpoint.manifest = bytes.Clone(manifest)
		if upload := checkpoint.multipart; upload != nil &&
			(!strings.HasPrefix(upload.Key, snapshotPrefix+checkpoint.state.SnapshotID+"/objects/") || len(checkpoint.manifest) != 0) {
			return errors.New("invalid backup checkpoint multipart upload")
		}
		return nil
	})
	if err != nil {
		_ = checkpoint.db.Close()
		return nil, err
	}
	return checkpoint, nil
}

func (c *backupCheckpoint) saveInventory(manifest snapshotManifest, objects []listedObject, signingKeySHA256, plannedInventorySHA256 string) error {
	state := backupCheckpointState{
		Scope: c.scope, SnapshotID: manifest.ID, SourceBucketSHA256: manifest.SourceBucketSHA256,
		SourcePrefix: manifest.SourcePrefix, AsOf: manifest.AsOf, StartedAt: manifest.StartedAt,
		Inventory: objects, SigningKeySHA256: signingKeySHA256,
		PlannedInventorySHA256: plannedInventorySHA256,
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if len(data) > maxSnapshotCheckpointBytes/4 {
		return errors.New("backup checkpoint inventory exceeds the size limit")
	}
	if err := c.db.Update(func(tx *bolt.Tx) error {
		bucket, err := tx.CreateBucket(backupCheckpointBucket)
		if err != nil {
			return err
		}
		return bucket.Put(backupInventoryKey, data)
	}); err != nil {
		return fmt.Errorf("save backup inventory: %w", err)
	}
	c.state = state
	return nil
}

func (c *backupCheckpoint) saveManifest(body []byte) error {
	return c.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(backupCheckpointBucket).Put(backupManifestKey, body)
	})
}
