package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const bucketBackupDrillDefaultMaxBytes int64 = 1 << 30

type bucketBackupRestoreDrillReport struct {
	Version            int                     `json:"version"`
	Policy             string                  `json:"policy"`
	Destination        bucketBackupDestination `json:"destination"`
	BackupID           string                  `json:"backup_id,omitempty"`
	ManifestSHA256     string                  `json:"manifest_sha256,omitempty"`
	ManifestVersionID  string                  `json:"manifest_version_id,omitempty"`
	Status             string                  `json:"status"`
	CapturedAt         time.Time               `json:"captured_at,omitzero"`
	StartedAt          time.Time               `json:"started_at"`
	CompletedAt        time.Time               `json:"completed_at"`
	SnapshotAgeSeconds int64                   `json:"snapshot_age_seconds"`
	ElapsedMillis      int64                   `json:"elapsed_millis"`
	MaxBytes           int64                   `json:"max_bytes"`
	ExpectedObjects    int                     `json:"objects_expected"`
	ExpectedBytes      int64                   `json:"bytes_expected"`
	bucketBackupRestoreStats
	Issues []bucketBackupRestoreDrillIssue `json:"issues,omitempty"`
}

type bucketBackupRestoreDrillIssue struct {
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

func cmdBucketBackupRestoreDrill(args []string) int {
	if len(args) == 0 {
		return printBucketBackupUsage()
	}
	flags := newFlagSet("bucket backup restore-drill", flag.ContinueOnError)
	setFlagOutput(flags, osStderr)
	var destination bucketBackupDestination
	bindBucketBackupDestination(flags, &destination)
	scratch := flags.String("scratch", os.TempDir(), "directory for temporary drill files")
	maxBytes := flags.Int64("max-bytes", bucketBackupDrillDefaultMaxBytes, "maximum total payload bytes to restore")
	timeout := flags.Duration("timeout", 15*time.Minute, "deadline for reading and restoring the backup")
	out := flags.String("out", "", "save a successful restore drill receipt to a new private file")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return printBucketBackupUsage()
	}
	if !api.ValidAppSlug(args[0]) || *scratch == "" || *maxBytes < 0 || *timeout <= 0 || *timeout > api.MaxObjectTransferTimeout {
		return printErr("Invalid backup restore drill", fmt.Errorf("provide a policy, a scratch directory, a nonnegative --max-bytes, and a positive --timeout up to %s", api.MaxObjectTransferTimeout))
	}
	target, err := openBucketBackupTarget(destination)
	if err != nil {
		return printErr("Invalid backup destination", err)
	}
	destination.Endpoint = strings.TrimSuffix(destination.Endpoint, "/")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()

	report := runBucketBackupRestoreDrill(ctx, target, args[0], destination, *scratch, *maxBytes)
	if report.Status == "passed" && *out != "" {
		if err := writeNewPrivateJSONFile(*out, report); err != nil {
			return printErr("Could not save backup restore drill receipt", err)
		}
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else if err := renderBucketBackupRestoreDrill(report); err != nil {
		return printErr("Could not write backup restore drill report", err)
	}
	if report.Status != "passed" {
		return 1
	}
	return 0
}

func runBucketBackupRestoreDrill(ctx context.Context, target bucketBackupSnapshotReader, policy string,
	destination bucketBackupDestination, scratch string, maxBytes int64,
) (report bucketBackupRestoreDrillReport) {
	start := time.Now()
	report = bucketBackupRestoreDrillReport{
		Version: 1, Policy: policy, Destination: destination, MaxBytes: maxBytes,
		StartedAt: start.UTC(), Status: "incomplete",
	}
	defer func() {
		finished := time.Now()
		report.CompletedAt = finished.UTC()
		report.ElapsedMillis = finished.Sub(start).Milliseconds()
	}()
	latest, manifest, err := readLatestVerifiedBucketBackup(ctx, target, policy)
	if latest != nil {
		report.BackupID, report.ManifestSHA256, report.CapturedAt = latest.ID, latest.ManifestSHA256, latest.CapturedAt
		report.ManifestVersionID = latest.ManifestVersionID
		report.SnapshotAgeSeconds = max(0, int64(time.Since(latest.CapturedAt)/time.Second))
	}
	switch {
	case ctx.Err() != nil:
		report.issue("interrupted", ctx.Err())
		return report
	case err != nil:
		report.issue("snapshot_read_error", err)
		return report
	case latest == nil:
		report.Status = "failed"
		report.issue("missing_backup", nil)
		return report
	}
	report.ExpectedObjects = len(manifest.Objects)
	for _, object := range manifest.Objects {
		report.ExpectedBytes += object.Source.SizeBytes
	}
	if report.ExpectedBytes > maxBytes {
		report.Status = "failed"
		report.issue("byte_budget_exceeded", fmt.Errorf("the manifest needs %d bytes and --max-bytes permits %d", report.ExpectedBytes, maxBytes))
		return report
	}

	parent, err := os.OpenRoot(scratch)
	if err != nil {
		report.Status = "failed"
		report.issue("scratch_error", err)
		return report
	}
	defer closeBucketResource(parent)
	name, root, identity, err := openBucketBackupDrillWorkspace(parent)
	if err != nil {
		report.Status = "failed"
		report.issue("scratch_error", err)
		return report
	}
	defer func() {
		if err := removeBucketBackupDrillWorkspace(parent, root, name, identity); err != nil {
			report.Status = "failed"
			report.issue("cleanup_error", fmt.Errorf("remove drill directory %s: %w", name, err))
		}
	}()
	stats, err := restoreBucketBackupInto(ctx, target, manifest, root, api.MaxObjectTransferTimeout)
	report.bucketBackupRestoreStats = stats
	switch {
	case ctx.Err() != nil:
		report.issue("interrupted", ctx.Err())
	case err != nil:
		report.Status = "failed"
		report.issue("restore_error", err)
	default:
		report.Status = "passed"
	}
	return report
}

func openBucketBackupDrillWorkspace(parent *os.Root) (string, *os.Root, os.FileInfo, error) {
	name := "gregale-restore-drill-" + uuid.NewString()
	if err := parent.Mkdir(name, 0700); err != nil {
		return "", nil, nil, err
	}
	identity, err := parent.Lstat(name)
	if err != nil {
		return "", nil, nil, err
	}
	if !identity.IsDir() {
		return "", nil, nil, errors.New("drill workspace was replaced")
	}
	if err := checkPrivateStateDir(name, identity); err != nil {
		return "", nil, nil, errors.Join(err, removeBucketBackupDrillDirectory(parent, name, identity))
	}
	root, err := openArtifactTaskDirectory(parent, name)
	if err != nil {
		return "", nil, nil, errors.Join(err, removeBucketBackupDrillDirectory(parent, name, identity))
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(opened, identity) {
		closeBucketResource(root)
		return "", nil, nil, errors.Join(errors.New("drill directory was replaced"), err, removeBucketBackupDrillDirectory(parent, name, identity))
	}
	return name, root, identity, nil
}

func removeBucketBackupDrillWorkspace(parent, workspace *os.Root, name string, identity os.FileInfo) error {
	entries, err := fs.ReadDir(workspace.FS(), ".")
	if err != nil {
		return errors.Join(err, workspace.Close())
	}
	for _, entry := range entries {
		err = errors.Join(err, workspace.RemoveAll(entry.Name()))
	}
	if err := errors.Join(err, workspace.Close()); err != nil {
		return err
	}
	return removeBucketBackupDrillDirectory(parent, name, identity)
}

func removeBucketBackupDrillDirectory(parent *os.Root, name string, identity os.FileInfo) error {
	current, err := parent.Lstat(name)
	if err != nil {
		return err
	}
	if !current.IsDir() || !os.SameFile(identity, current) {
		return errors.New("drill directory was replaced")
	}
	return parent.Remove(name)
}

func (r *bucketBackupRestoreDrillReport) issue(code string, err error) {
	issue := bucketBackupRestoreDrillIssue{Code: code}
	if err != nil {
		issue.Detail = redactErrorText(err.Error())
	}
	r.Issues = append(r.Issues, issue)
}

func renderBucketBackupRestoreDrill(report bucketBackupRestoreDrillReport) error {
	if _, err := fmt.Fprintf(osStdout, "Restore drill for %s %s\n", report.Policy, report.Status); err != nil {
		return err
	}
	if report.BackupID != "" {
		if _, err := fmt.Fprintf(osStdout,
			"Backup ID: %s\nManifest SHA-256: %s\nSnapshot age: %s\nRestored %d of %d objects and %d of %d bytes in %s\n",
			report.BackupID, report.ManifestSHA256, time.Duration(report.SnapshotAgeSeconds)*time.Second,
			report.Objects, report.ExpectedObjects, report.Bytes, report.ExpectedBytes,
			time.Duration(report.ElapsedMillis)*time.Millisecond); err != nil {
			return err
		}
	}
	for _, issue := range report.Issues {
		if _, err := fmt.Fprintln(osStdout, " ", issue.Code, issue.Detail); err != nil {
			return err
		}
	}
	return nil
}
