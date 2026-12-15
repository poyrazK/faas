package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectstorage"
)

type bucketSyncVerification struct {
	Type   string `json:"type"`
	Local  string `json:"local_sha256"`
	Remote string `json:"remote_sha256"`
}

type bucketSyncChecksumReader interface {
	GetBucketObjectSyncChecksum(ctx context.Context, slug, bucket, key, etag string) (api.ObjectSyncChecksum, error)
	GetBucketObjectVersionSyncChecksum(ctx context.Context, slug, bucket, key, versionID string) (api.ObjectSyncChecksum, error)
}

func verifyBucketSyncPlan(ctx context.Context, c bucketSyncChecksumReader, plan *bucketSyncPlan) error {
	pull := plan.Direction == "pull"
	mismatchAction := "would_replace"
	var root *os.Root
	var err error
	if pull {
		root, err = openBucketSyncPullRoot(plan.Directory, false)
		mismatchAction = "differs"
	} else {
		root, err = openBucketSyncRoot(plan.Directory)
	}
	if err != nil {
		return err
	}
	if root == nil {
		return nil
	}
	defer closeBucketResource(root)
	for i := range plan.Entries {
		entry := &plan.Entries[i]
		if entry.Action != "needs_verification" || entry.Local.SizeBytes > api.MaxObjectUploadBytes {
			continue
		}
		selected := api.ObjectSignRequest{Method: http.MethodGet, IfMatch: entry.Remote.ETag, ChecksumMode: "ENABLED"}
		if !selected.ValidSignedChecksumRead() {
			continue
		}
		var remote api.ObjectSyncChecksum
		var err error
		versionID := entry.Remote.VersionID
		if versionID == "" {
			remote, err = c.GetBucketObjectSyncChecksum(ctx, plan.App, plan.Bucket, entry.Key, entry.Remote.ETag)
		} else {
			remote, err = c.GetBucketObjectVersionSyncChecksum(ctx, plan.App, plan.Bucket, entry.Key, versionID)
		}
		if err != nil {
			var problem *api.APIError
			if errors.As(err, &problem) {
				// Older endpoints require If-Match and reject version-only requests.
				legacy := versionID != "" && problem.Problem.Status == http.StatusBadRequest && problem.Problem.Code == "object_storage_invalid"
				if legacy || problem.Problem.Status == http.StatusNotFound ||
					problem.Problem.Status == http.StatusPreconditionFailed || problem.Problem.Code == "object_storage_unsupported" {
					continue
				}
			}
			return fmt.Errorf("read checksum for %q: %w", entry.Key, err)
		}
		if remote.VersionID != versionID || remote.ETag != entry.Remote.ETag || remote.SizeBytes != entry.Remote.SizeBytes {
			continue
		}
		if err := compareBucketSyncChecksum(ctx, root, entry, remote, mismatchAction); err != nil {
			if pull && errors.Is(err, errBucketSyncSourceChanged) {
				continue
			}
			return fmt.Errorf("verify %q: %w", entry.Key, err)
		}
	}
	return nil
}

func compareBucketSyncChecksum(ctx context.Context, root *os.Root, entry *bucketSyncEntry, remote api.ObjectSyncChecksum, mismatchAction string) error {
	var proof bucketSyncVerification
	var fingerprint string
	var err error
	switch {
	case remote.MultipartChecksum == nil && objectchecksum.ValidPart("SHA256", remote.SHA256):
		fingerprint, err = copyBucketSyncSource(ctx, root, *entry.Local, io.Discard)
		proof = bucketSyncVerification{Type: objectchecksum.FullObject, Local: bucketSyncDigestBase64(fingerprint), Remote: remote.SHA256}
	case remote.SHA256 == "" && validBucketDownloadManifest(remote.MultipartChecksum, remote.SizeBytes):
		fingerprint, proof.Local, err = bucketSyncMultipartFingerprint(ctx, root, *entry.Local, remote.MultipartChecksum)
		proof.Type, proof.Remote = objectchecksum.Composite, remote.MultipartChecksum.ChecksumSHA256
	default:
		return nil
	}
	if err != nil {
		return err
	}
	entry.Local.SHA256, entry.Verification = fingerprint, &proof
	entry.Action = mismatchAction
	if proof.Local == proof.Remote {
		entry.Action = "unchanged"
	}
	return nil
}

func bucketSyncMultipartFingerprint(ctx context.Context, root *os.Root, local bucketSyncLocalFile, remote *api.ObjectMultipartDownloadChecksum) (string, string, error) {
	parts := make([]objectchecksum.Part, 0, len(remote.Parts))
	fingerprint, err := readBucketSyncSource(ctx, root, local, func(r io.Reader) error {
		for _, part := range remote.Parts {
			digest := sha256.New()
			if _, err := io.CopyN(digest, r, part.SizeBytes); err != nil {
				if errors.Is(err, io.EOF) {
					return errBucketSyncSourceChanged
				}
				return err
			}
			parts = append(parts, objectchecksum.Part{Number: part.PartNumber, Size: part.SizeBytes, Value: base64.StdEncoding.EncodeToString(digest.Sum(nil))})
		}
		return nil
	})
	if err != nil {
		return "", "", err
	}
	digest, err := objectchecksum.Build(objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}, parts)
	return fingerprint, digest.Value, err
}

func validateBucketSyncVerification(entry bucketSyncEntry, mismatchAction string) error {
	if entry.Remote == nil || entry.Local.SizeBytes != entry.Remote.SizeBytes || entry.Local.SizeBytes > api.MaxObjectUploadBytes ||
		!objectstorage.ValidExactETag(entry.Remote.ETag) || !validBucketFileHash(entry.Local.SHA256) {
		return errors.New("verification requires equal sizes, an exact ETag and a source fingerprint")
	}
	proof := entry.Verification
	switch proof.Type {
	case objectchecksum.FullObject:
		if proof.Local != bucketSyncDigestBase64(entry.Local.SHA256) || !objectchecksum.ValidPart("SHA256", proof.Remote) {
			return errors.New("invalid full-object SHA-256 comparison")
		}
	case objectchecksum.Composite:
		policy := objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}
		count := objectstorage.ChecksumPartCount(proof.Remote)
		if !(objectchecksum.Digest{Policy: policy, Value: proof.Local}).Valid(count) ||
			!(objectchecksum.Digest{Policy: policy, Value: proof.Remote}).Valid(count) {
			return errors.New("invalid multipart SHA-256 comparison")
		}
	default:
		return errors.New("unknown checksum comparison type")
	}
	action := mismatchAction
	if proof.Local == proof.Remote {
		action = "unchanged"
	}
	if action != entry.Action {
		return errors.New("action differs from the verified checksum comparison")
	}
	return nil
}

func bucketSyncDigestBase64(fingerprint string) string {
	bytes, err := hex.DecodeString(fingerprint)
	if err != nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(bytes)
}
