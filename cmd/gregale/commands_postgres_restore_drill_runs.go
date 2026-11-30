package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func cmdPostgresRestoreDrillRun(args []string) int {
	const usage = "usage: gregale postgres restore-drill-run DATABASE --point-in-time RFC3339 [--expect-table SCHEMA.TABLE] [--run-id UUID] [--wait]"
	fs := newFlagSet("postgres restore-drill-run", flag.ContinueOnError)
	pointArg := fs.String("point-in-time", "", "restore timestamp in RFC3339")
	table := fs.String("expect-table", "", "check that this schema.table can be read on the copy")
	runID := fs.String("run-id", "", "reuse this UUID after an uncertain request")
	wait := fs.Bool("wait", false, "wait for the check and cleanup to finish")
	timeout := fs.Duration("timeout", 10*time.Minute, "wait deadline")
	interval := fs.Duration("poll-interval", 2*time.Second, "time between status reads")
	if err := fs.Parse(normalizePostgresArgs(args)); err != nil {
		return 1
	}
	point, err := time.Parse(time.RFC3339Nano, *pointArg)
	if fs.NArg() != 1 || err != nil || *timeout <= 0 || *interval <= 0 ||
		!api.ValidManagedPostgresRestoreDrillTable(*table) || *runID != "" && !validPostgresRestoreDrillRunID(*runID) {
		PrintUsage(os.Stderr, usage, "postgres")
		return 1
	}
	if *runID == "" {
		*runID = uuid.NewString()
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	org := client.ProjectOrganization()
	id, err := postgresDatabaseIDInOrganization(ctx, client, org, fs.Arg(0))
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	run, err := client.StartManagedPostgresRestoreDrillRun(ctx, org, id, api.StartManagedPostgresRestoreDrillRequest{
		RunID: *runID, PointInTime: point.UTC(), ExpectTable: *table,
	})
	if err != nil {
		return printErr(fmt.Sprintf("Could not start restore drill %s", *runID), err)
	}
	if !*wait {
		return printPostgresRestoreDrill(run)
	}
	waitCtx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	run, err = waitForPostgresRestoreDrill(waitCtx, client, org, id, run, *interval)
	result := printPostgresRestoreDrill(run)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "Could not finish waiting for restore drill %s. Read its status with gregale postgres restore-drill-status %s %s.\n", *runID, id, *runID)
		return 1
	}
	if run.Status != "passed" {
		return 1
	}
	return result
}

func cmdPostgresRestoreDrillStatus(args []string) int {
	if len(args) != 2 || !validPostgresRestoreDrillRunID(args[1]) {
		PrintUsage(os.Stderr, "usage: gregale postgres restore-drill-status DATABASE RUN_ID", "postgres")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	org := client.ProjectOrganization()
	id, err := postgresDatabaseIDInOrganization(ctx, client, org, args[0])
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	run, err := client.GetManagedPostgresRestoreDrillRun(ctx, org, id, args[1])
	if err != nil {
		return printErr("Could not read restore drill status", err)
	}
	return printPostgresRestoreDrill(run)
}

func validPostgresRestoreDrillRunID(raw string) bool {
	id, err := uuid.Parse(raw)
	return err == nil && id != uuid.Nil && id.String() == raw
}

func waitForPostgresRestoreDrill(ctx context.Context, client *api.Client, org, id string, run api.ManagedPostgresRestoreDrillRun, interval time.Duration) (api.ManagedPostgresRestoreDrillRun, error) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for run.Step != "complete" {
		select {
		case <-ctx.Done():
			return run, ctx.Err()
		case <-ticker.C:
		}
		next, err := client.GetManagedPostgresRestoreDrillRun(ctx, org, id, run.RunID)
		if err != nil {
			return run, err
		}
		run = next
	}
	return run, nil
}

func printPostgresRestoreDrill(run api.ManagedPostgresRestoreDrillRun) int {
	if jsonOutput {
		return jsonOut(writeJSON(run))
	}
	_, _ = fmt.Fprintf(osStdout, "Restore drill %s for %s: %s (%s)\n", run.RunID, run.SourceDatabaseID, run.Status, run.Step)
	_, _ = fmt.Fprintf(osStdout, "  Restore point: %s\n", run.PointInTime.Format(time.RFC3339Nano))
	if run.ExpectTable != "" {
		_, _ = fmt.Fprintf(osStdout, "  Expected table: %s\n", run.ExpectTable)
	}
	if run.Code != "" {
		_, _ = fmt.Fprintf(osStdout, "  Result: %s\n", run.Code)
	}
	if run.TimeToCheckMS != nil {
		_, _ = fmt.Fprintf(osStdout, "  Time to SQL check: %s\n", time.Duration(*run.TimeToCheckMS)*time.Millisecond)
	}
	return 0
}

