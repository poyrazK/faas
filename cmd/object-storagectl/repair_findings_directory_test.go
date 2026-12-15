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

func TestRepairPlanExportsPlannerSizedFindingsFiles(t *testing.T) {
	const bucket = "test-bucket"
	const plannedCount, newCount = 100, 2
	objects := make(map[string]string, plannedCount)
	for i := range plannedCount {
		key := fmt.Sprintf("planned-%03d", i)
		objects[key] = key
	}
	f := newReplicaRepairFixture(t, objects)
	newDigests := make([]string, 0, newCount)
	for i := range newCount {
		key := fmt.Sprintf("new-journal-%d", i)
		object, err := f.primary.Put(t.Context(), bucket, key, strings.NewReader(key), int64(len(key)), objectnode.PutOptions{})
		if err != nil {
			t.Fatal(err)
		}
		newDigests = append(newDigests, object.SHA256)
	}
	position := f.catchUp(t, f.follower)
	f.catchUp(t, f.donor)
	for key := range objects {
		object, file, err := f.primary.Get(bucket, key)
		if err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(f.follower, "buckets", fmt.Sprintf("%x", sha256.Sum256([]byte(bucket))),
			"objects", fmt.Sprintf("%x", sha256.Sum256([]byte(key))), object.ID+".data")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	var scrub objectnode.ReplicaScrubReport
	for range plannedCount + 2*newCount {
		result, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{MaxBytes: 4096})
		if err != nil {
			t.Fatal(result, err)
		}
		scrub = result
		if scrub.Status.State == "complete" {
			break
		}
	}
	if scrub.Status.State != "complete" || scrub.Status.Failures != plannedCount {
		t.Fatal(scrub)
	}
	page, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{Findings: true, MaxFindings: plannedCount})
	if err != nil || page.Findings == nil || len(page.Findings.Items) != plannedCount {
		t.Fatal(page, err)
	}
	input, plan, output := filepath.Join(f.dir, "findings.json"), filepath.Join(f.dir, "plan"), filepath.Join(f.dir, "bundles")
	data, err := json.Marshal(page.Findings.Items)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.primary.Close(); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"plan-scrub-repair-batch", "--replica-dir", f.donor,
		"--findings-file", input, "--plan-dir", plan}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"prepare-scrub-repair-plan", "--plan-dir", plan, "--output-dir", output}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(output, "donor-1"), filepath.Join(f.dir, "held-bundle")); err != nil {
		t.Fatal(err)
	}
	for _, digest := range newDigests {
		if err := os.Remove(filepath.Join(f.follower, "replication", "blobs", digest+".data")); err != nil {
			t.Fatal(err)
		}
	}
	exportDir := filepath.Join(f.dir, "remaining")
	args := []string{"replica-scrub-repair-plan", "--data-dir", f.follower, "--plan-dir", plan, "--output-dir", output,
		"--apply", "--verify-data", "--verify-max-issues", "100", "--remaining-findings-dir", exportDir}
	if err := run(t.Context(), append(append([]string{}, args...), "--remaining-findings", filepath.Join(f.dir, "remaining.json")), io.Discard); !errors.Is(err, objectnode.ErrInvalid) {
		t.Fatal("accepted both findings export destinations", err)
	}
	var out bytes.Buffer
	err = run(t.Context(), args, &out)
	var report objectnode.ScrubRepairPlanApplicationReport
	if decodeErr := json.Unmarshal(out.Bytes(), &report); decodeErr != nil || err == nil || report.Passed ||
		report.RemainingFindings != nil || report.RemainingFindingsDirectory == nil ||
		report.Verification == nil || report.Verification.ScanStatus != "issue_limit_reached" {
		t.Fatal(out.String(), err, decodeErr)
	}
	export := report.RemainingFindingsDirectory
	resolved, err := filepath.EvalSymlinks(exportDir)
	if err != nil {
		t.Fatal(err)
	}
	if export.Count != plannedCount+newCount || export.Directory != resolved || len(export.Batches) != 2 ||
		export.Destination.NodeID != position.NodeID || export.Destination.AppliedHash != position.AppliedHash ||
		export.Verification == nil || export.Verification.ScanStatus != "issue_limit_reached" ||
		export.VerificationPositionSHA256 != report.VerificationPositionSHA256 {
		t.Fatal(export)
	}
	if info, err := os.Stat(exportDir); err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		t.Fatal("expected a private export directory", info, err)
	}
	manifest, err := os.ReadFile(filepath.Join(exportDir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	wantManifest, err := json.Marshal(export)
	if err != nil || !bytes.Equal(manifest, wantManifest) {
		t.Fatal("export manifest differs from reported directory", string(manifest), err)
	}
	if err := run(t.Context(), args, io.Discard); !errors.Is(err, os.ErrExist) {
		t.Fatal("allowed a retry to overwrite the published export", err)
	}
	want := make(map[string]bool, plannedCount+newCount)
	for _, finding := range page.Findings.Items {
		want[finding.Target.BlobID] = true
	}
	for _, digest := range newDigests {
		want[digest] = true
	}
	var totalBytes int64
	for i, batch := range export.Batches {
		wantCount := []int{plannedCount, newCount}[i]
		if batch.Count != wantCount || batch.File != fmt.Sprintf("findings-%03d.json", i+1) {
			t.Fatal(batch)
		}
		path := filepath.Join(exportDir, batch.File)
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var findings []objectnode.ScrubFindingView
		if err := json.Unmarshal(body, &findings); err != nil || len(findings) != wantCount {
			t.Fatal(string(body), err)
		}
		var batchBytes int64
		for _, finding := range findings {
			if !want[finding.Target.BlobID] || finding.Replica == nil || *finding.Replica != export.Destination {
				t.Fatal("unexpected or duplicate finding", finding)
			}
			delete(want, finding.Target.BlobID)
			batchBytes += finding.Target.Size
		}
		if batchBytes != batch.Bytes {
			t.Fatal(batch, batchBytes)
		}
		totalBytes += batchBytes
		out.Reset()
		err = run(t.Context(), []string{"plan-scrub-repair-batch", "--replica-dir", f.donor, "--findings-file", path}, &out)
		var next objectnode.ScrubRepairPlan
		if decodeErr := json.Unmarshal(out.Bytes(), &next); decodeErr != nil || err != nil ||
			next.AvailableCount != wantCount || next.AvailableBytes != batch.Bytes {
			t.Fatal(out.String(), err, decodeErr)
		}
	}
	if len(want) != 0 || totalBytes != export.Bytes {
		t.Fatal("findings or bytes were lost from the export", want, totalBytes, export.Bytes)
	}

	t.Run("plan directory", func(t *testing.T) {
		checkFindingsDirectoryPlanning(t, f, export)
	})
}

func checkFindingsDirectoryPlanning(t *testing.T, f replicaRepairFixture, export *objectnode.ScrubRepairFindingsDirectory) {
	t.Helper()
	readBatch := func(i int) []objectnode.ScrubFindingView {
		t.Helper()
		body, err := os.ReadFile(filepath.Join(export.Directory, export.Batches[i].File))
		if err != nil {
			t.Fatal(err)
		}
		var findings []objectnode.ScrubFindingView
		if err := json.Unmarshal(body, &findings); err != nil {
			t.Fatal(err)
		}
		return findings
	}
	writeJSON := func(path string, value any) {
		t.Helper()
		body, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	planArgs := func(dir, output string) []string {
		return []string{"plan-scrub-repair-batch", "--replica-dir", f.donor, "--findings-dir", dir, "--plan-dir", output}
	}
	first, second := readBatch(0), readBatch(1)
	badDir, badPlan := filepath.Join(f.dir, "duplicate-findings"), filepath.Join(f.dir, "duplicate-plan")
	if err := os.Mkdir(badDir, 0o700); err != nil {
		t.Fatal(err)
	}
	duplicate := append([]objectnode.ScrubFindingView(nil), second...)
	duplicate[0] = first[0]
	badManifest := *export
	badManifest.Batches = append([]objectnode.ReplicaScrubExport(nil), export.Batches...)
	diff := duplicate[0].Target.Size - second[0].Target.Size
	badManifest.Batches[1].Bytes += diff
	badManifest.Bytes += diff
	writeJSON(filepath.Join(badDir, "manifest.json"), badManifest)
	writeJSON(filepath.Join(badDir, export.Batches[0].File), first)
	writeJSON(filepath.Join(badDir, export.Batches[1].File), duplicate)
	if err := run(t.Context(), planArgs(badDir, badPlan), io.Discard); !errors.Is(err, objectnode.ErrInvalid) ||
		!strings.Contains(err.Error(), "duplicate target") {
		t.Fatal("accepted a duplicate across findings files", err)
	}
	if _, err := os.Lstat(badPlan); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid export published a plan directory", err)
	}

	changed := append([]objectnode.ScrubFindingView(nil), second...)
	position := *changed[0].Replica
	position.AppliedSequence++
	changed[0].Replica = &position
	writeJSON(filepath.Join(badDir, "manifest.json"), export)
	writeJSON(filepath.Join(badDir, export.Batches[1].File), changed)
	if err := run(t.Context(), planArgs(badDir, badPlan), io.Discard); !errors.Is(err, objectnode.ErrPrecondition) {
		t.Fatal("accepted findings at a different follower position", err)
	}

	unavailable := second[0]
	target := unavailable.Target
	payloadPath := func(root string, target objectnode.ScrubTarget) string {
		if target.Kind == "object" {
			return filepath.Join(root, "buckets", fmt.Sprintf("%x", sha256.Sum256([]byte(target.Bucket))),
				"objects", fmt.Sprintf("%x", sha256.Sum256([]byte(target.Key))), target.BlobID+".data")
		}
		return filepath.Join(root, "replication", "blobs", target.SHA256+".data")
	}
	if err := os.Remove(payloadPath(f.donor, target)); err != nil {
		t.Fatal(err)
	}
	planDir := filepath.Join(f.dir, "directory-plan")
	var out bytes.Buffer
	if err := run(t.Context(), planArgs(export.Directory, planDir), &out); err != nil {
		t.Fatal(out.String(), err)
	}
	var result objectnode.ScrubRepairPlanDirectory
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Destination != export.Destination ||
		len(result.Batches) != len(export.Batches) || result.AssignedCount != export.Count-1 || result.UnresolvedCount != 1 ||
		result.AssignedBytes != export.Bytes-target.Size || result.UnresolvedBytes != target.Size ||
		result.Verification == nil || result.Verification.ScanStatus != export.Verification.ScanStatus {
		t.Fatal(out.String(), err)
	}
	summary, err := os.ReadFile(filepath.Join(planDir, "manifest.json"))
	if err != nil || !bytes.Equal(summary, bytes.TrimSpace(out.Bytes())) {
		t.Fatal("published summary differs from command output", err)
	}
	for i, batch := range result.Batches {
		wantUnresolved := i
		if batch.UnresolvedCount != wantUnresolved || batch.AssignedCount != export.Batches[i].Count-wantUnresolved ||
			batch.FindingsFile != export.Batches[i].File || batch.PlanDirectory != fmt.Sprintf("batch-%03d", i+1) {
			t.Fatal(batch)
		}
	}

	preparedDir := filepath.Join(f.dir, "directory-bundles")
	args := []string{"prepare-scrub-repair-plan", "--plans-dir", planDir, "--output-dir", preparedDir}
	badSummary := result
	badSummary.AssignedCount++
	writeJSON(filepath.Join(planDir, "manifest.json"), badSummary)
	if err := run(t.Context(), args, io.Discard); !errors.Is(err, objectnode.ErrCorrupt) {
		t.Fatal("accepted a plan directory with incorrect summary totals", err)
	}
	if _, err := os.Lstat(preparedDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid plan directory created bundle output", err)
	}
	writeJSON(filepath.Join(planDir, "manifest.json"), result)
	secondPlanFile := filepath.Join(planDir, result.Batches[1].PlanDirectory, "plan.json")
	heldPlanFile := filepath.Join(f.dir, "held-plan.json")
	if err := os.Rename(secondPlanFile, heldPlanFile); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), args, io.Discard); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("accepted a plan directory with a missing child plan", err)
	}
	if _, err := os.Lstat(preparedDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("missing child plan left partial bundle output", err)
	}
	if err := os.Rename(heldPlanFile, secondPlanFile); err != nil {
		t.Fatal(err)
	}
	missingOnFirstRun := payloadPath(f.donor, second[1].Target)
	original, err := os.ReadFile(missingOnFirstRun)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(missingOnFirstRun); err != nil {
		t.Fatal(err)
	}
	prepareAll := func(wantPassed bool) objectnode.ScrubRepairPlanDirectoryPreparationReport {
		t.Helper()
		out.Reset()
		err := run(t.Context(), args, &out)
		var prepared objectnode.ScrubRepairPlanDirectoryPreparationReport
		if decodeErr := json.Unmarshal(out.Bytes(), &prepared); decodeErr != nil || (err == nil) != wantPassed ||
			prepared.Passed != wantPassed || prepared.Destination != export.Destination ||
			prepared.UnresolvedCount != 1 || prepared.UnresolvedBytes != target.Size || len(prepared.Batches) != 2 ||
			len(prepared.Batches[0].Groups) != 1 || len(prepared.Batches[1].Groups) != 1 ||
			len(prepared.Batches[1].Unresolved) != 1 || prepared.Batches[1].Unresolved[0].FindingID != unavailable.ID {
			t.Fatal(out.String(), err, decodeErr)
		}
		return prepared
	}
	partial := prepareAll(false)
	if partial.Batches[0].Groups[0].Status != "prepared" || partial.Batches[1].Status != "failed" ||
		partial.Batches[1].Groups[0].Status != "failed" || partial.Batches[1].Groups[0].Bundle != "" {
		t.Fatal(partial)
	}
	applyArgs := []string{"replica-scrub-repair-plan", "--data-dir", f.follower, "--plans-dir", planDir, "--output-dir", preparedDir}
	applyAll := func(flags ...string) objectnode.ScrubRepairPlanApplicationReport {
		t.Helper()
		out.Reset()
		err := run(t.Context(), append(append([]string{}, applyArgs...), flags...), &out)
		var applied objectnode.ScrubRepairPlanApplicationReport
		if decodeErr := json.Unmarshal(out.Bytes(), &applied); decodeErr != nil || err == nil || applied.Passed ||
			applied.Destination.NodeID != export.Destination.NodeID || len(applied.Batches) != 2 || len(applied.Entries) != export.Count {
			t.Fatal(out.String(), err, decodeErr)
		}
		return applied
	}
	checkEntries := func(applied objectnode.ScrubRepairPlanApplicationReport, firstStatus, secondStatus string) {
		t.Helper()
		for i, entry := range applied.Entries {
			want, wantBatch := firstStatus, result.Batches[0].PlanDirectory
			if i >= len(first) {
				want, wantBatch = secondStatus, result.Batches[1].PlanDirectory
			}
			if entry.FindingID == unavailable.ID {
				want = "unresolved"
			}
			if entry.Status != want || entry.Batch != wantBatch {
				t.Fatal(entry, want, wantBatch)
			}
		}
	}
	// A binding from another batch leaves this batch unavailable for repair.
	bindingPath := filepath.Join(partial.Batches[1].OutputDirectory, "plan-sha256.json")
	secondBinding, err := os.ReadFile(bindingPath)
	if err != nil {
		t.Fatal(err)
	}
	firstBinding, err := os.ReadFile(filepath.Join(partial.Batches[0].OutputDirectory, "plan-sha256.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bindingPath, firstBinding, 0o600); err != nil {
		t.Fatal(err)
	}
	preview := applyAll()
	if preview.Apply || preview.Batches[1].Status != "failed" {
		t.Fatal(preview)
	}
	checkEntries(preview, "ready", "failed")
	if _, err := os.Lstat(payloadPath(f.follower, first[0].Target)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preview changed a payload", err)
	}
	if err := os.WriteFile(bindingPath, secondBinding, 0o600); err != nil {
		t.Fatal(err)
	}
	partialApply := applyAll("--apply")
	if !partialApply.Apply || partialApply.Batches[0].Status != "complete" {
		t.Fatal(partialApply)
	}
	checkEntries(partialApply, "repaired", "not_prepared")

	if err := os.WriteFile(missingOnFirstRun, original, 0o600); err != nil {
		t.Fatal(err)
	}
	// The first batch now has a missing donor copy. Its verified bundle can
	// still be reused while the second batch prepares from the same donor.
	if err := os.Remove(payloadPath(f.donor, first[0].Target)); err != nil {
		t.Fatal(err)
	}
	prepared := prepareAll(true)
	if prepared.Batches[0].Groups[0].Status != "already_prepared" || prepared.Batches[1].Groups[0].Status != "prepared" ||
		prepared.Batches[0].Groups[0].Bundle != partial.Batches[0].Groups[0].Bundle {
		t.Fatal(prepared)
	}

	remainingDir := filepath.Join(f.dir, "directory-remaining")
	retried := applyAll("--apply", "--verify-data", "--verify-max-issues", "4", "--remaining-findings-dir", remainingDir)
	checkEntries(retried, "already_healthy", "repaired")
	if retried.Verification == nil || retried.Verification.State != "failed" || len(retried.Verification.Issues) != 1 ||
		retried.RemainingFindingsDirectory == nil || retried.RemainingFindingsDirectory.Count != 1 ||
		len(retried.RemainingFindingsDirectory.Batches) != 1 {
		t.Fatal(retried)
	}
	body, err := os.ReadFile(filepath.Join(remainingDir, retried.RemainingFindingsDirectory.Batches[0].File))
	if err != nil {
		t.Fatal(err)
	}
	var remaining []objectnode.ScrubFindingView
	if err := json.Unmarshal(body, &remaining); err != nil || len(remaining) != 1 || remaining[0].ID != unavailable.ID {
		t.Fatal(string(body), err)
	}
}

