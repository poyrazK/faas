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

func cmdPostgresBackupRefresh(args []string, status bool) int {
	command := "postgres backup refresh"
	if status {
		command += "-status"
	}
	fs := newFlagSet(command, flag.ContinueOnError)
	var operation, planDigest string
	var preview, wait, yes bool
	var timeout time.Duration
	if !status {
		fs.StringVar(&operation, "operation-id", "", "stable operation UUID to reuse after interruption")
		fs.StringVar(&planDigest, "plan-digest", "", "exact digest from a previous preview")
		fs.BoolVar(&preview, "plan", false, "preview the exact schedule and destination")
		fs.BoolVar(&wait, "wait", false, "wait for delivery, verification and cleanup")
		fs.BoolVar(&yes, "yes", false, "approve the reviewed refresh")
		fs.DurationVar(&timeout, "timeout", 30*time.Minute, "maximum time to wait")
	}
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if status {
		if fs.NArg() != 2 || !validPostgresRestoreDrillRunID(fs.Arg(1)) {
			PrintUsage(os.Stderr, "usage: gregale "+command+" DATABASE OPERATION_ID", "postgres")
			return 1
		}
		operation = fs.Arg(1)
	} else if fs.NArg() != 1 || operation != "" && !validPostgresRestoreDrillRunID(operation) ||
		timeout <= 0 || preview && (operation != "" || yes || wait || planDigest != "") {
		PrintUsage(os.Stderr, "usage: gregale "+command+" DATABASE [--plan | --yes [--operation-id UUID] [--plan-digest DIGEST] [--wait]]", "postgres")
		return 1
	}
	if planDigest != "" && !api.ValidBackupRefreshDigest(planDigest) {
		return printErr("Invalid backup refresh plan digest", &APIError{Problem: *api.ErrValidation("plan-digest must be 64 lowercase hexadecimal characters")})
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
	var run api.ManagedPostgresBackupRefresh
	if operation != "" {
		existing, readErr := client.GetManagedPostgresBackupRefresh(ctx, org, database, operation)
		var problem *api.APIError
		if readErr != nil && (status || !errors.As(readErr, &problem) || problem.Problem.Status != http.StatusNotFound) {
			return printErr("Could not read backup refresh", readErr)
		}
		if readErr == nil && planDigest != "" && existing.PlanDigest != planDigest {
			return printBackupRefreshPlanChanged("The existing operation could not be matched to the supplied plan digest.")
		}
		run = existing
	}
	if run.OperationID == "" {
		plan, err := client.PlanManagedPostgresBackupRefresh(ctx, org, database)
		if err != nil {
			return printErr("Could not plan backup refresh", err)
		}
		if preview && jsonOutput {
			return jsonOut(writeJSON(plan))
		}
		if !jsonOutput {
			out := osStderr
			if preview {
				out = osStdout
			}
			_, _ = fmt.Fprintf(out, "Database\t%s (%s)\nPrivate bucket\t%s (app %s)\nDaily schedule\t%s UTC\nNext daily run\t%s\nPlan digest\t%s\n", fs.Arg(0), database,
				plan.BucketID, plan.BucketAppID, plan.DailyAtUTC, plan.NextRunAt.UTC().Format(time.RFC3339), plan.PlanDigest)
			_, _ = fmt.Fprintln(out, "Export a fresh archive, deliver it to this bucket, restore it into a temporary database, check SQL, and delete the temporary database. Standard storage and verification usage applies.")
			if plan.PromotionReadinessNotice != "" {
				_, _ = fmt.Fprintln(out, plan.PromotionReadinessNotice)
			}
		}
		if preview {
			return 0
		}
		if planDigest != "" && planDigest != plan.PlanDigest {
			return printBackupRefreshPlanChanged("Read the current plan before approving a new refresh.")
		}
		if !yes {
			if code := confirmYesNo("Deliver and verify this backup now?", "--yes", "backup refresh"); code != 0 {
				return code
			}
		}
		if operation == "" {
			operation = uuid.NewString()
		}
		if !jsonOutput {
			_, _ = fmt.Fprintf(osStderr, "Backup refresh operation %s. Plan digest %s.\n", operation, plan.PlanDigest)
		}
		run, err = client.StartManagedPostgresBackupRefresh(ctx, org, database, operation, api.StartManagedPostgresBackupRefreshRequest{PlanDigest: plan.PlanDigest})
		if err != nil {
			return printErr("Could not start backup refresh "+operation, &backupStartError{
				err: err, recovery: postgresBackupRecovery{OperationID: operation, PlanDigest: plan.PlanDigest},
			})
		}
	}
	if wait {
		waitCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		run, err = waitForPostgresBackup(waitCtx, run, 3*time.Second, func(ctx context.Context) (api.ManagedPostgresBackupRefresh, error) {
			return client.GetManagedPostgresBackupRefresh(ctx, org, database, run.OperationID)
		})
	}
	code := printPostgresBackupRefresh(run)
	if err != nil {
		return printPostgresBackupWaitError(err, org, postgresBackupRecovery{OperationID: operation},
			"postgres", "backup", "get", database, operation)
	}
	if run.State == "failed" {
		return 1
	}
	return code
}

func printBackupRefreshPlanChanged(detail string) int {
	const title = "Backup refresh plan changed"
	return printErr(title, &APIError{Problem: *api.NewProblem(http.StatusConflict, api.CodePostgresBackupRefreshPlanChanged, title, detail)})
}

func printPostgresBackupRefresh(run api.ManagedPostgresBackupRefresh) int {
	if jsonOutput {
		return jsonOut(writeJSON(run))
	}
	_, _ = fmt.Fprintf(osStdout, "Backup refresh\t%s\nState\t%s\n", run.OperationID, run.State)
	if run.ArchiveID != "" {
		_, _ = fmt.Fprintf(osStdout, "Archive\t%s\n", run.ArchiveID)
	}
	if run.ErrorCode != "" {
		_, _ = fmt.Fprintf(osStdout, "Error\t%s\n", run.ErrorCode)
	}
	if proof := run.Verification; proof != nil {
		_, _ = fmt.Fprintf(osStdout, "Verification\t%s (%s)\n", proof.RunID, proof.State)
		if proof.CheckedAt != nil {
			_, _ = fmt.Fprintf(osStdout, "SQL checked at\t%s\n", proof.CheckedAt.UTC().Format(time.RFC3339))
		}
		if proof.CleanupCode != "" {
			_, _ = fmt.Fprintf(osStdout, "Cleanup\t%s\n", proof.CleanupCode)
		}
	}
	return 0
}
