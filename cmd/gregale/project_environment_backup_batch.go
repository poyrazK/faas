package main

import (
	"context"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdProjectsEnvironmentBackupBatch(args []string) int {
	const command = "environment backup-refresh"
	usage := "usage: gregale " + command + " plan PROJECT ENVIRONMENT [--include-at-risk] | apply PROJECT ENVIRONMENT BATCH_ID --plan-digest DIGEST [--include-at-risk] [--yes] [--wait] | status PROJECT ENVIRONMENT BATCH_ID"
	if len(args) == 0 {
		PrintUsage(os.Stderr, usage, "projects environments")
		return 1
	}
	mode := args[0]
	fs := newFlagSet(command+" "+mode, flag.ContinueOnError)
	var digest string
	var opts api.ProjectEnvironmentBackupBatchPlanOptions
	var yes, wait bool
	var timeout time.Duration
	if mode == "plan" || mode == "apply" {
		fs.BoolVar(&opts.IncludeAtRisk, "include-at-risk", false, "include passing backups whose next run starts at or after expiry")
	}
	if mode == "apply" {
		fs.StringVar(&digest, "plan-digest", "", "digest of the reviewed plan")
		fs.BoolVar(&yes, "yes", false, "approve the exact batch plan")
		fs.BoolVar(&wait, "wait", false, "wait for the batch and its environment backup check")
		fs.DurationVar(&timeout, "timeout", 45*time.Minute, "maximum wait for the batch")
	}
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	want := 3
	if mode == "plan" {
		want = 2
	}
	if fs.NArg() != want || !api.ValidProjectSlug(fs.Arg(0)) || !api.ValidProjectEnvironmentSlug(fs.Arg(1)) ||
		(want == 3 && !validPostgresRestoreDrillRunID(fs.Arg(2))) ||
		(mode != "plan" && mode != "apply" && mode != "status") {
		PrintUsage(os.Stderr, usage, "projects environments")
		return 1
	}
	if mode == "apply" {
		raw, err := hex.DecodeString(digest)
		if err != nil || len(raw) != 32 || hex.EncodeToString(raw) != digest || timeout <= 0 {
			PrintUsage(os.Stderr, usage, "projects environments")
			return 1
		}
		if !yes {
			question := "Apply the reviewed backup refresh batch " + fs.Arg(2) + "?"
			if code := confirmYesNo(question, "--yes", "environment backup refresh"); code != 0 {
				return code
			}
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	org, project, environment := client.ProjectOrganization(), fs.Arg(0), fs.Arg(1)
	if mode == "plan" {
		plan, err := client.PlanProjectEnvironmentBackupBatchWithOptions(ctx, org, project, environment, opts)
		if err != nil {
			return printErr("Could not review backup refresh batch", err)
		}
		return printEnvironmentBackupBatchPlan(plan)
	}
	id := fs.Arg(2)
	var batch api.ProjectEnvironmentBackupBatch
	if mode == "status" {
		batch, err = client.GetProjectEnvironmentBackupBatch(ctx, org, project, environment, id)
	} else {
		batch, err = client.AdvanceProjectEnvironmentBackupBatchWithOptions(ctx, org, project, environment, id, digest, opts)
	}
	if err != nil {
		return printErr("Could not "+mode+" backup refresh batch "+id, err)
	}
	if wait {
		waitCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		for !batch.Done() && err == nil {
			batch, err = waitEnvironmentBackupBatchStep(waitCtx, client, org, project, environment, batch)
		}
	}
	code := printEnvironmentBackupBatch(batch)
	if err != nil {
		_, _ = fmt.Fprintf(osStderr, "Stopped waiting for batch %s (%v). Check its progress with the same project, environment and batch ID.\n", id, err)
		return 1
	}
	if batch.Done() && (batch.State != "finished" || batch.Check == nil || !batch.Check.Ready()) {
		return 1
	}
	return code
}

func waitEnvironmentBackupBatchStep(ctx context.Context, client *api.Client, org, project, environment string, batch api.ProjectEnvironmentBackupBatch) (api.ProjectEnvironmentBackupBatch, error) {
	const interval = 5 * time.Second
	if err := sleepContext(ctx, interval); err != nil {
		return batch, err
	}
	var next api.ProjectEnvironmentBackupBatch
	var err error
	if batch.State == "awaiting_resume" {
		next, err = client.AdvanceProjectEnvironmentBackupBatch(ctx, org, project, environment, batch.Plan.BatchID, batch.Plan.PlanDigest)
	} else {
		next, err = readPostgresOperationWithRetry(ctx, interval, func(ctx context.Context) (api.ProjectEnvironmentBackupBatch, error) {
			return client.GetProjectEnvironmentBackupBatch(ctx, org, project, environment, batch.Plan.BatchID)
		})
	}
	if err != nil {
		return batch, err
	}
	return next, nil
}

func printEnvironmentBackupBatchPlan(plan api.ProjectEnvironmentBackupBatchPlan) int {
	if jsonOutput {
		return jsonOut(writeJSON(plan))
	}
	_, _ = fmt.Fprintf(osStdout, "Backup refresh plan for %s/%s\nBatch ID\t%s\nPlan digest\t%s\n",
		plan.ProjectSlug, plan.Environment, plan.BatchID, plan.PlanDigest)
	if plan.IncludeAtRisk {
		_, _ = fmt.Fprintln(osStdout, "Use --include-at-risk when applying this plan.")
	}
	for _, database := range plan.Databases {
		_, _ = fmt.Fprintf(osStdout, "  %s\t%s [%s]\n", database.DatabaseID, database.Action, database.Code)
		if database.Plan != nil {
			if database.FreshUntil != nil {
				_, _ = fmt.Fprintf(osStdout, "    Current backup expires %s, next scheduled start %s\n",
					database.FreshUntil.UTC().Format(time.RFC3339), database.Plan.NextRunAt.UTC().Format(time.RFC3339))
				if notice := database.Plan.PromotionReadinessNotice; notice != "" {
					_, _ = fmt.Fprintln(osStdout, "    "+notice)
				}
			}
			_, _ = fmt.Fprintf(osStdout, "    Private bucket %s (app %s), daily at %s UTC\n", database.Plan.BucketID, database.Plan.BucketAppID, database.Plan.DailyAtUTC)
		}
		for _, binding := range database.Bindings {
			_, _ = fmt.Fprintf(osStdout, "    %s / %s\n", binding.WorkloadSlug, binding.EnvironmentKey)
		}
		if database.FollowUp != nil {
			_, _ = fmt.Fprintf(osStdout, "    %s\n", strings.Join(database.FollowUp.CommandArgs, " "))
		}
	}
	return 0
}

func printEnvironmentBackupBatch(batch api.ProjectEnvironmentBackupBatch) int {
	if jsonOutput {
		return jsonOut(writeJSON(batch))
	}
	_, _ = fmt.Fprintf(osStdout, "Backup refresh batch %s\nState\t%s\n", batch.Plan.BatchID, batch.State)
	if batch.Code != "" {
		_, _ = fmt.Fprintf(osStdout, "Reason\t%s\n", batch.Code)
	}
	if p := batch.Progress; p != nil {
		// Older servers may omit the count while still returning item receipts.
		satisfied := batch.ProgressAt(p.EvaluatedAt).SatisfiedDatabases
		if satisfied == 0 {
			_, _ = fmt.Fprintf(osStdout, "Progress\t%d of %d backups verified\n", p.VerifiedDatabases, p.TotalDatabases)
		} else {
			_, _ = fmt.Fprintf(osStdout, "Progress\t%d of %d backup items complete (%d newly verified, %d already verified)\n",
				p.VerifiedDatabases+satisfied, p.TotalDatabases, p.VerifiedDatabases, satisfied)
		}
		switch p.EstimateStatus {
		case "estimated":
			_, _ = fmt.Fprintf(osStdout, "Estimated remaining\t%s to %s\n",
				time.Duration(*p.RemainingMinSeconds)*time.Second, time.Duration(*p.RemainingMaxSeconds)*time.Second)
		case "unknown":
			_, _ = fmt.Fprintf(osStdout, "Estimated remaining\tUnknown (%s)\n", strings.ReplaceAll(p.EstimateReason, "_", " "))
		}
		if p.EarliestReviewedExpiry != nil {
			_, _ = fmt.Fprintf(osStdout, "Earliest reviewed expiry\t%s\n", p.EarliestReviewedExpiry.UTC().Format(time.RFC3339))
		}
	}
	for _, item := range batch.Items {
		state := "pending"
		if item.Refresh != nil {
			state = item.Refresh.State
		} else if item.SatisfiedByVerificationID != "" {
			state = "already verified (" + item.SatisfiedByVerificationID + ")"
		}
		_, _ = fmt.Fprintf(osStdout, "  %s\t%s\t%s\n", item.DatabaseID, state, item.OperationID)
	}
	if batch.Check != nil {
		_, _ = fmt.Fprintf(osStdout, "Current environment backup check\t%s [%s]\n", batch.Check.Status, batch.Check.Code)
	}
	return 0
}