func TestPrepareScrubRepairPlansExportsRetryFindings(t *testing.T) {
	const bucket = "test-bucket"
	const ready, damaged, unavailable = "ready", "damaged", "unavailable"
	f := newReplicaRepairFixture(t, map[string]string{ready: ready, damaged: damaged, unavailable: unavailable})
	alternate := filepath.Join(f.dir, "alternate-donor")
	if _, err := objectnode.BootstrapReplica(t.Context(), f.seed, alternate); err != nil {
		t.Fatal(err)
	}
	remove := func(path string) {
		t.Helper()
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	paths := make(map[string]string)
	for _, key := range []string{ready, damaged, unavailable} {
		object, file, err := f.primary.Get(bucket, key)
		if err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		paths[key] = filepath.Join("buckets", fmt.Sprintf("%x", sha256.Sum256([]byte(bucket))),
			"objects", fmt.Sprintf("%x", sha256.Sum256([]byte(key))), object.ID+".data")
		remove(filepath.Join(f.follower, paths[key]))
	}
	remove(filepath.Join(f.donor, paths[unavailable]))
	scrub, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{MaxBytes: 4096})
	if err != nil || scrub.Status.State != "complete" || scrub.Status.Failures != 3 {
		t.Fatal(scrub, err)
	}
	page, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{Findings: true, MaxFindings: 3})
	if err != nil || page.Findings == nil || len(page.Findings.Items) != 3 {
		t.Fatal(page, err)
	}
	findings := make(map[string]objectnode.ScrubFindingView)
	for _, finding := range page.Findings.Items {
		findings[finding.Target.Key] = finding
	}
	input := filepath.Join(f.dir, "findings")
	if err := os.Mkdir(input, 0o700); err != nil {
		t.Fatal(err)
	}
	writeJSON := func(dir, name string, value any) {
		t.Helper()
		body, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	manifest := objectnode.ScrubRepairFindingsDirectory{
		Version: 1, Directory: input, Destination: *findings[ready].Replica,
		Count: 3, Bytes: int64(len(ready) + len(damaged) + len(unavailable)),
		Batches: []objectnode.ReplicaScrubExport{
			{File: "findings-001.json", Count: 1, Bytes: int64(len(ready))},
			{File: "findings-002.json", Count: 2, Bytes: int64(len(damaged) + len(unavailable))},
		},
	}
	writeJSON(input, "manifest.json", manifest)
	writeJSON(input, "findings-001.json", []objectnode.ScrubFindingView{findings[ready]})
	writeJSON(input, "findings-002.json", []objectnode.ScrubFindingView{findings[damaged], findings[unavailable]})
	runJSON := func(result any, args ...string) error {
		t.Helper()
		var out bytes.Buffer
		err := run(t.Context(), args, &out)
		if decodeErr := json.Unmarshal(out.Bytes(), result); decodeErr != nil {
			t.Fatal(args, out.String(), err, decodeErr)
		}
		return err
	}
	planDir, bundles := filepath.Join(f.dir, "plans"), filepath.Join(f.dir, "bundles")
	var plan objectnode.ScrubRepairPlanDirectory
	if err := runJSON(&plan, "plan-scrub-repair-batch", "--findings-dir", input, "--replica-dir", f.donor, "--plan-dir", planDir); err != nil ||
		plan.AssignedCount != 2 || plan.UnresolvedCount != 1 || len(plan.Batches) != 2 || plan.Batches[1].AssignedCount != 1 {
		t.Fatal(plan, err)
	}
	if err := os.WriteFile(filepath.Join(f.donor, paths[damaged]), bytes.Repeat([]byte("x"), len(damaged)), 0o600); err != nil {
		t.Fatal(err)
	}
	prepare := []string{"prepare-scrub-repair-plan", "--plans-dir", planDir, "--output-dir", bundles, "--retry-findings-dir"}
	if err := run(t.Context(), append(prepare, input), io.Discard); !errors.Is(err, os.ErrExist) {
		t.Fatal("accepted an existing retry directory", err)
	}
	if err := run(t.Context(), append(prepare, bundles), io.Discard); !errors.Is(err, objectnode.ErrInvalid) {
		t.Fatal("accepted the bundle output as the retry directory", err)
	}
	if _, err := os.Stat(bundles); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid retry path created bundle output", err)
	}
	retry := filepath.Join(f.dir, "retry")
	var partial objectnode.ScrubRepairPlanDirectoryPreparationReport
	err = runJSON(&partial, append(prepare, retry)...)
	export := partial.RetryFindingsDirectory
	if err == nil || partial.Passed || len(partial.Batches) != 2 || export == nil || export.Count != 2 ||
		export.Bytes != manifest.Batches[1].Bytes || export.Destination != manifest.Destination || len(export.Batches) != 1 ||
		len(partial.Batches[0].Groups) != 1 || len(partial.Batches[1].Groups) != 1 ||
		partial.Batches[0].Groups[0].Status != "prepared" || partial.Batches[1].Groups[0].Status != "failed" ||
		!strings.Contains(partial.Batches[1].Groups[0].Error, objectnode.ErrDigest.Error()) {
		t.Fatal(partial, export, err)
	}
	if info, err := os.Stat(retry); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatal("retry export must be private", info, err)
	}
	body, err := os.ReadFile(filepath.Join(retry, export.Batches[0].File))
	if err != nil {
		t.Fatal(err)
	}
	var selected []objectnode.ScrubFindingView
	if err := json.Unmarshal(body, &selected); err != nil || len(selected) != 2 {
		t.Fatal(string(body), err)
	}
	for _, finding := range selected {
		key := finding.Target.Key
		if (key != damaged && key != unavailable) || finding.ID != findings[key].ID || finding.Replica == nil || *finding.Replica != manifest.Destination {
			t.Fatal("unexpected retry finding", finding)
		}
	}
	retryPlan, retryBundles := filepath.Join(f.dir, "retry-plans"), filepath.Join(f.dir, "retry-bundles")
	var replanned objectnode.ScrubRepairPlanDirectory
	if err := runJSON(&replanned, "plan-scrub-repair-batch", "--findings-dir", retry, "--replica-dir", alternate, "--plan-dir", retryPlan); err != nil ||
		replanned.AssignedCount != 2 || replanned.UnresolvedCount != 0 {
		t.Fatal(replanned, err)
	}
	emptyRetry := filepath.Join(f.dir, "retry-clear")
	var retryPrepared objectnode.ScrubRepairPlanDirectoryPreparationReport
	if err := runJSON(&retryPrepared, "prepare-scrub-repair-plan", "--plans-dir", retryPlan, "--output-dir", retryBundles, "--retry-findings-dir", emptyRetry); err != nil ||
		!retryPrepared.Passed || retryPrepared.RetryFindingsDirectory == nil || retryPrepared.RetryFindingsDirectory.Count != 0 {
		t.Fatal(retryPrepared, err)
	}
	foreignInput := filepath.Join(f.dir, "foreign-findings")
	if err := os.Mkdir(foreignInput, 0o700); err != nil {
		t.Fatal(err)
	}
	other, err := objectnode.ReadReplicationStatus(f.donor)
	if err != nil {
		t.Fatal(err)
	}
	foreign := *export
	foreign.Directory, foreign.Destination.NodeID = foreignInput, other.NodeID
	for i := range selected {
		selected[i].Replica = &foreign.Destination
	}
	writeJSON(foreignInput, "manifest.json", foreign)
	writeJSON(foreignInput, foreign.Batches[0].File, selected)
	foreignPlan, foreignBundles := filepath.Join(f.dir, "foreign-plans"), filepath.Join(f.dir, "foreign-bundles")
	if err := run(t.Context(), []string{"plan-scrub-repair-batch", "--findings-dir", foreignInput, "--replica-dir", alternate, "--plan-dir", foreignPlan}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"prepare-scrub-repair-plan", "--plans-dir", foreignPlan, "--output-dir", foreignBundles}, io.Discard); err != nil {
		t.Fatal(err)
	}
	applyWith := func(retryPlan, retryBundles string) []string {
		return []string{"replica-scrub-repair-plan", "--plans-dir", planDir, "--output-dir", bundles, "--data-dir", f.follower,
			"--retry-plans-dir", retryPlan, "--retry-output-dir", retryBundles}
	}
	if err := run(t.Context(), append(applyWith(foreignPlan, foreignBundles), "--apply"), io.Discard); !errors.Is(err, objectnode.ErrReplicationFork) {
		t.Fatal("accepted retry plans for a different follower", err)
	}
	if err := run(t.Context(), append(applyWith(retryPlan, foreignBundles), "--apply"), io.Discard); !errors.Is(err, objectnode.ErrPrecondition) {
		t.Fatal("accepted a bundle directory bound to another plan", err)
	}
	if err := run(t.Context(), append(applyWith(retryPlan, ""), "--apply"), io.Discard); !errors.Is(err, objectnode.ErrInvalid) {
		t.Fatal("accepted retry plans without a bundle directory", err)
	}
	checkResult := func(report objectnode.ScrubRepairPlanApplicationReport, status, damagedSource string) {
		t.Helper()
		if !report.Passed || len(report.Entries) != 3 || len(report.Batches) != 2 {
			t.Fatal(report)
		}
		want := map[string]string{ready: "original", damaged: damagedSource, unavailable: "retry"}
		for _, entry := range report.Entries {
			source := want[entry.Target.Key]
			sourceBatch := "batch-001"
			if entry.Target.Key == damaged && source == "original" {
				sourceBatch = "batch-002"
			}
			if source == "" || entry.Status != status || entry.SourcePlan != source || entry.SourceBatch != sourceBatch || entry.Source != "donor-1" {
				t.Fatal(entry)
			}
			delete(want, entry.Target.Key)
		}
		for _, batch := range report.Batches {
			if batch.Status != "complete" {
				t.Fatal(batch)
			}
		}
	}
	var preview objectnode.ScrubRepairPlanApplicationReport
	if err := runJSON(&preview, applyWith(retryPlan, retryBundles)...); err != nil || preview.Apply {
		t.Fatal(preview, err)
	}
	checkResult(preview, "ready", "retry")

	// A verified original now covers one finding present in the retry plan.
	if err := os.WriteFile(filepath.Join(f.donor, paths[damaged]), []byte(damaged), 0o600); err != nil {
		t.Fatal(err)
	}
	var reprepared objectnode.ScrubRepairPlanDirectoryPreparationReport
	if err := runJSON(&reprepared, prepare[:len(prepare)-1]...); err != nil || !reprepared.Passed ||
		len(reprepared.Batches) != 2 || len(reprepared.Batches[1].Groups) != 1 {
		t.Fatal(reprepared, err)
	}
	if err := runJSON(&preview, applyWith(retryPlan, retryBundles)...); err != nil || preview.Apply {
		t.Fatal(preview, err)
	}
	checkResult(preview, "ready", "original")
	for key, path := range paths {
		if _, err := os.Lstat(filepath.Join(f.follower, path)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("validation or preview changed payload", key, err)
		}
	}
	corruptBundle := filepath.Join(reprepared.Batches[1].Groups[0].Bundle, findings[damaged].ID+".data")
	if err := os.WriteFile(corruptBundle, bytes.Repeat([]byte("x"), len(damaged)), 0o600); err != nil {
		t.Fatal(err)
	}
	var applied objectnode.ScrubRepairPlanApplicationReport
	remaining := filepath.Join(f.dir, "remaining-retry")
	args := append(applyWith(retryPlan, retryBundles), "--apply", "--verify-data", "--remaining-findings-dir", remaining)
	if err := runJSON(&applied, args...); err != nil || !applied.Apply || applied.Verification == nil || applied.Verification.State != "verified" ||
		applied.RemainingFindingsDirectory == nil || applied.RemainingFindingsDirectory.Count != 0 {
		t.Fatal(applied, err)
	}
	checkResult(applied, "repaired", "retry")
}
