package main

import (
	"context"
	"crypto/sha256"
	"encoding"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"

	"github.com/onebox-faas/faas/pkg/s3backup"
)

const bucketBackupNullVerifyChunkSize = 64 << 20

type bucketBackupNullVerifyCheckpoint struct {
	ETag   string `json:"etag"`
	SHA256 string `json:"sha256"`
	State  string `json:"state"`
	Size   int64  `json:"size"`
	Offset int64  `json:"offset"`
}

func (j bucketBackupVersionCleanupJournal) verifyLargeNullVersion(ctx context.Context, key, digest string, size, chunkSize int64) (string, error) {
	deletion := bucketBackupVersionDeletion{Key: key, VersionID: s3backup.NullVersionID}
	checkpointKey := j.base + "verification/" + deletion.recordID() + ".json"
	checkpoint, recordETag, err := readBucketBackupRecord[bucketBackupNullVerifyCheckpoint](ctx, j.store, checkpointKey, bucketBackupPolicyRecordMax)
	if err != nil && !errors.Is(err, s3backup.ErrMissing) {
		return "", err
	}

	sum := sha256.New().(interface {
		hash.Hash
		encoding.BinaryMarshaler
		encoding.BinaryUnmarshaler
	})
	if err == nil {
		if checkpoint.SHA256 != digest || checkpoint.Size != size || checkpoint.Offset < 0 ||
			checkpoint.Offset >= size || checkpoint.Offset%chunkSize != 0 || !s3backup.ValidExactETag(recordETag) {
			return "", errors.New("invalid null backup verification checkpoint")
		}
		if checkpoint.Offset > 0 {
			state, err := base64.StdEncoding.DecodeString(checkpoint.State)
			if err != nil || !s3backup.ValidExactETag(checkpoint.ETag) || sum.UnmarshalBinary(state) != nil {
				return "", errors.New("invalid null backup verification checkpoint state")
			}
		} else if checkpoint.ETag != "" || checkpoint.State != "" {
			return "", errors.New("an empty null backup verification checkpoint contains hash state")
		}
	}

	body, etag, err := j.store.OpenNullVersionRange(ctx, key, checkpoint.ETag, checkpoint.Offset, size)
	if checkpoint.Offset != 0 && errors.Is(err, s3backup.ErrPrecondition) {
		// The provider observed a new ETag. Discard the old hash state and
		// replace its checkpoint only after reading from the new object.
		sum.Reset()
		checkpoint.Offset = 0
		body, etag, err = j.store.OpenNullVersionRange(ctx, key, "", 0, size)
	}
	if err != nil {
		return "", err
	}
	defer closeBucketResource(body)
	checkpoint.ETag, checkpoint.SHA256, checkpoint.Size = etag, digest, size

	for checkpoint.Offset < size {
		chunk := min(chunkSize, size-checkpoint.Offset)
		if _, err := io.CopyN(sum, body, chunk); err != nil {
			return "", err
		}
		checkpoint.Offset += chunk
		if checkpoint.Offset == size {
			break
		}
		rawState, err := sum.MarshalBinary()
		if err != nil {
			return "", err
		}
		checkpoint.State = base64.StdEncoding.EncodeToString(rawState)
		recordETag, err = j.saveNullVerifyCheckpoint(ctx, checkpointKey, recordETag, checkpoint)
		if err != nil {
			return "", err
		}
	}
	var extra [1]byte
	n, err := io.ReadFull(body, extra[:])
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if n != 0 || hex.EncodeToString(sum.Sum(nil)) != digest {
		mismatch := errors.New("null backup version differs from the reviewed checksum or size")
		// The saved prefix may contain the bad bytes. Make a subsequent
		// verification read the full object again, even with the same ETag.
		reset := bucketBackupNullVerifyCheckpoint{SHA256: digest, Size: size}
		_, resetErr := j.saveNullVerifyCheckpoint(ctx, checkpointKey, recordETag, reset)
		return "", errors.Join(mismatch, resetErr)
	}
	return etag, nil
}

func (j bucketBackupVersionCleanupJournal) saveNullVerifyCheckpoint(ctx context.Context, key, etag string, checkpoint bucketBackupNullVerifyCheckpoint) (string, error) {
	if err := j.checkGuard(ctx); err != nil {
		return "", err
	}
	raw, err := json.Marshal(checkpoint)
	if err != nil {
		return "", err
	}
	putErr := j.putRecord(ctx, key, etag, raw)
	saved, newETag, err := readBucketBackupRecord[bucketBackupNullVerifyCheckpoint](ctx, j.store, key, bucketBackupPolicyRecordMax)
	if err != nil || saved != checkpoint || !s3backup.ValidExactETag(newETag) {
		return "", errors.Join(putErr, err, errors.New("could not confirm the null backup verification checkpoint"))
	}
	return newETag, nil
}
