package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/objectnode"
)

func TestRecoveryCommands(t *testing.T) {
	dir := t.TempDir()
	source, backup, restored := filepath.Join(dir, "source"), filepath.Join(dir, "backup"), filepath.Join(dir, "restored")
	s, err := objectnode.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.CreateBucket("test-bucket"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Put(t.Context(), "test-bucket", "key", strings.NewReader("body"), 4, objectnode.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	var id string
	for _, args := range [][]string{
		{"backup", "--data-dir", source, "--backup-dir", backup},
		{"verify", "--backup-dir", backup},
		{"restore", "--backup-dir", backup, "--data-dir", restored},
	} {
		var output bytes.Buffer
		if err = run(t.Context(), args, &output); err != nil {
			t.Fatal(args[0], err)
		}
		var info objectnode.BackupInfo
		if err = json.Unmarshal(output.Bytes(), &info); err != nil || info.ID == "" || id != "" && info.ID != id {
			t.Fatal(output.String(), err)
		}
		id = info.ID
	}
	if err = os.RemoveAll(source); err != nil {
		t.Fatal(err)
	}
	node, err := objectnode.Open(restored)
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()
	object, file, err := node.Get("test-bucket", "key")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if object.Size != 4 {
		t.Fatal(object)
	}
}

func TestRecoveryCommandArguments(t *testing.T) {
	for _, args := range [][]string{
		nil, {"unknown"}, {"backup"}, {"restore", "--backup-dir", "backup"},
		{"verify", "--backup-dir", "backup", "--data-dir", "data"},
		{"verify", "--backup-dir", "backup", "extra"},
		{"scrub-repair", "--backup-dir", "backup", "--data-dir", "data"},
		{"scrub-repair", "--data-dir", "data", "--bundle", "bundle", "--finding", "finding"},
		{"scrub-repair", "--data-dir", "data", "--bundle", "bundle", "--backup-dir", "backup"},
		{"prepare-scrub-repair", "--backup-dir", "backup", "--bundle", "bundle"},
		{"prepare-scrub-repair-batch", "--backup-dir", "backup", "--bundle", "bundle"},
		{"plan-scrub-repair-batch", "--findings-file", "findings"},
		{"plan-scrub-repair-batch", "--source", "http://localhost"},
		{"prepare-scrub-repair-batch", "--backup-dir", "backup", "--replica-dir", "follower", "--findings-file", "findings", "--bundle", "bundle"},
		{"prepare-scrub-repair-batch", "--source", "http://localhost", "--bundle", "bundle"},
		{"prepare-scrub-repair-batch", "--source", "http://localhost", "--replica-dir", "follower", "--findings-file", "findings", "--bundle", "bundle"},
		{"prepare-scrub-repair-batch", "--backup-dir", "backup", "--findings-file", "findings", "--bundle", "bundle", "--checkpoint-dir", "checkpoint"},
		{"scrub-repair-batch", "--data-dir", "data"},
		{"replica-scrub", "--data-dir", "data", "--status", "--include-parts"},
		{"replica-scrub", "--data-dir", "data", "--findings", "--include-parts"},
		{"replica-scrub", "--data-dir", "data", "--findings", "--from-preflight", "report.json"},
		{"replica-scrub", "--data-dir", "data", "--export-findings", ""},
		{"replica-scrub", "--data-dir", "data", "--export-findings", "export.json", "--from-preflight", "report.json"},
		{"replica-scrub", "--data-dir", "data", "--export-findings", "export.json", "--findings"},
		{"scrub-repair-batch", "--data-dir", "data", "--bundle", "bundle", "--state-dir", "state"},
		{"replica-scrub-repair-batch", "--data-dir", "data"},
		{"replica-scrub-repair-batch", "--bundle", "bundle"},
		{"prepare-journal-repair", "--replica-dir", "replica", "--bundle", "bundle"},
		{"prepare-journal-repair", "--source", "http://localhost", "--bundle", "bundle"},
		{"prepare-journal-repair", "--source", "http://localhost", "--replica-dir", "replica", "--finding-file", "finding", "--bundle", "bundle"},
		{"journal-repair", "--data-dir", "data"},
		{"replica-journal-repair", "--data-dir", "data"},
		{"replica-journal-repair", "--bundle", "bundle"},
		{"journal-repair", "--data-dir", "data", "--bundle", "bundle", "--state-dir", "state"},
	} {
		var output bytes.Buffer
		if err := run(t.Context(), args, &output); err == nil || output.Len() != 0 {
			t.Fatal("invalid command emitted success", args, err)
		}
	}
}

func TestPrepareScrubRepairBatchReplicaMode(t *testing.T) {
	dir := t.TempDir()
	var output bytes.Buffer
	err := run(t.Context(), []string{"prepare-scrub-repair-batch", "--replica-dir", filepath.Join(dir, "missing-replica"),
		"--findings-file", filepath.Join(dir, "findings.json"), "--bundle", filepath.Join(dir, "bundle")}, &output)
	if !errors.Is(err, os.ErrNotExist) || output.Len() != 0 {
		t.Fatal(output.String(), err)
	}
}

func TestScrubRepairCommand(t *testing.T) {
	dir := t.TempDir()
	data, backup := filepath.Join(dir, "data"), filepath.Join(dir, "backup")
	node, err := objectnode.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = node.Close() })
	if err := node.CreateBucket("test-bucket"); err != nil {
		t.Fatal(err)
	}
	if _, err := node.Put(t.Context(), "test-bucket", "key", strings.NewReader("good"), 4, objectnode.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	_, f, err := node.Get("test-bucket", "key")
	if err != nil {
		t.Fatal(err)
	}
	blob := f.Name()
	_ = f.Close()
	if err := node.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := objectnode.Backup(t.Context(), data, backup); err != nil {
		t.Fatal(err)
	}
	reopened, err := objectnode.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if err := os.WriteFile(blob, []byte("bad!"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.StartScrub(t.Context()); err != nil {
		t.Fatal(err)
	}
	if status, err := reopened.ScrubStep(t.Context(), 1024); err != nil || status.Failures != 1 {
		t.Fatal(status, err)
	}
	findings, err := reopened.ScrubFindings(t.Context(), "", 10)
	if err != nil || len(findings.Items) != 1 {
		t.Fatal(findings, err)
	}
	finding := findings.Items[0]
	export, bundle := filepath.Join(dir, "finding.json"), filepath.Join(dir, "bundle")
	body, err := json.MarshalIndent(finding, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(export, body, 0600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := run(t.Context(), []string{"prepare-scrub-repair",
		"--backup-dir", backup, "--finding-file", export, "--bundle", bundle}, &output); err != nil {
		t.Fatalf("prepare while node is running: %v", err)
	}
	var prepared objectnode.ScrubRepairBundle
	if err := json.Unmarshal(output.Bytes(), &prepared); err != nil || prepared.FindingID != finding.ID || prepared.BackupID == "" {
		t.Fatal(output.String(), err)
	}
	batchExport, batch := filepath.Join(dir, "findings.json"), filepath.Join(dir, "batch")
	body, err = json.Marshal(findings.Items)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(batchExport, body, 0600); err != nil {
		t.Fatal(err)
	}
	output.Reset()
	if err := run(t.Context(), []string{"prepare-scrub-repair-batch", "--backup-dir", backup,
		"--findings-file", batchExport, "--bundle", batch, "--max-objects", "1", "--max-bytes", "4"}, &output); err != nil {
		t.Fatalf("prepare batch while node is running: %v", err)
	}
	var preparedBatch objectnode.ScrubRepairBatch
	if err := json.Unmarshal(output.Bytes(), &preparedBatch); err != nil || preparedBatch.Bytes != 4 ||
		len(preparedBatch.Entries) != 1 || preparedBatch.BackupID != prepared.BackupID {
		t.Fatal(output.String(), err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
	args := []string{"scrub-repair", "--data-dir", data}
	for _, tc := range []struct {
		options []string
		status  string
		body    string
	}{
		{options: []string{"--backup-dir", backup, "--finding", finding.ID}, status: "ready", body: "bad!"},
		{options: []string{"--bundle", bundle}, status: "ready", body: "bad!"},
		{options: []string{"--bundle", bundle, "--apply"}, status: "repaired", body: "good"},
	} {
		var output bytes.Buffer
		if err := run(t.Context(), slices.Concat(args, tc.options), &output); err != nil {
			t.Fatal(err)
		}
		var report objectnode.ScrubRepairReport
		if err := json.Unmarshal(output.Bytes(), &report); err != nil || report.Status != tc.status || report.FindingID != finding.ID || report.BackupID != prepared.BackupID {
			t.Fatal(output.String(), err)
		}
		if body, err := os.ReadFile(blob); err != nil || string(body) != tc.body {
			t.Fatalf("wrong bytes for %s: %q %v", tc.status, body, err)
		}
	}
	batchArgs := []string{"scrub-repair-batch", "--data-dir", data, "--bundle", batch, "--apply"}
	output.Reset()
	if err := run(t.Context(), batchArgs, &output); err != nil {
		t.Fatal(err)
	}
	var batchReport objectnode.ScrubRepairBatchReport
	if err := json.Unmarshal(output.Bytes(), &batchReport); err != nil || !batchReport.Passed ||
		len(batchReport.Entries) != 1 || batchReport.Entries[0].Status != "already_healthy" {
		t.Fatal(output.String(), err)
	}
	if err := os.Remove(filepath.Join(batch, finding.ID+".data")); err != nil {
		t.Fatal(err)
	}
	output.Reset()
	if err := run(t.Context(), batchArgs, &output); err == nil {
		t.Fatal("missing batch blob did not fail")
	}
	if err := json.Unmarshal(output.Bytes(), &batchReport); err != nil || batchReport.Passed ||
		len(batchReport.Entries) != 1 || batchReport.Entries[0].Status != "failed" {
		t.Fatal(output.String(), err)
	}
}
