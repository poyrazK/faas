package objectnode

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

func TestReplicaPreflightVerifiesDataWithoutCleaningTemporaryFiles(t *testing.T) {
	primary, directory := replicationPair(t)
	source := localReplicationSource{primary}
	if _, err := receiptPut(t, primary, "key", "payload", uuid.NewString(), PutOptions{}); err != nil {
		t.Fatal(err)
	}
	upload := newMultipart(t, primary, objectchecksum.Policy{})
	multipartPart(t, primary, upload, 1, []byte("part payload"))
	catchUpTestReplica(t, primary, directory)

	var temporary []string
	for _, subdir := range []string{"receipts", "replication/log", "replication/transfer", "scrub/findings"} {
		path := filepath.Join(directory, subdir, ".tmp-"+uuid.NewString())
		if err := os.WriteFile(path, []byte("unpublished"), 0o600); err != nil {
			t.Fatal(err)
		}
		temporary = append(temporary, path)
	}
	files, size := 0, int64(0)
	if err := walkBackupTree(t.Context(), directory, "", 0, func(path string, info os.FileInfo) error {
		if info.Mode().IsRegular() && path != ".lock" && path != recoveryIndexName && path != catalogIndexName &&
			!strings.HasPrefix(filepath.Base(path), ".tmp-") {
			files++
			size += info.Size()
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	checkpoint := filepath.Join(directory, "replication", "state.json")
	before := readScrubRepairTestFile(t, checkpoint)
	report, err := ReplicaPreflightWithOptions(t.Context(), directory, source, ReplicaPreflightOptions{VerifyData: true})
	check := report.Verification
	if err != nil || report.Reason != ReplicaPreflightFenceRequired || check == nil || check.State != "verified" ||
		check.FilesVerified != files || check.BytesVerified != size || check.ElapsedMS <= 0 || check.TemporaryFiles != len(temporary) {
		t.Fatal(report.Reason, check, err)
	}
	for _, path := range temporary {
		if got := readScrubRepairTestFile(t, path); string(got) != "unpublished" {
			t.Fatal("preflight changed an unpublished file", path)
		}
	}
	if !bytes.Equal(before, readScrubRepairTestFile(t, checkpoint)) {
		t.Fatal("preflight persisted replication state")
	}
	head, err := primary.ReplicationStatus()
	if err != nil || head.Role != "primary" {
		t.Fatal("preflight changed primary authority", head, err)
	}

	putText(t, primary, "arrived-later", "later")
	behind, err := ReplicaPreflightWithOptions(t.Context(), directory, source, ReplicaPreflightOptions{VerifyData: true})
	if err != nil || behind.Reason != "catch_up_required" || behind.Verification == nil || behind.Verification.State != "verified" ||
		behind.Local.AppliedSequence != report.Local.AppliedSequence {
		t.Fatal("a settled, lagging follower did not verify its own data", behind, err)
	}
	if _, err := FenceReplicaPrimary(t.Context(), directory, source); err != nil {
		t.Fatal("fencing diverged from verification", err)
	}
	for _, path := range temporary {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("normal fencing did not clean an unpublished file", path, err)
		}
	}
}

func TestReplicaPreflightIdentifiesDamagedPayloads(t *testing.T) {
	primary, directory := replicationPair(t)
	object := putText(t, primary, "new", "live payload")
	putText(t, primary, "same-digest", "live payload")
	upload := newMultipart(t, primary, objectchecksum.Policy{})
	part := multipartPart(t, primary, upload, 1, []byte("multipart payload"))
	catchUpTestReplica(t, primary, directory)
	local := &Store{root: directory}
	for _, tc := range []struct {
		name string
		path string
	}{
		{"live object", filepath.Join(local.objectPath("test-bucket", "new"), object.ID+".data")},
		{"multipart part", filepath.Join(local.multipartPath(upload.ID), "parts", "1", part.Object.ID+".data")},
		{"retained payload", local.replicationPath("blobs/" + object.SHA256 + ".data")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := tc.path
			original := readScrubRepairTestFile(t, path)
			damaged := bytes.Clone(original)
			damaged[0] ^= 1
			for _, failure := range []struct {
				reason string
				data   []byte
				want   error
			}{
				{"checksum_mismatch", damaged, ErrDigest},
				{"missing_blob", nil, ErrCorrupt},
				{"size_mismatch", original[:len(original)-1], ErrCorrupt},
			} {
				t.Run(failure.reason, func(t *testing.T) {
					var err error
					if failure.data == nil {
						err = os.Remove(path)
					} else {
						err = os.WriteFile(path, failure.data, 0o600)
					}
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() {
						if err := os.WriteFile(path, original, 0o600); err != nil {
							t.Error(err)
						}
					})
					report, err := ReplicaPreflightWithOptions(t.Context(), directory, localReplicationSource{primary}, ReplicaPreflightOptions{VerifyData: true, VerifyMaxIssues: 32})
					check := report.Verification
					relative, _ := filepath.Rel(directory, path)
					if !errors.Is(err, failure.want) || report.Reason != "data_verification_failed" || check == nil || check.State != "failed" ||
						check.Phase != "payloads" || check.FailedPath != filepath.ToSlash(relative) || check.ScanStatus != "complete" ||
						len(check.Issues) != 1 || check.Issues[0].Path != check.FailedPath || check.Issues[0].Reason != failure.reason {
						t.Fatal(report.Reason, check, err)
					}
					if failure.data == nil {
						if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
							t.Fatal("verification created missing data", err)
						}
					} else if !bytes.Equal(failure.data, readScrubRepairTestFile(t, path)) {
						t.Fatal("verification changed damaged data")
					}
				})
			}
		})
	}
}

