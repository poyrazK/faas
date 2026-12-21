package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/objectnode"
)

func TestReplicaScrubRepairBatchRepairsActiveMultipartParts(t *testing.T) {
	f := newReplicaRepairFixture(t, nil)
	const bucket, liveKey, closedKey = "test-bucket", "multipart", "closed"
	create := func(key string) objectnode.MultipartUpload {
		t.Helper()
		upload, err := f.primary.CreateMultipart(bucket, key, objectnode.MultipartOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return upload
	}
	put := func(upload objectnode.MultipartUpload, number int32, body string) objectnode.MultipartPart {
		t.Helper()
		part, err := f.primary.UploadPart(t.Context(), bucket, upload.Key, upload.ID, number,
			strings.NewReader(body), int64(len(body)), objectnode.PutOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return part
	}
	live, closed := create(liveKey), create(closedKey)
	const recoverBody, replacementBody = "part to restore", "new part bytes"
	bad, replaced, aborted := put(live, 1, recoverBody), put(live, 2, "old part"), put(closed, 1, "part of aborted upload")
	f.catchUp(t, f.follower)
	f.catchUp(t, f.donor)
	payload := func(upload objectnode.MultipartUpload, part objectnode.MultipartPart) string {
		return filepath.Join(f.follower, "multipart", upload.ID, "parts", strconv.Itoa(int(part.Number)), part.Object.ID+".data")
	}
	badPath, replacedPath, abortedPath := payload(live, bad), payload(live, replaced), payload(closed, aborted)
	write := func(path string, body []byte) {
		t.Helper()
		if err := os.WriteFile(path, body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) []byte {
		t.Helper()
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	for path, length := range map[string]int64{badPath: bad.Object.Size, replacedPath: replaced.Object.Size, abortedPath: aborted.Object.Size} {
		write(path, bytes.Repeat([]byte("x"), int(length)))
	}
	preflightOptions := objectnode.ReplicaPreflightOptions{VerifyData: true, VerifyMaxIssues: 32}
	before, err := objectnode.ReplicaPreflightWithOptions(t.Context(), f.follower, f.source, preflightOptions)
	if !errors.Is(err, objectnode.ErrDigest) || before.Verification == nil || len(before.Verification.Issues) != 3 {
		t.Fatal(before, err)
	}

	scrub := func(flags ...string) (objectnode.ReplicaScrubReport, error) {
		t.Helper()
		var output bytes.Buffer
		err := run(t.Context(), append([]string{"replica-scrub", "--data-dir", f.follower}, flags...), &output)
		var report objectnode.ReplicaScrubReport
		if output.Len() != 0 {
			if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil {
				t.Fatal(output.String(), decodeErr)
			}
		}
		return report, err
	}
	if report, err := scrub(); err != nil || report.Status.State != "complete" || report.Status.IncludesParts || report.Status.Failures != 0 {
		t.Fatal("default scrub should cover the healthy retained blobs", report, err)
	}
	if _, err := scrub("--include-parts"); !errors.Is(err, objectnode.ErrInvalid) {
		t.Fatal("option silently reused a completed worklist without parts", err)
	}
	start, err := scrub("--new-scan", "--include-parts", "--max-bytes", "1")
	if err != nil || start.Status.State != "running" || !start.Status.IncludesParts {
		t.Fatal(start, err)
	}
	complete, err := scrub()
	if err == nil || complete.Status.State != "complete" || complete.Status.RunID != start.Status.RunID ||
		!complete.Status.IncludesParts || complete.Status.Failures != 3 {
		t.Fatal("resumed worklist lost multipart coverage", complete, err)
	}
	page, err := scrub("--findings")
	if err != nil || page.Findings == nil || len(page.Findings.Items) != 3 {
		t.Fatal(page, err)
	}
	findings := page.Findings.Items
	var recoverFinding objectnode.ScrubFindingView
	for _, item := range findings {
		if item.Target.Kind != "part" || item.Reason != "checksum_mismatch" || !item.Current || item.Replica == nil {
			t.Fatal(item)
		}
		if item.Target.BlobID == bad.Object.ID {
			recoverFinding = item
		}
	}
	if recoverFinding.ID == "" {
		t.Fatal("missing finding for the part to restore")
	}
	export := filepath.Join(f.dir, "findings.json")
	exportFindings := func(items []objectnode.ScrubFindingView) {
		t.Helper()
		body, err := json.Marshal(items)
		if err != nil {
			t.Fatal(err)
		}
		write(export, body)
	}
	bundle := filepath.Join(f.dir, "part-bundle")
	prepare := func(sourceFlag, sourceDir, bundleDir string) error {
		return run(t.Context(), []string{"prepare-scrub-repair-batch", sourceFlag, sourceDir, "--findings-file", export, "--bundle", bundleDir}, io.Discard)
	}
	exportFindings(append(findings, findings[0]))
	if err := prepare("--replica-dir", f.donor, bundle); !errors.Is(err, objectnode.ErrInvalid) {
		t.Fatal("accepted a duplicate part selection", err)
	}
	exportFindings(findings)
	if err := prepare("--replica-dir", f.donor, bundle); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"scrub-repair-batch", "--data-dir", f.follower, "--bundle", bundle, "--apply"}, io.Discard); !errors.Is(err, objectnode.ErrInvalid) {
		t.Fatal("accepted a part bundle without follower evidence", err)
	}

	replacement := put(live, replaced.Number, replacementBody)
	if err := f.primary.AbortMultipart(bucket, closedKey, closed.ID); err != nil {
		t.Fatal(err)
	}
	f.catchUp(t, f.follower)
	cursorPath := filepath.Join(f.follower, "replication", "state.json")
	partRecord := filepath.Join(filepath.Dir(badPath), "current.json")
	sessionRecord := filepath.Join(f.follower, "multipart", live.ID, "session.json")
	cursorBefore, partBefore, sessionBefore := read(cursorPath), read(partRecord), read(sessionRecord)
	repair := func(bundleDir string, flags ...string) (objectnode.ScrubRepairBatchReport, error) {
		t.Helper()
		args := append([]string{"replica-scrub-repair-batch", "--data-dir", f.follower, "--bundle", bundleDir}, flags...)
		var output bytes.Buffer
		err := run(t.Context(), args, &output)
		var report objectnode.ScrubRepairBatchReport
		if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil {
			t.Fatal(output.String(), err, decodeErr)
		}
		return report, err
	}
	for i, want := range []string{"ready", "repaired", "already_healthy"} {
		var flags []string
		if i != 0 {
			flags = []string{"--apply"}
		}
		report, err := repair(bundle, flags...)
		if err == nil || report.Passed || len(report.Entries) != len(findings) {
			t.Fatal(report, err)
		}
		for _, entry := range report.Entries {
			expected := "superseded"
			if entry.Target.BlobID == bad.Object.ID {
				expected = want
			}
			if entry.Status != expected {
				t.Fatalf("part %s/%d status %s, want %s (%s)", entry.Target.UploadID, entry.Target.PartNumber, entry.Status, expected, entry.Detail)
			}
		}
		if i == 0 && string(read(badPath)) != strings.Repeat("x", len(recoverBody)) {
			t.Fatal("preview modified the damaged part")
		}
	}
	if string(read(badPath)) != recoverBody || string(read(payload(live, replacement))) != replacementBody ||
		!bytes.Equal(read(cursorPath), cursorBefore) || !bytes.Equal(read(partRecord), partBefore) || !bytes.Equal(read(sessionRecord), sessionBefore) {
		t.Fatal("repair did not restore exact bytes or changed multipart metadata")
	}
	for _, retired := range []string{replacedPath, abortedPath} {
		if _, err := os.Lstat(retired); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("repair recreated a superseded part", retired, err)
		}
	}
	page, err = scrub("--findings")
	if err != nil || page.Findings == nil || len(page.Findings.Items) != len(findings) {
		t.Fatal(page, err)
	}
	for _, item := range page.Findings.Items {
		if item.ID == recoverFinding.ID {
			if item.State != "verified" || !item.Current || item.Replica == nil || *item.Replica != *recoverFinding.Replica {
				t.Fatal("repair lost the verified finding or its replica identity", item)
			}
		} else if item.Current || item.State != "detected" {
			t.Fatal("repair changed a superseded finding", item)
		}
	}
	after, err := objectnode.ReplicaPreflightWithOptions(t.Context(), f.follower, f.source, preflightOptions)
	if err != nil || after.Verification == nil || after.Verification.State != "verified" {
		t.Fatal(after, err)
	}

	// A verified backup also packages a part while that upload is still active.
	if err := f.primary.Close(); err != nil {
		t.Fatal(err)
	}
	backupDir, backupBundle := filepath.Join(f.dir, "part-backup"), filepath.Join(f.dir, "backup-bundle")
	if _, err := objectnode.Backup(t.Context(), filepath.Join(f.dir, "primary"), backupDir); err != nil {
		t.Fatal(err)
	}
	exportFindings([]objectnode.ScrubFindingView{recoverFinding})
	if err := prepare("--backup-dir", backupDir, backupBundle); err != nil {
		t.Fatal(err)
	}
	if report, err := repair(backupBundle); err != nil || !report.Passed || report.BackupID == "" ||
		len(report.Entries) != 1 || report.Entries[0].Status != "already_healthy" {
		t.Fatal(report, err)
	}
}
