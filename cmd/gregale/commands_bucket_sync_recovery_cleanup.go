package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
)

type bucketSyncRecoveryCleanupReport struct {
	Directory         string                           `json:"directory"`
	BackupDirectory   string                           `json:"backup_directory"`
	PreserveDirectory string                           `json:"preserve_directory,omitempty"`
	Confirmed         bool                             `json:"confirmed"`
	Entries           []bucketSyncRecoveryCleanupEntry `json:"entries"`
}

type bucketSyncRecoveryCleanupEntry struct {
	Path             string   `json:"path"`
	Operation        string   `json:"operation"`
	Phase            string   `json:"phase,omitempty"`
	Status           string   `json:"status"`
	StagingDirectory string   `json:"staging_directory,omitempty"`
	Links            []string `json:"links,omitempty"`
	RemovedLinks     []string `json:"removed_links,omitempty"`
	Detail           string   `json:"detail,omitempty"`
}

func cmdBucketSyncRecoveryCleanup(args []string) int {
	if len(args) == 0 || args[0] == "" {
		PrintUsage(osStderr, bucketSyncUsage, "bucket")
		return 1
	}
	flags := newFlagSet("bucket sync recovery-cleanup", flag.ContinueOnError)
	setFlagOutput(flags, osStderr)
	receiptPath := flags.String("receipt", "", "check files against the original restore receipt")
	reviewPath := flags.String("review", "", "inspect the saved recovery review")
	backupPath := flags.String("backup-directory", "", "check the backup directory used by apply-review")
	preservePath := flags.String("preserve-directory", "", "also check the rollback-review run for this directory")
	confirm := flags.Bool("confirm", false, "remove verified redundant staging links")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		PrintUsage(osStderr, bucketSyncUsage, "bucket")
		return 1
	}
	if *receiptPath == "" || *reviewPath == "" || *backupPath == "" {
		return printErr("Could not clean recovery staging", errors.New("--receipt, --review, and --backup-directory require paths"))
	}
	if *preservePath == "" && flagWasSet(flags, "preserve-directory") {
		return printErr("Could not clean recovery staging", errors.New("--preserve-directory requires a path"))
	}
	review, reviewDigest, err := readBucketSyncReviewInputs(args[0], *receiptPath, *reviewPath)
	if err != nil {
		return printErr("Could not clean recovery staging", err)
	}
	backup, err := filepath.Abs(*backupPath)
	if err != nil {
		return printErr("Could not resolve backup directory", err)
	}
	var preserve string
	if *preservePath != "" {
		preserve, err = filepath.Abs(*preservePath)
		if err != nil {
			return printErr("Could not resolve preserve directory", err)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	report, err := cleanBucketSyncRecoveryStaging(ctx, review, reviewDigest, backup, preserve, *confirm)
	if err != nil {
		return printErr("Could not clean recovery staging", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else if err := renderBucketSyncRecoveryCleanup(osStdout, report); err != nil {
		return printErr("Could not write recovery cleanup report", err)
	}
	for _, entry := range report.Entries {
		if entry.Status == "conflict" || entry.Status == "failed" {
			return 1
		}
	}
	return 0
}

type bucketSyncRecoveryCleanupRoots struct {
	restore, backup, preserve *os.Root
}

func cleanBucketSyncRecoveryStaging(ctx context.Context, review bucketSyncCandidateReview, reviewDigest, backupPath, preservePath string, confirm bool) (bucketSyncRecoveryCleanupReport, error) {
	scope, err := openBucketSyncRecoveryScope(review, reviewDigest, backupPath, preservePath, confirm)
	if err != nil {
		return bucketSyncRecoveryCleanupReport{}, err
	}
	defer scope.close()
	report := bucketSyncRecoveryCleanupReport{
		Directory: scope.paths.restore, BackupDirectory: scope.paths.backup, PreserveDirectory: scope.preservePath,
		Confirmed: confirm, Entries: []bucketSyncRecoveryCleanupEntry{},
	}
	if scope.applyDir == "" {
		return report, scope.verifyRunUnchanged()
	}
	var roots bucketSyncRecoveryCleanupRoots
	for _, directory := range []struct {
		path string
		root **os.Root
	}{{scope.paths.restore, &roots.restore}, {scope.paths.backup, &roots.backup}, {scope.preservePath, &roots.preserve}} {
		if directory.path == "" {
			continue
		}
		root, err := openBucketSyncPullRoot(directory.path, false)
		if err != nil {
			return report, fmt.Errorf("inspect %q: %w", directory.path, err)
		}
		*directory.root = root
		if root != nil {
			defer closeBucketResource(root)
		}
	}

	for i, entry := range review.Entries {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		if entry.Status != "ready" {
			continue
		}
		name := path.Base(entry.Path)
		apply, err := readBucketSyncRecoveryStatusJournal(scope.applyDir, i, name)
		if err != nil {
			report.Entries = append(report.Entries, bucketSyncRecoveryCleanupEntry{
				Path: entry.Path, Operation: "apply", Status: "conflict", Detail: redactErrorText(err.Error()),
			})
			continue
		}
		rollback, err := readBucketSyncRecoveryStatusJournal(scope.rollbackDir, i, name)
		if err != nil {
			report.Entries = append(report.Entries, bucketSyncRecoveryCleanupEntry{
				Path: entry.Path, Operation: "rollback", Status: "conflict", Detail: redactErrorText(err.Error()),
			})
			continue
		}
		if rollback.Phase != "" && apply.Phase != "completed" {
			report.Entries = append(report.Entries, bucketSyncRecoveryCleanupEntry{
				Path: entry.Path, Operation: "rollback", Phase: rollback.Phase, Status: "conflict", Detail: "rollback journal has no completed apply entry",
			})
			continue
		}
		rolledBack := rollback.Phase == "completed"
		if apply.Phase != "" {
			result := newBucketSyncRecoveryCleanupEntry(entry.Path, "apply", apply)
			if apply.Phase != "completed" || scope.rollbackDir != "" && !rolledBack {
				result.Status, result.Detail = "retained", "recovery operation is pending"
			} else {
				cleanBucketSyncRecoveryWork(ctx, roots, entry, rolledBack, confirm, scope.lock != nil, &result)
			}
			report.Entries = append(report.Entries, result)
		}
		if rollback.Phase != "" {
			result := newBucketSyncRecoveryCleanupEntry(entry.Path, "rollback", rollback)
			if !rolledBack {
				result.Status, result.Detail = "retained", "recovery operation is pending"
			} else {
				cleanBucketSyncRecoveryWork(ctx, roots, entry, true, confirm, scope.lock != nil, &result)
			}
			report.Entries = append(report.Entries, result)
		}
	}
	return report, scope.verifyRunUnchanged()
}

func newBucketSyncRecoveryCleanupEntry(relative, operation string, journal bucketSyncReviewFileJournal) bucketSyncRecoveryCleanupEntry {
	return bucketSyncRecoveryCleanupEntry{
		Path: relative, Operation: operation, Phase: journal.Phase,
		StagingDirectory: path.Join(path.Dir(relative), bucketSyncReviewWorkPrefix+journal.ID),
	}
}

func renderBucketSyncRecoveryCleanup(w io.Writer, report bucketSyncRecoveryCleanupReport) error {
	if len(report.Entries) == 0 {
		_, err := fmt.Fprintln(w, "No matching recovery entries.")
		return err
	}
	table := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "STATUS\tOPERATION\tPATH\tSTAGING DIRECTORY\tLINKS\tDETAIL")
	for _, entry := range report.Entries {
		_, _ = fmt.Fprintf(table, "%s\t%s\t%q\t%q\t%s\t%q\n", entry.Status, entry.Operation, entry.Path,
			entry.StagingDirectory, strings.Join(entry.Links, ", "), entry.Detail)
	}
	return table.Flush()
}
