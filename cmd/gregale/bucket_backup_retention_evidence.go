package main

import "errors"

type bucketBackupRetentionManifest struct {
	ID      string                            `json:"backup_id"`
	Objects []*bucketBackupRetentionReference `json:"objects"`
}

type bucketBackupRetentionReference struct {
	Key       string `json:"key"`
	VersionID string `json:"version_id,omitempty"`
	OwnerID   string `json:"owner_id"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

func (p bucketBackupRetentionReference) version() bucketBackupPayloadVersion {
	return bucketBackupPayloadVersion{key: p.Key, versionID: p.VersionID}
}

func (p bucketBackupRetentionReference) proof() bucketBackupPayloadProof {
	return bucketBackupPayloadProof{size: p.SizeBytes, digest: p.SHA256}
}

// A nonnil present set limits a retired manifest to ownership evidence for
// remaining payloads. Full manifests also keep borrowed references.
func backupRetentionManifest(manifest bucketBackupManifest, present map[bucketBackupPayloadVersion]bool) *bucketBackupRetentionManifest {
	result := &bucketBackupRetentionManifest{ID: manifest.ID}
	for _, object := range manifest.Objects {
		owner := object.PayloadBackupID
		if owner == "" {
			owner = manifest.ID
		}
		ref := bucketBackupRetentionReference{
			Key: bucketBackupPayloadKey(manifest.ID, object), VersionID: object.PayloadVersionID, OwnerID: owner,
			SHA256: object.SHA256, SizeBytes: object.Source.SizeBytes,
		}
		if present == nil || owner == manifest.ID && present[ref.version()] {
			result.Objects = append(result.Objects, &ref)
		}
	}
	return result
}

type bucketBackupRetentionEvidence map[bucketBackupRetentionReference]*bucketBackupRetentionReference

// Count each distinct payload proof once. Each live manifest keeps its own
// references, including conflicting proofs that must fail ownership checks.
func (e bucketBackupRetentionEvidence) intern(manifest *bucketBackupRetentionManifest) error {
	if manifest == nil {
		return nil
	}
	for i, ref := range manifest.Objects {
		if ref == nil {
			return errors.New("backup inventory contains a missing payload reference")
		}
		if prior := e[*ref]; prior != nil {
			manifest.Objects[i] = prior
			continue
		}
		if len(e) >= bucketBackupRetentionMaxObjects {
			return errors.New("backup inventory exceeds its distinct object evidence limit")
		}
		e[*ref] = ref
	}
	return nil
}
