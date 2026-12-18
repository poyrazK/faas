package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectnode"
)

func TestReplicaPreflightResumesVerificationCheckpoint(t *testing.T) {
	primary, directory, source := followFixture(t, false)
	body := strings.Repeat("x", 4*api.ObjectNodeBackupBufferBytes)
	object, err := primary.Put(t.Context(), "test-bucket", "large", strings.NewReader(body), int64(len(body)), objectnode.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	catchUp := func() {
		t.Helper()
		report, err := objectnode.CatchUpReplica(t.Context(), directory, source, objectnode.CatchUpOptions{
			MaxEntries: api.ObjectNodeReplicationBatch, MaxBytes: api.ObjectNodeReplicationStepBytes,
		})
		if err != nil || !report.CaughtUp {
			t.Fatal(report, err)
		}
	}
	catchUp()
	checkpoint := filepath.Join(t.TempDir(), "verification.db")
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	var canceledDuringScan bool
	first, err := objectnode.ReplicaPreflightWithOptions(ctx, directory, source, objectnode.ReplicaPreflightOptions{
		VerifyData: true, VerifyWorkers: 4, VerifyCheckpoint: checkpoint, VerifyBytesPerSecond: api.ObjectNodeBackupBufferBytes,
		VerifyProgress: func(p objectnode.ReplicaVerificationProgress) {
			if p.Phase == "payloads" && p.FilesVerified > 0 && p.BytesRead > p.BytesVerified {
				canceledDuringScan = true
				cancel()
			}
		},
	})
	partial := first.Verification
	if !canceledDuringScan || !errors.Is(err, context.Canceled) || first.Reason != "data_verification_canceled" ||
		partial == nil || partial.FilesVerified == 0 || partial.FilesReused != 0 {
		t.Fatal("expected a canceled scan with completed work", first.Reason, partial, err)
	}

	var progress objectnode.ReplicaVerificationProgress
	options := objectnode.ReplicaPreflightOptions{
		VerifyData: true, VerifyWorkers: 2, VerifyCheckpoint: checkpoint,
		VerifyProgress: func(p objectnode.ReplicaVerificationProgress) { progress = p },
	}
	complete := func() *objectnode.ReplicaDataVerification {
		t.Helper()
		report, err := objectnode.ReplicaPreflightWithOptions(t.Context(), directory, source, options)
		if err != nil || report.Verification == nil || report.Verification.State != "verified" {
			t.Fatal(report.Reason, report.Verification, err)
		}
		return report.Verification
	}
	resumed := complete()
	if resumed.FilesReused != partial.FilesVerified || resumed.BytesReused != partial.BytesVerified ||
		resumed.FilesReused >= resumed.FilesVerified || progress.BytesRead != resumed.BytesVerified-resumed.BytesReused ||
		progress.FilesReused != resumed.FilesReused || progress.BytesReused != resumed.BytesReused {
		t.Fatal("resume did not reuse exactly the completed checksums", partial, resumed, progress)
	}

	blob := filepath.Join(directory, "replication", "blobs", object.SHA256+".data")
	replacement := filepath.Join(filepath.Dir(directory), "replacement")
	if err := os.WriteFile(replacement, []byte(strings.Repeat("y", len(body))), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, blob); err != nil {
		t.Fatal(err)
	}
	corrupt, err := objectnode.ReplicaPreflightWithOptions(t.Context(), directory, source, options)
	if !errors.Is(err, objectnode.ErrDigest) || corrupt.Verification == nil ||
		corrupt.Verification.FailedPath != "replication/blobs/"+object.SHA256+".data" {
		t.Fatal("a cached checksum hid a same-size replacement", corrupt.Reason, corrupt.Verification, err)
	}
	serial, err := objectnode.ReplicaPreflightWithOptions(t.Context(), directory, source, objectnode.ReplicaPreflightOptions{VerifyData: true})
	if !errors.Is(err, objectnode.ErrDigest) || serial.Verification == nil || serial.Verification.FailedPath != corrupt.Verification.FailedPath {
		t.Fatal("serial and parallel verification disagreed on the corrupt file", serial.Reason, serial.Verification, err)
	}
	if err := os.WriteFile(blob, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	rehash := complete()
	if rehash.FilesReused != resumed.FilesVerified-1 || progress.BytesRead != int64(len(body)) {
		t.Fatal("expected only the changed blob to be reread", rehash, progress)
	}

	if _, err := primary.Put(t.Context(), "test-bucket", "next", strings.NewReader("new"), 3, objectnode.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	catchUp()
	advanced := complete()
	if advanced.FilesReused != 0 || progress.BytesRead != advanced.BytesVerified {
		t.Fatal("journal advancement should invalidate the previous position", advanced, progress)
	}
}

func TestReplicaPreflightCheckpointRejectsForeignAndUnsafePaths(t *testing.T) {
	_, directory, source := followFixture(t, false)
	checkpoint := filepath.Join(t.TempDir(), "verification.db")
	options := objectnode.ReplicaPreflightOptions{VerifyData: true, VerifyCheckpoint: checkpoint}
	if _, err := objectnode.ReplicaPreflightWithOptions(t.Context(), directory, source, options); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	_, foreign, foreignSource := followFixture(t, false)
	report, err := objectnode.ReplicaPreflightWithOptions(t.Context(), foreign, foreignSource, options)
	if !errors.Is(err, objectnode.ErrInvalid) || !strings.Contains(err.Error(), "different follower or stream") || report.Reason != "data_verification_failed" {
		t.Fatal("a foreign follower used the checkpoint", report.Reason, err)
	}
	after, err := os.ReadFile(checkpoint)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("the foreign follower modified the checkpoint", err)
	}

	alias := filepath.Join(t.TempDir(), "directory-alias")
	if err := os.Symlink(directory, alias); err != nil {
		t.Fatal(err)
	}
	options.VerifyCheckpoint = filepath.Join(alias, "verification.db")
	if _, err := objectnode.ReplicaPreflightWithOptions(t.Context(), directory, source, options); !errors.Is(err, objectnode.ErrInvalid) {
		t.Fatal("accepted a checkpoint inside the follower through a directory alias", err)
	}
	if _, err := os.Lstat(options.VerifyCheckpoint); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created a checkpoint inside the follower", err)
	}

	options.VerifyCheckpoint = filepath.Join(t.TempDir(), "unrelated")
	if err := os.WriteFile(options.VerifyCheckpoint, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := objectnode.ReplicaPreflightWithOptions(t.Context(), directory, source, options); !errors.Is(err, objectnode.ErrInvalid) {
		t.Fatal("used an existing unrelated file", err)
	}
	if info, err := os.Stat(options.VerifyCheckpoint); err != nil || info.Size() != 0 {
		t.Fatal("modified an existing unrelated file", err)
	}

	options.VerifyCheckpoint = checkpoint
	options.VerifyMaxIssues = 32
	if err := os.WriteFile(filepath.Join(directory, "unexpected"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	report, err = objectnode.ReplicaPreflightWithOptions(t.Context(), directory, source, options)
	if !errors.Is(err, objectnode.ErrCorrupt) || report.Verification == nil ||
		report.Verification.Phase != "paths" || report.Verification.FailedPath != "unexpected" || report.Verification.FilesReused != 0 ||
		report.Verification.ScanStatus != "incomplete" || len(report.Verification.Issues) != 0 {
		t.Fatal("resume skipped its layout checks", report.Reason, report.Verification, err)
	}
}
