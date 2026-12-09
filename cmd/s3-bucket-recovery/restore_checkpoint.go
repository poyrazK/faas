package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/objectchecksum"
	bolt "go.etcd.io/bbolt"
)

var (
	restoreCheckpointBucket = []byte("restore-v1")
	restoreManifestKey      = []byte("manifest")
)

type restoreCheckpointState struct {
	Scope                   string    `json:"scope"`
	SnapshotID              string    `json:"snapshot_id"`
	ManifestSHA256          string    `json:"manifest_sha256"`
	PrefixSHA256            string    `json:"prefix_sha256,omitempty"`
	DestinationPrefixSHA256 string    `json:"destination_prefix_sha256,omitempty"`
	KeysSHA256              string    `json:"keys_sha256,omitempty"`
	RehearsalStartedAt      time.Time `json:"rehearsal_started_at,omitzero"`
}

type restoreCheckpoint struct {
	snapshotMultipartCheckpoint
	state restoreCheckpointState
}

func openRestoreCheckpoint(path, scope, id string, selection restoreSelection) (*restoreCheckpoint, error) {
	common, err := openSnapshotMultipartCheckpoint(path, restoreCheckpointBucket)
	if err != nil {
		return nil, err
	}
	expected := restoreCheckpointState{Scope: scope, SnapshotID: id}
	if selection.prefix != "" {
		expected.PrefixSHA256 = digest([]byte(selection.prefix))
	}
	if selection.destinationPrefix != "" {
		expected.DestinationPrefixSHA256 = digest([]byte(selection.destinationPrefix))
	}
	if selection.keys != nil {
		// Valid snapshot keys exclude NUL, so it unambiguously delimits the set.
		expected.KeysSHA256 = digest([]byte(strings.Join(selection.sortedKeys(), "\x00")))
	}
	checkpoint := &restoreCheckpoint{
		snapshotMultipartCheckpoint: common,
		state:                       expected,
	}
	err = checkpoint.db.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(restoreCheckpointBucket)
		if bucket == nil {
			return nil
		}
		data := bucket.Get(restoreManifestKey)
		var state restoreCheckpointState
		if len(data) > 4096 || json.Unmarshal(data, &state) != nil || !objectchecksum.ValidPart("SHA256", state.ManifestSHA256) {
			return errors.New("invalid restore checkpoint manifest")
		}
		if state.Scope != scope {
			return errors.New("restore checkpoint belongs to a different vault or restore bucket")
		}
		if state.SnapshotID != id {
			return errors.New("restore checkpoint belongs to a different snapshot")
		}
		if state.PrefixSHA256 != expected.PrefixSHA256 {
			return errors.New("restore checkpoint belongs to a different prefix selection")
		}
		if state.DestinationPrefixSHA256 != expected.DestinationPrefixSHA256 {
			return errors.New("restore checkpoint belongs to a different destination prefix")
		}
		if state.KeysSHA256 != expected.KeysSHA256 {
			return errors.New("restore checkpoint belongs to a different exact key selection")
		}
		checkpoint.state = state
		return nil
	})
	if err != nil {
		_ = checkpoint.db.Close()
		return nil, err
	}
	return checkpoint, nil
}

func (c *restoreCheckpoint) bindManifest(manifest snapshotManifest, selection restoreSelection, rehearsalStart time.Time) error {
	if c.state.SnapshotID != manifest.ID {
		return errors.New("restore checkpoint belongs to a different snapshot")
	}
	if c.state.ManifestSHA256 != "" {
		if c.state.RehearsalStartedAt.IsZero() != rehearsalStart.IsZero() {
			return errors.New("checkpoint belongs to a different restore operation")
		}
		if c.state.ManifestSHA256 != manifest.manifestSHA256 {
			return errors.New("vault manifest changed since the restore checkpoint")
		}
		if upload := c.multipart; upload != nil && !slices.ContainsFunc(manifest.Objects, func(entry snapshotEntry) bool {
			return selection.destinationKey(entry.Key) == upload.Key && entry.Bytes == upload.Size
		}) {
			return errors.New("checkpoint multipart upload is outside the restore manifest")
		}
		return nil
	}
	state := c.state
	state.ManifestSHA256 = manifest.manifestSHA256
	state.RehearsalStartedAt = rehearsalStart
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := c.db.Update(func(tx *bolt.Tx) error {
		bucket, err := tx.CreateBucket(restoreCheckpointBucket)
		if err != nil {
			return err
		}
		return bucket.Put(restoreManifestKey, data)
	}); err != nil {
		return fmt.Errorf("save restore manifest: %w", err)
	}
	c.state = state
	return nil
}
