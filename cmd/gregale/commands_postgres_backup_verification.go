package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func cmdPostgresBackup(args []string) int {
	const command = "postgres backup"
	if len(args) > 0 && (args[0] == "refresh" || args[0] == "refresh-status") {
		return cmdPostgresBackupRefresh(args[1:], args[0] == "refresh-status")
	}
	if len(args) > 0 && args[0] == "check" {
		return cmdPostgresBackupCheck(args[1:])
	}
	if len(args) == 0 || args[0] != "verify" && args[0] != "status" {
		PrintUsage(os.Stderr, "usage: gregale "+command+" <verify|status|check|refresh|refresh-status> DATABASE", "postgres")
		return 1
	}
	start := args[0] == "verify"
	fs := newFlagSet(command+" "+args[0], flag.ContinueOnError)
	runID := fs.String("run-id", "", "verification run UUID")
	var latest, wait bool
	var timeout time.Duration
	if start {
		fs.BoolVar(&latest, "latest", false, "verify the latest scheduled delivery")
		fs.BoolVar(&wait, "wait", false, "wait for verification and cleanup")
		fs.DurationVar(&timeout, "timeout", 30*time.Minute, "maximum time to wait")
	}
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	if fs.NArg() != 1 || start && (!latest || timeout <= 0) || *runID != "" && !validPostgresRestoreDrillRunID(*runID) {
		PrintUsage(os.Stderr, "usage: gregale "+command+" verify DATABASE --latest [--run-id UUID] [--wait] | status DATABASE [--run-id UUID]", "postgres")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	org := client.ProjectOrganization()
	database, err := postgresDatabaseIDInOrganization(ctx, client, org, fs.Arg(0))
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	if !start {
		if *runID != "" {
			run, err := client.GetManagedPostgresBackupVerification(ctx, org, database, *runID)
			if err != nil {
				return printErr("Could not read backup verification", err)
			}
			return printPostgresBackupVerification(run)
		}
		status, err := client.GetManagedPostgresBackupVerificationStatus(ctx, org, database)
		if err != nil {
			return printErr("Could not read backup verification status", err)
		}
		return printPostgresBackupVerificationStatus(status)
	}

	if *runID == "" {
		*runID = uuid.NewString()
	}
	run, err := client.StartManagedPostgresBackupVerification(ctx, org, database, api.ManagedPostgresBackupVerificationRequest{RequestID: *runID})
	if err != nil {
		return printErr("Could not start backup verification "+*runID, &backupStartError{err: err, recovery: postgresBackupRecovery{RunID: *runID}})
	}
	if !wait {
		return printPostgresBackupVerification(run)
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	run, err = waitForPostgresBackup(waitCtx, run, 3*time.Second, func(ctx context.Context) (api.ManagedPostgresBackupVerification, error) {
		return client.GetManagedPostgresBackupVerification(ctx, org, database, run.RunID)
	})
	result := printPostgresBackupVerification(run)
	if err != nil {
		return printPostgresBackupWaitError(err, org, postgresBackupRecovery{RunID: *runID},
			"postgres", "backup", "status", database, "--run-id", *runID)
	}
	if run.State != "passed" {
		return 1
	}
	return result
}

type postgresBackupRecovery struct {
	RunID         string `json:"run_id,omitempty"`
	OperationID   string `json:"operation_id,omitempty"`
	PlanDigest    string `json:"plan_digest,omitempty"`
	ResumeCommand string `json:"resume_command,omitempty"`
}

type backupStartError struct {
	err      error
	recovery postgresBackupRecovery
}

func (e *backupStartError) Error() string { return e.err.Error() }
func (e *backupStartError) Unwrap() error { return e.err }

func printPostgresBackupWaitError(err error, org string, recovery postgresBackupRecovery, statusArgs ...string) int {
	args := recoveryCLIArgs()
	if org != "" {
		args = append(args, "--org", org)
	}
	args = append(args, statusArgs...)
	if jsonOutput {
		args = append(args, "--json")
	}
	recovery.ResumeCommand = devSetupShellCommand(args)
	const title = "Stopped waiting for PostgreSQL backup"
	var remote *APIError
	problem := api.Problem{Status: http.StatusBadRequest, Code: "invalid_request", Title: title, Detail: err.Error()}
	switch {
	case errors.As(err, &remote):
		problem = remote.Problem
	case errors.Is(err, context.DeadlineExceeded):
		problem = *api.NewProblem(http.StatusRequestTimeout, "postgres_backup_wait_timeout", title, "The local wait reached its timeout.")
	case errors.Is(err, context.Canceled):
		problem = *api.NewProblem(http.StatusBadRequest, "postgres_backup_wait_interrupted", title, "The local wait was interrupted.")
	case isTransportError(err):
		problem = transportProblem(err)
	}
	problem = diagnosticProblem(problem)
	const code = 1
	if jsonOutput {
		category := exitCategory(exitCodeForStatus(problem.Status))
		if problem.Code == "postgres_backup_wait_interrupted" {
			category = exitCategory(130)
		}
		_ = writeCategorizedJSONWaitProblem(osStderr, problem, code, category, &recovery)
	} else {
		renderAPIError(osStderr, &APIError{Problem: problem})
		_, _ = fmt.Fprintf(osStderr, "Read the current backup status with\n%s\n", recovery.ResumeCommand)
	}
	return code
}

func waitForPostgresBackup[T interface{ Done() bool }](ctx context.Context, run T, interval time.Duration, read func(context.Context) (T, error)) (T, error) {
	for !run.Done() {
		if err := sleepContext(ctx, interval); err != nil {
			return run, err
		}
		next, err := readPostgresOperationWithRetry(ctx, interval, read)
		if err != nil {
			return run, err
		}
		run = next
	}
	return run, nil
}

func readPostgresOperationWithRetry[T any](ctx context.Context, interval time.Duration, read func(context.Context) (T, error)) (T, error) {
	for {
		result, err := read(ctx)
		if !api.TransientReadError(err) {
			return result, err
		}
		now := time.Now()
		if err := sleepContext(ctx, max(interval, api.RetryAfterAt(err, now).Sub(now))); err != nil {
			return result, err
		}
	}
}

func printPostgresBackupVerification(run api.ManagedPostgresBackupVerification) int {
	if jsonOutput {
		return jsonOut(writeJSON(run))
	}
	_, _ = fmt.Fprintf(osStdout, "Backup verification\t%s\nState\t%s\nArchive\t%s\nDelivered at\t%s\n", run.RunID, run.State, run.ArchiveID, run.DeliveredAt.Format(time.RFC3339))
	if run.CheckedAt != nil {
		_, _ = fmt.Fprintf(osStdout, "SQL checked at\t%s\n", run.CheckedAt.Format(time.RFC3339))
	}
	if run.ErrorCode != "" {
		_, _ = fmt.Fprintf(osStdout, "Error\t%s\n", run.ErrorCode)
	}
	if run.CleanupCode != "" {
		_, _ = fmt.Fprintf(osStdout, "Cleanup\t%s\n", run.CleanupCode)
	}
	return 0
}

func printPostgresBackupVerificationStatus(status api.ManagedPostgresBackupVerificationStatus) int {
	if jsonOutput {
		return jsonOut(writeJSON(status))
	}
	if status.LastDeliveredAt != nil {
		_, _ = fmt.Fprintf(osStdout, "Last delivery\t%s\n", status.LastDeliveredAt.Format(time.RFC3339))
		if status.LatestArchiveID != "" {
			_, _ = fmt.Fprintf(osStdout, "Latest archive\t%s\n", status.LatestArchiveID)
		}
		if !status.DeliveryVerifiable {
			_, _ = fmt.Fprintln(osStdout, "Manifest checksum unavailable. Wait for the next scheduled delivery to start a new verification.")
		}
		_, _ = fmt.Fprintf(osStdout, "Latest delivery verified\t%t\n", status.VerifiedLatest)
	} else {
		_, _ = fmt.Fprintln(osStdout, "No delivery recorded for the current schedule.")
	}
	if status.VerifyAfterDelivery {
		_, _ = fmt.Fprintln(osStdout, "Verify after delivery\ton")
	}
	if status.VerificationPending {
		_, _ = fmt.Fprintln(osStdout, "Automatic verification\tqueued")
		if status.VerificationBlocker != "" {
			_, _ = fmt.Fprintf(osStdout, "Queue blocker\t%s\n", status.VerificationBlocker)
		}
	}
	if status.LastPassed != nil && status.LastPassed.CheckedAt != nil {
		_, _ = fmt.Fprintf(osStdout, "Last verified recovery\t%s (archive %s)\n", status.LastPassed.CheckedAt.Format(time.RFC3339), status.LastPassed.ArchiveID)
	}
	if status.LatestRun != nil {
		return printPostgresBackupVerification(*status.LatestRun)
	}
	return 0
}
