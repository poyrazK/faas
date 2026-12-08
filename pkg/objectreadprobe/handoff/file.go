// Package handoff defines the file passed from a checked restore receipt to a
// deployment's live object read.
package handoff

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectreadprobe"
)

const (
	Version      = 1
	MaxFileBytes = 16 << 10
)

type File struct {
	Version        int       `json:"version"`
	SnapshotID     string    `json:"snapshot_id"`
	ManifestSHA256 string    `json:"manifest_sha256"`
	VerifiedAt     time.Time `json:"verified_at"`
	ExpiresAt      time.Time `json:"expires_at"`
	Endpoint       string    `json:"endpoint"`
	Region         string    `json:"region"`
	Bucket         string    `json:"bucket"`
	Key            string    `json:"key"`
	SHA256         string    `json:"sha256"`
	Bytes          int64     `json:"bytes"`
}

// Spec checks the file before constructing the existing read-probe command.
// The binding prefix belongs to the deployment and is supplied separately.
func (f File) Spec(prefix string, now time.Time) (objectreadprobe.Spec, error) {
	if f.Version != Version || len(f.SnapshotID) != 26 || !objectchecksum.ValidPart("SHA256", f.ManifestSHA256) {
		return objectreadprobe.Spec{}, errors.New("invalid restore probe file version or manifest identity")
	}
	if f.VerifiedAt.IsZero() || f.VerifiedAt.After(now) || !f.ExpiresAt.After(f.VerifiedAt) {
		return objectreadprobe.Spec{}, errors.New("invalid restore probe verification or expiry time")
	}
	if now.After(f.ExpiresAt) {
		return objectreadprobe.Spec{}, errors.New("restore probe file has expired")
	}
	spec := objectreadprobe.Spec{
		Prefix: prefix, Endpoint: f.Endpoint, Region: f.Region, Bucket: f.Bucket, Key: f.Key, SHA256: f.SHA256,
	}
	if _, ok := objectreadprobe.Parse(spec.Args(), false); !ok || f.Bytes < 0 || f.Bytes > objectreadprobe.MaxBytes {
		return objectreadprobe.Spec{}, errors.New("invalid restore probe destination, object, or checksum")
	}
	return spec, nil
}

func ReadFile(path string) (File, error) {
	var result File
	info, err := os.Lstat(path)
	if err != nil {
		return result, err
	}
	if !info.Mode().IsRegular() || info.Size() > MaxFileBytes {
		return result, errors.New("restore probe file must be a regular file within 16 KiB")
	}
	file, err := os.Open(path) //nolint:forbidigo // Verify the same regular file before reading its bounded contents.
	if err != nil {
		return result, err
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil {
		return result, err
	}
	if !os.SameFile(info, opened) {
		return result, errors.New("restore probe file changed while opening it")
	}
	body, err := io.ReadAll(io.LimitReader(file, MaxFileBytes+1))
	if err != nil {
		return result, err
	}
	if len(body) > MaxFileBytes || !utf8.Valid(body) {
		return result, errors.New("restore probe file must be valid UTF-8 within 16 KiB")
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return result, fmt.Errorf("decode restore probe file: %w", err)
	}
	return result, nil
}
