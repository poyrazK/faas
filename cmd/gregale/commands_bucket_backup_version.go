package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/onebox-faas/faas/pkg/s3backup"
)

type bucketBackupVersionWriter interface {
	RequireVersioned(context.Context) error
	OpenCurrentVersion(context.Context, string) (io.ReadCloser, string, error)
	PutVersion(context.Context, string, io.Reader, int64) (string, error)
	UploadVersion(context.Context, string, string, int64, func(io.Writer) error) (string, error)
}

type bucketBackupVersionReader interface {
	OpenVersion(context.Context, string, string) (io.ReadCloser, error)
}

type bucketBackupVersionPin struct {
	SHA256    string `json:"sha256"`
	VersionID string `json:"version_id"`
}

func (path localBucketBackupCheckpoints) loadPin(_ context.Context, name string) (bucketBackupVersionPin, error) {
	var pin bucketBackupVersionPin
	err := readBucketSyncCheckpoint(filepath.Join(string(path), name+".version.json"), &pin)
	return pin, err
}

func (path localBucketBackupCheckpoints) savePin(_ context.Context, name string, pin bucketBackupVersionPin) error {
	return writeBucketSyncCheckpoint(filepath.Join(string(path), name+".version.json"), pin)
}

func (c remoteBucketBackupCheckpoints) loadPin(ctx context.Context, name string) (bucketBackupVersionPin, error) {
	pin, _, err := readBucketBackupRecord[bucketBackupVersionPin](ctx, c.target, c.base+name+".version.json", bucketBackupPolicyRecordMax)
	return pin, err
}

func (c remoteBucketBackupCheckpoints) savePin(ctx context.Context, name string, pin bucketBackupVersionPin) error {
	saved, err := saveBucketBackupRecord(ctx, c.target, c.base+name+".version.json", pin, bucketBackupPolicyRecordMax)
	if err == nil && saved != pin {
		return errors.New("backup version differs from the durable checkpoint")
	}
	return err
}

func backupCheckpointMissing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, s3backup.ErrMissing)
}

func requireVersionedBackupDestination(ctx context.Context, target bucketBackupStore, timeout time.Duration, enabled bool) error {
	if !enabled {
		return nil
	}
	writer, ok := target.(bucketBackupVersionWriter)
	if !ok {
		return errors.New("backup destination does not support versioned writes")
	}
	setup, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return writer.RequireVersioned(setup)
}

func openBucketBackupObject(ctx context.Context, target bucketBackupReader, key, version string) (io.ReadCloser, error) {
	if version == "" {
		return target.Open(ctx, key)
	}
	if version == s3backup.NullVersionID {
		reader, ok := target.(interface {
			OpenNullVersion(context.Context, string) (io.ReadCloser, string, error)
		})
		if !ok {
			return nil, errors.New("backup destination does not support reading null versions")
		}
		body, _, err := reader.OpenNullVersion(ctx, key)
		return body, err
	}
	reader, ok := target.(bucketBackupVersionReader)
	if !ok {
		return nil, errors.New("backup destination does not support reading exact versions")
	}
	return reader.OpenVersion(ctx, key, version)
}

func copyBucketBackupPayload(ctx context.Context, target bucketBackupReader, id string, object bucketBackupObject, dst io.Writer) error {
	return copyVerifiedBucketBackupBytesAt(ctx, target, bucketBackupPayloadKey(id, object), object.PayloadVersionID,
		object.Source.SizeBytes, object.SHA256, dst)
}

func verifyBucketBackupObjectWrite(ctx context.Context, target bucketBackupStore, checkpoints bucketBackupCheckpoints,
	name, key string, size int64, digest, written string, versioned bool,
) (string, error) {
	if !versioned {
		return "", copyVerifiedBucketBackupBytes(ctx, target, key, size, digest, io.Discard)
	}
	return verifyBucketBackupWrite(ctx, target, checkpoints, name, key, size, digest, written)
}

// A persisted pin or a version returned by a successful write takes precedence.
// When an acknowledgement is lost, verify and pin the version from the same GET.
func verifyBucketBackupWrite(ctx context.Context, target bucketBackupStore, checkpoints bucketBackupCheckpoints,
	name, key string, size int64, digest, written string,
) (string, error) {
	pin, err := checkpoints.loadPin(ctx, name)
	if err == nil {
		if pin.SHA256 != digest || !s3backup.ValidVersionID(pin.VersionID) {
			return "", errors.New("invalid backup version checkpoint")
		}
	} else if !backupCheckpointMissing(err) {
		return "", err
	} else if s3backup.ValidVersionID(written) {
		pin = bucketBackupVersionPin{SHA256: digest, VersionID: written}
		if err := checkpoints.savePin(ctx, name, pin); err != nil {
			return "", err
		}
	} else {
		writer, ok := target.(bucketBackupVersionWriter)
		if !ok {
			return "", errors.New("backup destination does not support reading current version IDs")
		}
		body, version, err := writer.OpenCurrentVersion(ctx, key)
		if err != nil {
			return "", err
		}
		defer closeBucketResource(body)
		if err := copyVerifiedBucketBackupPayload(ctx, body, size, digest, io.Discard); err != nil {
			return "", err
		}
		if !s3backup.ValidVersionID(version) {
			return "", errors.New("backup destination did not return an immutable version ID")
		}
		return version, checkpoints.savePin(ctx, name, bucketBackupVersionPin{SHA256: digest, VersionID: version})
	}
	if err := copyVerifiedBucketBackupBytesAt(ctx, target, key, pin.VersionID, size, digest, io.Discard); err != nil {
		// The caller may recreate a missing current key only before a pin exists.
		if errors.Is(err, s3backup.ErrMissing) {
			return "", errors.New("recorded backup version is missing")
		}
		return "", err
	}
	return pin.VersionID, nil
}

func printBucketBackupManifestVersion(version string) int {
	if version != "" {
		if _, err := fmt.Fprintf(osStdout, "Manifest version ID: %s\n", version); err != nil {
			return printErr("Could not write backup receipt", err)
		}
	}
	return 0
}
