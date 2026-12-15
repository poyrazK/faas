package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectnode"
)

func TestReplicaPreflightCollectsChecksumIssues(t *testing.T) {
	primary, directory, source := followFixture(t, false)
	const size = 4096
	originals := make(map[string]string)
	for _, key := range []string{"one", "two", "six"} {
		body := strings.Repeat(key, size/len(key)+1)[:size]
		object, err := primary.Put(t.Context(), "test-bucket", key, strings.NewReader(body), size, objectnode.PutOptions{})
		if err != nil {
			t.Fatal(err)
		}
		originals["replication/blobs/"+object.SHA256+".data"] = body
	}
	caughtUp, err := objectnode.CatchUpReplica(t.Context(), directory, source, objectnode.CatchUpOptions{
		MaxEntries: api.ObjectNodeReplicationBatch, MaxBytes: api.ObjectNodeReplicationStepBytes,
	})
	if err != nil || !caughtUp.CaughtUp {
		t.Fatal(caughtUp, err)
	}
	baseline, err := objectnode.ReplicaPreflightWithOptions(t.Context(), directory, source, objectnode.ReplicaPreflightOptions{VerifyData: true})
	if err != nil || baseline.Verification == nil || baseline.Verification.State != "verified" {
		t.Fatal(baseline.Reason, baseline.Verification, err)
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(directory, path), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for path := range originals {
		write(path, strings.Repeat("x", size))
	}

	findIssues := func(options objectnode.ReplicaPreflightOptions) *objectnode.ReplicaDataVerification {
		t.Helper()
		report, err := objectnode.ReplicaPreflightWithOptions(t.Context(), directory, source, options)
		check := report.Verification
		if !errors.Is(err, objectnode.ErrDigest) || report.Reason != "data_verification_failed" || check == nil ||
			check.State != "failed" || check.Phase != "payloads" || originals[check.FailedPath] == "" {
			t.Fatal(report.Reason, check, err)
		}
		seen := make(map[string]bool)
		for _, issue := range check.Issues {
			if issue.Reason != "checksum_mismatch" || originals[issue.Path] == "" || seen[issue.Path] {
				t.Fatal("unexpected issue", issue)
			}
			seen[issue.Path] = true
		}
		return check
	}
	options := objectnode.ReplicaPreflightOptions{VerifyData: true}
	if defaultScan := findIssues(options); defaultScan.ScanStatus != "" || len(defaultScan.Issues) != 0 {
		t.Fatal("default verification should report a single failed path", defaultScan)
	}
	options.VerifyMaxIssues = 2
	var limited *objectnode.ReplicaDataVerification
	for _, workers := range []int{1, 4} {
		options.VerifyWorkers = workers
		if workers > 1 {
			options.VerifyCheckpoint = filepath.Join(t.TempDir(), "verification.db")
		}
		limited = findIssues(options)
		if limited.ScanStatus != "issue_limit_reached" || len(limited.Issues) != options.VerifyMaxIssues {
			t.Fatalf("%d workers did not stop at the issue limit: %+v", workers, limited)
		}
	}

	options.VerifyMaxIssues = 32
	all := findIssues(options)
	if all.ScanStatus != "complete" || len(all.Issues) != len(originals) ||
		all.FilesVerified != baseline.Verification.FilesVerified-len(originals) ||
		all.BytesVerified != baseline.Verification.BytesVerified-size*int64(len(originals)) ||
		all.FilesReused != limited.FilesVerified || all.BytesReused != limited.BytesVerified {
		t.Fatal("scan did not report all failures and verify the healthy files", all)
	}

	repaired := all.Issues[0].Path
	write(repaired, originals[repaired])
	options.VerifyWorkers = 1
	retry := findIssues(options)
	if retry.ScanStatus != "complete" || len(retry.Issues) != len(originals)-1 ||
		retry.FilesVerified != all.FilesVerified+1 || retry.BytesVerified != all.BytesVerified+size ||
		retry.FilesReused != all.FilesVerified || retry.BytesReused != all.BytesVerified {
		t.Fatal("retry did not reuse healthy checksums and verify the repaired file", retry)
	}
	for _, issue := range retry.Issues {
		if issue.Path == repaired {
			t.Fatal("retry reported the repaired file", issue)
		}
	}
}