func TestReplicaPreflightVerifyDataDetectsAnUnresolvedReceipt(t *testing.T) {
	primary, directory := replicationPair(t)
	id := uuid.NewString()
	if _, err := receiptPut(t, primary, "key", "payload", id, PutOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := primary.Delete("test-bucket", "key"); err != nil {
		t.Fatal(err)
	}
	catchUpTestReplica(t, primary, directory)
	local := &Store{root: directory}
	receipt, err := local.readReceipt(id)
	if err != nil {
		t.Fatal(err)
	}
	receipt.Status = receiptCommitting
	if _, err := writeJSON(local.receiptPath(id), sealReceipt(receipt)); err != nil {
		t.Fatal(err)
	}
	before := readScrubRepairTestFile(t, local.receiptPath(id))
	report, err := ReplicaPreflightWithOptions(t.Context(), directory, localReplicationSource{primary}, ReplicaPreflightOptions{VerifyData: true, VerifyMaxIssues: 32})
	check := report.Verification
	if err == nil || report.Reason != "data_verification_failed" || check == nil || check.Phase != "catalog" ||
		check.FailedPath != "receipts/"+id+".json" || !strings.Contains(check.Error, "unresolved write intent") || check.FilesVerified != 0 ||
		check.ScanStatus != "incomplete" || len(check.Issues) != 0 {
		t.Fatal(report.Reason, check, err)
	}
	if !bytes.Equal(before, readScrubRepairTestFile(t, local.receiptPath(id))) {
		t.Fatal("verification settled a receipt")
	}
}

type verificationCancelContext struct {
	context.Context
	cancelWhen func() bool
	cancel     context.CancelFunc
}

func (c verificationCancelContext) Err() error {
	if c.cancelWhen() {
		c.cancel()
	}
	return c.Context.Err()
}

func TestReplicaDataVerificationHonorsCancellation(t *testing.T) {
	_, directory := replicationPair(t)
	local := &Store{root: directory}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	checks := 0
	interrupt := verificationCancelContext{Context: ctx, cancel: cancel, cancelWhen: func() bool {
		checks++
		return checks == 2
	}}
	check, err := local.verifyPromotionData(interrupt, false, ReplicaPreflightOptions{})
	if !errors.Is(err, context.Canceled) || check.State != "canceled" || check.Phase != "paths" || check.FilesVerified != 0 {
		t.Fatal(check, err)
	}

	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	var partial ReplicaDataVerification
	interrupt = verificationCancelContext{Context: ctx, cancel: cancel, cancelWhen: func() bool { return partial.FilesVerified > 0 }}
	if err := local.verifyPromotionFiles(interrupt, true, &partial, nil, nil, nil, 1, 0); !errors.Is(err, context.Canceled) || partial.FilesVerified != 1 || partial.BytesVerified == 0 {
		t.Fatal("partial progress did not survive cancellation", partial, err)
	}
}
