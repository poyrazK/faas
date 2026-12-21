package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	bolt "go.etcd.io/bbolt"
)

var (
	verifyCheckpointBucket = []byte("verify-v1")
	verifyManifestKey      = []byte("manifest")
	verifyObjectsBucket    = []byte("verified")
)

type verifyCheckpointState struct {
	VaultScope     string `json:"vault_scope"`
	SnapshotID     string `json:"snapshot_id"`
	ManifestSHA256 string `json:"manifest_sha256"`
}

type snapshotVerificationProof struct {
	VersionID      string `json:"version_id"`
	ETag           string `json:"etag"`
	Bytes          int64  `json:"bytes"`
	MetadataSHA256 string `json:"metadata_sha256"`
}

func (v snapshotVerificationProof) valid() bool {
	return v.VersionID != "" && !strings.EqualFold(v.VersionID, "null") && len(v.VersionID) <= 4096 &&
		!strings.ContainsFunc(v.VersionID, func(r rune) bool { return r < 32 || r == 127 }) &&
		validSnapshotPartETag(v.ETag) && len(v.ETag) >= 3 && v.ETag[0] == '"' && v.ETag[len(v.ETag)-1] == '"' &&
		!strings.ContainsRune(v.ETag[1:len(v.ETag)-1], '"') && v.Bytes >= 0 && v.Bytes <= maxSnapshotObjectBytes &&
		objectchecksum.ValidPart("SHA256", v.MetadataSHA256)
}

func snapshotObjectProof(version, etag string, size int64, headers *s3.GetObjectOutput) snapshotVerificationProof {
	if aws.ToInt32(headers.MissingMeta) != 0 {
		return snapshotVerificationProof{}
	}
	return snapshotVerificationProof{
		VersionID: version, ETag: etag, Bytes: size, MetadataSHA256: snapshotMetadataDigest(headers),
	}
}

type verifyCheckpoint struct {
	snapshotCheckpoint
	state verifyCheckpointState
}

func openVerifyCheckpoint(path, scope, id string) (*verifyCheckpoint, error) {
	common, err := openSnapshotCheckpoint(path, verifyCheckpointBucket)
	if err != nil {
		return nil, err
	}
	checkpoint := &verifyCheckpoint{
		snapshotCheckpoint: common,
		state:              verifyCheckpointState{VaultScope: scope, SnapshotID: id},
	}
	err = checkpoint.db.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(verifyCheckpointBucket)
		if bucket == nil {
			return nil
		}
		data := bucket.Get(verifyManifestKey)
		var state verifyCheckpointState
		if len(data) > 4096 || json.Unmarshal(data, &state) != nil ||
			!objectchecksum.ValidPart("SHA256", state.ManifestSHA256) || bucket.Bucket(verifyObjectsBucket) == nil {
			return errors.New("invalid verification checkpoint")
		}
		if state.VaultScope != scope || state.SnapshotID != id {
			return errors.New("verification checkpoint belongs to a different vault or snapshot")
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

func (c *verifyCheckpoint) bindManifest(manifest snapshotManifest) error {
	if c.state.SnapshotID != manifest.ID {
		return errors.New("verification checkpoint belongs to a different snapshot")
	}
	if c.state.ManifestSHA256 != "" {
		if c.state.ManifestSHA256 != manifest.manifestSHA256 {
			return errors.New("vault manifest changed since the verification checkpoint")
		}
		return nil
	}
	state := c.state
	state.ManifestSHA256 = manifest.manifestSHA256
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := c.db.Update(func(tx *bolt.Tx) error {
		bucket, err := tx.CreateBucket(verifyCheckpointBucket)
		if err != nil {
			return err
		}
		if _, err := bucket.CreateBucket(verifyObjectsBucket); err != nil {
			return err
		}
		return bucket.Put(verifyManifestKey, data)
	}); err != nil {
		return fmt.Errorf("save verification manifest: %w", err)
	}
	c.state = state
	return nil
}

func (c *verifyCheckpoint) readProof(key string) (snapshotVerificationProof, error) {
	var proof snapshotVerificationProof
	err := c.db.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(verifyCheckpointBucket).Bucket(verifyObjectsBucket)
		if data := bucket.Get([]byte(key)); data != nil &&
			(len(data) > 32<<10 || json.Unmarshal(data, &proof) != nil || !proof.valid()) {
			return errors.New("invalid object proof in verification checkpoint")
		}
		return nil
	})
	return proof, err
}

func (c *verifyCheckpoint) saveProof(key string, proof snapshotVerificationProof) error {
	return c.db.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(verifyCheckpointBucket).Bucket(verifyObjectsBucket)
		if !proof.valid() {
			return bucket.Delete([]byte(key))
		}
		data, err := json.Marshal(proof)
		if err != nil {
			return err
		}
		return bucket.Put([]byte(key), data)
	})
}
