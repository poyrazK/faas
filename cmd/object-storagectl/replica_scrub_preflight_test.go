package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/objectnode"
)

func TestReplicaScrubFromPreflightProducesRepairFindings(t *testing.T) {
	const bucket, partBody = "test-bucket", "multipart payload"
	objects := map[string]string{"broken": "damaged object payload", "fixed": "payload fixed before scrub", "unrelated": "another object"}
	f := newReplicaRepairFixture(t, objects)
	t.Setenv("FAAS_OBJECT_NODE_ACCESS_KEY_ID", replicaRepairTestCredential)
	t.Setenv("FAAS_OBJECT_NODE_SECRET_ACCESS_KEY", replicaRepairTestCredential)
	upload, err := f.primary.CreateMultipart(bucket, "upload", objectnode.MultipartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	part, err := f.primary.UploadPart(t.Context(), bucket, upload.Key, upload.ID, 1, strings.NewReader(partBody), int64(len(partBody)), objectnode.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	f.catchUp(t, f.follower)
	f.catchUp(t, f.donor)

	partPath := filepath.Join(f.follower, "multipart", upload.ID, "parts", "1", part.Object.ID+".data")
	replayPath := filepath.Join(f.follower, "replication", "blobs", part.Object.SHA256+".data")
	damaged := map[string]string{partPath: partBody, replayPath: partBody}
	var fixedPath, fixedID, missingPath, historicalPath, historicalID string
	for _, key := range []string{"broken", "fixed", "unrelated"} {
		object, file, err := f.primary.Get(bucket, key)
		if err != nil {
			t.Fatal(err)
		}
		_ = file.Close()
		path := filepath.Join(f.follower, "buckets", fmt.Sprintf("%x", sha256.Sum256([]byte(bucket))), "objects",
			fmt.Sprintf("%x", sha256.Sum256([]byte(key))), object.ID+".data")
		if key == "unrelated" {
			historicalPath, historicalID = path, object.ID
			continue
		}
		damaged[path] = objects[key]
		if key == "fixed" {
			fixedPath, fixedID = path, object.ID
		} else {
			missingPath = path
		}
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeJSON := func(path string, value any) {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		write(path, data)
	}
	for path, body := range damaged {
		write(path, bytes.Repeat([]byte("x"), len(body)))
	}
	preflight := func(limit int) (objectnode.ReplicaPreflightReport, error) {
		t.Helper()
		return objectnode.ReplicaPreflightWithOptions(t.Context(), f.follower, f.source,
			objectnode.ReplicaPreflightOptions{VerifyData: true, VerifyMaxIssues: limit, VerifyWorkers: 4})
	}
	single, err := preflight(0)
	if !errors.Is(err, objectnode.ErrDigest) || single.Verification == nil || len(single.Verification.Issues) != 0 {
		t.Fatal(single.Reason, single.Verification, err)
	}
	if err := os.Remove(missingPath); err != nil {
		t.Fatal(err)
	}
	write(partPath, []byte("short"))
	for _, limit := range []int{1, 3} {
		limited, err := preflight(limit)
		if !errors.Is(err, objectnode.ErrCorrupt) || limited.Verification == nil ||
			limited.Verification.ScanStatus != "issue_limit_reached" || len(limited.Verification.Issues) != limit {
			t.Fatal("shared issue limit did not bound the scan", limited.Verification, err)
		}
	}
	report, err := preflight(32)
	if !errors.Is(err, objectnode.ErrCorrupt) || report.Reason != "data_verification_failed" || report.Verification == nil ||
		report.Verification.ScanStatus != "complete" || len(report.Verification.Issues) != len(damaged) {
		t.Fatal(report.Reason, report.Verification, err)
	}
	wantIssues := map[string]string{
		missingPath: "missing_blob", partPath: "size_mismatch", replayPath: "checksum_mismatch", fixedPath: "checksum_mismatch",
	}
	for _, issue := range report.Verification.Issues {
		path := filepath.Join(f.follower, issue.Path)
		if wantIssues[path] != issue.Reason {
			t.Fatal("unexpected repairable issue", issue)
		}
		delete(wantIssues, path)
	}
	if len(wantIssues) != 0 {
		t.Fatal("missing repairable issues", wantIssues)
	}

	// An unsafe file at the expected path still fails layout validation.
	if err := os.Symlink(fixedPath, missingPath); err != nil {
		t.Fatal(err)
	}
	blocked, err := preflight(32)
	if !errors.Is(err, objectnode.ErrCorrupt) || blocked.Verification == nil ||
		blocked.Verification.Phase != "paths" || len(blocked.Verification.Issues) != 0 {
		t.Fatal("an unsafe path became a repairable issue", blocked.Verification, err)
	}
	if err := os.Remove(missingPath); err != nil {
		t.Fatal(err)
	}
	currentPath := filepath.Join(filepath.Dir(missingPath), "current.json")
	current, err := os.ReadFile(currentPath)
	if err != nil {
		t.Fatal(err)
	}
	var metadata objectnode.Object
	if err := json.Unmarshal(current, &metadata); err != nil {
		t.Fatal(err)
	}
	metadata.SHA256 = strings.Repeat("!", 64)
	writeJSON(currentPath, metadata)
	blocked, err = preflight(32)
	if !errors.Is(err, objectnode.ErrCorrupt) || blocked.Verification == nil ||
		blocked.Verification.Phase != "catalog" || len(blocked.Verification.Issues) != 0 {
		t.Fatal("invalid metadata became a repairable issue", blocked.Verification, err)
	}
	write(currentPath, current)

	reportPath, singlePath := filepath.Join(f.dir, "preflight.json"), filepath.Join(f.dir, "single-preflight.json")
	writeJSON(reportPath, report)
	writeJSON(singlePath, single)
	write(fixedPath, []byte(damaged[fixedPath]))

	scrub := func(directory string, flags ...string) (objectnode.ReplicaScrubReport, error) {
		t.Helper()
		var output bytes.Buffer
		err := run(t.Context(), append([]string{"replica-scrub", "--data-dir", directory}, flags...), &output)
		var result objectnode.ReplicaScrubReport
		if output.Len() != 0 {
			if decodeErr := json.Unmarshal(output.Bytes(), &result); decodeErr != nil {
				t.Fatal(output.String(), err, decodeErr)
			}
		}
		return result, err
	}
	if _, err := scrub(f.donor, "--from-preflight", reportPath); !errors.Is(err, objectnode.ErrPrecondition) {
		t.Fatal("accepted another follower's report at the same applied position", err)
	}
	for _, invalid := range []string{"../outside.data", "replication/state.json", report.Verification.Issues[0].Path} {
		tampered := report
		check := *report.Verification
		check.Issues = append(append([]objectnode.ReplicaVerificationIssue(nil), check.Issues...), objectnode.ReplicaVerificationIssue{
			Path: invalid, Reason: "checksum_mismatch",
		})
		tampered.Verification = &check
		path := filepath.Join(f.dir, "tampered.json")
		writeJSON(path, tampered)
		if _, err := scrub(f.follower, "--from-preflight", path); !errors.Is(err, objectnode.ErrInvalid) {
			t.Fatal("accepted an unsafe or duplicate issue", invalid, err)
		}
	}
	if _, err := scrub(f.follower, "--export-findings", filepath.Join(f.dir, "idle-export.json")); !errors.Is(err, objectnode.ErrPrecondition) {
		t.Fatal("export accepted a follower without a completed targeted scan", err)
	}
	if _, err := os.Lstat(f.follower + ".replica-scrub"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid reports or export created evidence storage", err)
	}

	// Leave a current detection from an earlier targeted run in the same
	// evidence directory, then restore those bytes outside the target set.
	write(historicalPath, bytes.Repeat([]byte("x"), len(objects["unrelated"])))
	historyReport, err := preflight(32)
	if !errors.Is(err, objectnode.ErrCorrupt) || historyReport.Verification == nil {
		t.Fatal(historyReport.Reason, err)
	}
	var historicalIssues []objectnode.ReplicaVerificationIssue
	for _, issue := range historyReport.Verification.Issues {
		if filepath.Join(f.follower, issue.Path) == historicalPath {
			historicalIssues = append(historicalIssues, issue)
		}
	}
	if len(historicalIssues) != 1 {
		t.Fatal(historicalIssues)
	}
	historyReport.Verification.Issues = historicalIssues
	historyReportPath := filepath.Join(f.dir, "old-preflight.json")
	writeJSON(historyReportPath, historyReport)
	history, err := scrub(f.follower, "--from-preflight", historyReportPath)
	if err == nil || history.Status.State != "complete" || history.Status.Failures != 1 {
		t.Fatal(history, err)
	}
	write(historicalPath, []byte(objects["unrelated"]))

	start, err := scrub(f.follower, "--from-preflight", reportPath, "--max-bytes", "1")
	if err != nil || start.Status.State != "running" || !start.Status.Targeted || !start.Status.IncludesParts ||
		start.Status.Targets != int64(len(damaged)) || start.Status.BytesRead != 1 {
		t.Fatal(start, err)
	}
	export := filepath.Join(f.dir, "findings.json")
	if _, err := scrub(f.follower, "--export-findings", export); !errors.Is(err, objectnode.ErrScrubBusy) {
		t.Fatal("exported an incomplete scan", err)
	}
	if _, err := os.Lstat(export); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("incomplete scan left an export", err)
	}

	complete, err := scrub(f.follower)
	if err == nil || complete.Status.State != "complete" || complete.Status.RunID != start.Status.RunID ||
		complete.Status.Failures != 3 || complete.Status.Verified != 1 ||
		complete.Status.BytesRead != int64(len(damaged[fixedPath])+len(partBody)) {
		t.Fatal("scrub did not finish only the selected payloads", complete, err)
	}
	found, err := scrub(f.follower, "--findings")
	if err != nil || found.Findings == nil || len(found.Findings.Items) != 4 {
		t.Fatal(found, err)
	}
	historicalFinding := false
	for _, finding := range found.Findings.Items {
		if finding.Target.BlobID == historicalID && finding.RunID == history.Status.RunID && finding.Current && finding.State == "detected" {
			historicalFinding = true
		}
	}
	if !historicalFinding {
		t.Fatal("expected a current detection from another run", found.Findings)
	}
	for _, path := range []string{filepath.Join(f.follower, "export.json"), filepath.Join(f.follower+".replica-scrub", "export.json")} {
		if _, err := scrub(f.follower, "--export-findings", path); !errors.Is(err, objectnode.ErrInvalid) {
			t.Fatal("export accepted a path inside a protected directory", path, err)
		}
	}
	exported, err := scrub(f.follower, "--export-findings", export)
	if err != nil || exported.Export == nil || exported.Status.RunID != complete.Status.RunID || exported.Export.Count != 3 ||
		exported.Export.Bytes != int64(len(objects["broken"])+2*len(partBody)) {
		t.Fatal(exported, err)
	}
	resolved, err := filepath.EvalSymlinks(export)
	if err != nil || exported.Export.File != resolved {
		t.Fatal(exported.Export, err)
	}
	info, err := os.Stat(export)
	if err != nil || info.Mode().Perm() != 0o600 || !info.Mode().IsRegular() {
		t.Fatal("export file must be private", err)
	}
	data, err := os.ReadFile(export)
	if err != nil {
		t.Fatal(err)
	}
	var exportedFindings []objectnode.ScrubFindingView
	if err := json.Unmarshal(data, &exportedFindings); err != nil || len(exportedFindings) != 3 {
		t.Fatal(string(data), err)
	}
	if _, err := scrub(f.follower, "--export-findings", export); !errors.Is(err, os.ErrExist) {
		t.Fatal("export overwrote an existing file", err)
	}
	if after, err := os.ReadFile(export); err != nil || !bytes.Equal(after, data) {
		t.Fatal("export changed the existing file", err)
	}
	wantFindings := map[string]string{"object": "missing_blob", "part": "size_mismatch", "journal_blob": "checksum_mismatch"}
	for _, finding := range exportedFindings {
		if !finding.Current || !finding.CurrentKnown || finding.State != "detected" || finding.Reason != wantFindings[finding.Target.Kind] ||
			finding.Target.BlobID == fixedID || finding.RunID != complete.Status.RunID || finding.Replica == nil || *finding.Replica != start.Current {
			t.Fatal(finding)
		}
		delete(wantFindings, finding.Target.Kind)
	}
	if len(wantFindings) != 0 {
		t.Fatal("expected object, multipart part, and journal findings", exportedFindings)
	}
	batchDir := filepath.Join(f.dir, "batch-bundle")
	if err := run(t.Context(), []string{"prepare-scrub-repair-batch", "--source", f.endpoint, "--findings-file", export, "--bundle", batchDir}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"replica-scrub-repair-batch", "--data-dir", f.follower, "--bundle", batchDir, "--apply"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if after, err := preflight(32); err != nil || after.Verification == nil || after.Verification.State != "verified" {
		t.Fatal(after.Reason, after.Verification, err)
	}
	assertEmptyExport := func(path string) {
		t.Helper()
		empty, err := scrub(f.follower, "--export-findings", path)
		if err != nil || empty.Export == nil || empty.Export.Count != 0 || empty.Export.Bytes != 0 {
			t.Fatal(empty, err)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != "[]" {
			t.Fatal("expected an empty JSON array", string(data), err)
		}
	}
	assertEmptyExport(filepath.Join(f.dir, "verified-findings.json"))
	clean, err := scrub(f.follower, "--from-preflight", singlePath)
	if err != nil || clean.Status.State != "complete" || !clean.Status.Targeted || clean.Status.Targets != 1 ||
		clean.Status.Verified != 1 || clean.Status.LastVerifiedPosition != nil || !clean.Status.LastVerifiedAt.IsZero() || !clean.Status.LastCompletedAt.IsZero() {
		t.Fatal("a clean targeted scan should retain full-scan coverage history", clean, err)
	}
	assertEmptyExport(filepath.Join(f.dir, "clean-findings.json"))
	if after, err := preflight(32); err != nil || after.Scrub == nil || after.Scrub.Coverage != "missing" {
		t.Fatal("partial coverage was reported as a full verified scrub", after.Scrub, err)
	}
	if _, err := f.primary.Put(t.Context(), bucket, "advance", strings.NewReader("new"), 3, objectnode.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	f.catchUp(t, f.follower)
	stalePath := filepath.Join(f.dir, "stale-findings.json")
	if _, err := scrub(f.follower, "--export-findings", stalePath); !errors.Is(err, objectnode.ErrPrecondition) {
		t.Fatal("exported findings from an older applied position", err)
	}
	if _, err := os.Lstat(stalePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stale run left an export", err)
	}
	if _, err := scrub(f.follower, "--from-preflight", reportPath); !errors.Is(err, objectnode.ErrPrecondition) {
		t.Fatal("accepted a report from an older applied position", err)
	}
}