func cmdPostgresRestoreDrillList(args []string) int {
	fs := newFlagSet("postgres restore-drill-list", flag.ContinueOnError)
	limit := fs.Int("limit", api.ManagedPostgresRestoreDrillDefaultLimit, "page size")
	cursor := fs.String("cursor", "", "next_cursor from a previous page")
	if err := fs.Parse(normalizePostgresArgs(args)); err != nil {
		return 1
	}
	if fs.NArg() != 1 || *limit < 1 || *limit > api.ManagedPostgresRestoreDrillMaxLimit ||
		*cursor != "" && !validPostgresRestoreDrillRunID(*cursor) {
		PrintUsage(os.Stderr, "usage: gregale postgres restore-drill-list DATABASE [--limit N] [--cursor UUID]", "postgres")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	org := client.ProjectOrganization()
	id, err := postgresDatabaseIDInOrganization(ctx, client, org, fs.Arg(0))
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	page, err := client.ListManagedPostgresRestoreDrills(ctx, org, id, *limit, *cursor)
	if err != nil {
		return printErr("Could not read restore drill history", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(page))
	}
	if len(page.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No restore drills recorded on this page.")
	}
	for _, run := range page.Items {
		_, _ = fmt.Fprintf(osStdout, "%s  %s  %s\n", run.CreatedAt.Format(time.RFC3339Nano), run.RunID, postgresRestoreDrillOutcome(run))
		if run.MatchesCurrentSource != nil && !*run.MatchesCurrentSource {
			_, _ = fmt.Fprintln(osStdout, "  Previous source data identity")
		}
	}
	if page.NextCursor != "" {
		_, _ = fmt.Fprintf(osStdout, "Next page: --cursor %s\n", page.NextCursor)
	}
	return 0
}

func cmdPostgresRestoreDrillCheck(args []string) int {
	fs := newFlagSet("postgres restore-drill-check", flag.ContinueOnError)
	maxAgeArg := fs.String("max-age", "", "maximum age of the latest drill's successful SQL check")
	if err := fs.Parse(normalizePostgresArgs(args)); err != nil {
		return 1
	}
	if fs.NArg() != 1 || *maxAgeArg == "" {
		PrintUsage(os.Stderr, "usage: gregale postgres restore-drill-check DATABASE --max-age DURATION", "postgres")
		return 1
	}
	maxAge, err := api.ParseManagedPostgresRestoreDrillMaxAge(*maxAgeArg)
	if err != nil {
		return printErr("Invalid restore drill age limit", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	org := client.ProjectOrganization()
	id, err := postgresDatabaseIDInOrganization(ctx, client, org, fs.Arg(0))
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	check, err := client.GetManagedPostgresRestoreDrillCheck(ctx, org, id, maxAge)
	if err != nil {
		return printErr("Could not check restore drill freshness", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(check)); code != 0 {
			return code
		}
	} else {
		renderPostgresRestoreDrillCheck(osStdout, fs.Arg(0), maxAge, check)
	}
	if !check.Passed {
		return 1
	}
	return 0
}

func renderPostgresRestoreDrillCheck(w io.Writer, database string, maxAge time.Duration, check api.ManagedPostgresRestoreDrillCheck) {
	_, _ = fmt.Fprintf(w, "Restore drill check for %s — %s (%s)\n", database, check.Status, check.Code)
	_, _ = fmt.Fprintf(w, "  %s Maximum check age %s.\n", check.Detail, maxAge)
	if run := check.LatestAttempt; run != nil {
		_, _ = fmt.Fprintf(w, "  Latest attempt %s — %s\n", run.RunID, postgresRestoreDrillOutcome(*run))
		_, _ = fmt.Fprintf(w, "  Restore point %s\n", run.PointInTime.Format(time.RFC3339Nano))
		if check.CheckAgeSeconds != nil && run.CheckedAt != nil {
			_, _ = fmt.Fprintf(w, "  SQL check age %s\n", check.EvaluatedAt.Sub(*run.CheckedAt).Round(time.Second))
		}
	}
	if run := check.LastSuccess; run != nil && (check.LatestAttempt == nil || run.RunID != check.LatestAttempt.RunID) {
		_, _ = fmt.Fprintf(w, "  Last successful check %s", run.RunID)
		if check.LastSuccessAgeSeconds != nil && run.CheckedAt != nil {
			_, _ = fmt.Fprintf(w, " (%s ago)", check.EvaluatedAt.Sub(*run.CheckedAt).Round(time.Second))
		}
		_, _ = fmt.Fprintln(w)
	}
}

func postgresRestoreDrillOutcome(run api.ManagedPostgresRestoreDrillRun) string {
	step := run.Step
	if step == "cleanup" {
		step = "cleanup pending"
	}
	outcome := fmt.Sprintf("%s (%s)", run.Status, step)
	if run.Code != "" {
		outcome += " — " + run.Code
	}
	return outcome
}

func renderPostgresRestoreDrillSummary(w io.Writer, attempt, success *api.ManagedPostgresRestoreDrillRun) {
	if attempt != nil {
		_, _ = fmt.Fprintf(w, "  Latest restore drill attempt: %s — %s\n", attempt.RunID, postgresRestoreDrillOutcome(*attempt))
	}
	if success != nil && success.CheckedAt != nil {
		_, _ = fmt.Fprintf(w, "  Latest successful restore drill: %s (%s ago)\n", success.RunID, max(0, time.Since(*success.CheckedAt)).Round(time.Second))
	}
}
