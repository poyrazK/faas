package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func cmdPostgresRestoreDrillRun(args []string) int {
	const usage = "usage: gregale postgres drill run DATABASE --point-in-time RFC3339 [--expect-table SCHEMA.TABLE] [--checks FILE] [--run-id UUID] [--wait]"
	fs := newFlagSet("postgres restore-drill-run", flag.ContinueOnError)
	pointArg := fs.String("point-in-time", "", "restore timestamp in RFC3339")
	table := fs.String("expect-table", "", "check that this schema.table can be read on the copy")
	checkFile := fs.String("checks", "", "JSON file with named row checks")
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
	var checks []api.ManagedPostgresRestoreDrillRowCheck
	if flagSet(fs, "checks") {
		checks, err = readRestoreDrillChecks(*checkFile)
		if err != nil {
			return printErr("Could not load restore drill checks", err)
		}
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
		RunID: *runID, PointInTime: point.UTC(), ExpectTable: *table, Checks: checks,
	})
	if err != nil {
		return printErr(fmt.Sprintf("Could not start restore drill %s", *runID), err)
	}
	if !*wait {
		return printPostgresRestoreDrill(run)
	}
	return finishPostgresRestoreDrill(ctx, client, org, id, run, *timeout, *interval)
}

func finishPostgresRestoreDrill(ctx context.Context, client *api.Client, org, databaseID string, run api.ManagedPostgresRestoreDrillRun, timeout, interval time.Duration) int {
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	run, err := waitForPostgresRestoreDrill(waitCtx, client, org, databaseID, run, interval)
	result := printPostgresRestoreDrill(run)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "Could not finish waiting for restore drill %s. Read its status with gregale postgres drill status %s %s.\n", run.RunID, databaseID, run.RunID)
		return 1
	}
	if run.Status != "passed" {
		return 1
	}
	return result
}

func readRestoreDrillChecks(path string) ([]api.ManagedPostgresRestoreDrillRowCheck, error) {
	file, err := openCustomerFile(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	const limit = api.ManagedPostgresRestoreDrillMaxCheckBytes
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, fmt.Errorf("checks file exceeds %d bytes", limit)
	}
	var checks []api.ManagedPostgresRestoreDrillRowCheck
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&checks); err != nil || len(checks) == 0 || decoder.Decode(new(json.RawMessage)) != io.EOF {
		return nil, fmt.Errorf("checks file must contain one JSON array of row checks with at least one entry")
	}
	return checks, api.ValidateManagedPostgresRestoreDrillChecks(checks)
}

func cmdPostgresRestoreDrillStatus(args []string) int {
	if len(args) != 2 || !validPostgresRestoreDrillRunID(args[1]) {
		PrintUsage(os.Stderr, "usage: gregale postgres drill status DATABASE RUN_ID", "postgres")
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
		if !strings.EqualFold(next.SourceDatabaseID, id) || next.RunID != run.RunID ||
			run.ScheduleRevision != next.ScheduleRevision || !slices.EqualFunc(run.CheckResults, next.CheckResults, func(a, b api.ManagedPostgresRestoreDrillRowCheckResult) bool {
			return a.Name == b.Name
		}) || !next.RestoreDrillRowChecksConsistent() {
			return run, fmt.Errorf("the drill receipt did not confirm the expected row checks")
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
	for _, check := range run.CheckResults {
		_, _ = fmt.Fprintf(osStdout, "  %s: %s (%s)\n", check.Name, check.Status, check.Code)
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
		PrintUsage(os.Stderr, "usage: gregale postgres drill list DATABASE [--limit N] [--cursor UUID]", "postgres")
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
	requireScheduled := fs.Bool("require-scheduled-checks", false, "require passing row checks from the current schedule")
	revision := fs.String("schedule-revision", "", "require scheduled evidence for this reviewed revision")
	receiptPath := fs.String("verification-receipt", "", "pin the live check to a passing schedule verification receipt")
	policyPath := fs.String("policy", "", "check all databases in a versioned restore drill policy")
	if err := fs.Parse(normalizePostgresArgs(args)); err != nil {
		return 1
	}
	if flagSet(fs, "policy") {
		if fs.NArg() != 0 || flagSetAny(fs, "max-age", "require-scheduled-checks", "schedule-revision", "verification-receipt") {
			return printErr("Invalid restore drill policy", invalidRestoreDrillPolicy("--policy supplies the database IDs, freshness limits and receipts."))
		}
		return cmdPostgresRestoreDrillPolicy(*policyPath)
	}
	if fs.NArg() != 1 || *maxAgeArg == "" {
		PrintUsage(os.Stderr, "usage: gregale postgres drill check DATABASE --max-age DURATION [--require-scheduled-checks [--schedule-revision UUID] | --verification-receipt FILE]\n       gregale postgres drill check --policy FILE", "postgres")
		return 1
	}
	fromReceipt := flagSet(fs, "verification-receipt")
	if fromReceipt && (flagSet(fs, "schedule-revision") || (flagSet(fs, "require-scheduled-checks") && !*requireScheduled)) {
		return printErr("Invalid restore drill check", api.ErrValidation("--verification-receipt selects the reviewed revision and requires scheduled row checks"))
	}
	if flagSet(fs, "schedule-revision") && *revision == "" {
		return printErr("Invalid restore drill schedule revision", api.ErrValidation("--schedule-revision requires a reviewed revision UUID"))
	}
	if err := api.ValidateManagedPostgresRestoreDrillCheckRevision(*revision, *requireScheduled); err != nil {
		return printErr("Invalid restore drill schedule revision", err)
	}
	maxAge, err := api.ParseManagedPostgresRestoreDrillMaxAge(*maxAgeArg)
	if err != nil {
		return printErr("Invalid restore drill age limit", err)
	}
	var reviewed restoreDrillVerifyReceipt
	if fromReceipt {
		reviewed, err = readVerifiedRestoreDrillReceipt(*receiptPath)
		if err != nil {
			return printErr("Could not use restore drill verification receipt", err)
		}
		*revision, *requireScheduled = reviewed.ScheduleRevision, true
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	org := client.ProjectOrganization()
	if fromReceipt {
		if err := reviewed.checkOrganization(org); err != nil {
			return printErr("Could not use restore drill verification receipt", err)
		}
	}
	id, err := postgresDatabaseIDInOrganization(ctx, client, org, fs.Arg(0))
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	if fromReceipt {
		id, err = reviewed.checkDatabase(id)
		if err != nil {
			return printErr("Could not use restore drill verification receipt", err)
		}
	}
	verdict, err := checkPostgresRestoreDrillFreshness(ctx, client, org, id, maxAge, *requireScheduled, *revision)
	if err != nil {
		return printErr("Could not check restore drill freshness", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(verdict)); code != 0 {
			return code
		}
	} else {
		renderPostgresRestoreDrillCheck(osStdout, fs.Arg(0), maxAge, verdict)
	}
	if !verdict.Passed {
		return 1
	}
	return 0
}

func checkPostgresRestoreDrillFreshness(ctx context.Context, client *api.Client, org, id string, maxAge time.Duration, requireScheduled bool, revision string) (api.ManagedPostgresRestoreDrillPinnedCheck, error) {
	check, err := client.GetManagedPostgresRestoreDrillCheckWithOptions(ctx, org, id, maxAge,
		api.ManagedPostgresRestoreDrillCheckOptions{RequireScheduledChecks: requireScheduled})
	if err != nil {
		return api.ManagedPostgresRestoreDrillPinnedCheck{}, err
	}
	return check.WithExpectedScheduleRevision(revision), nil
}

func renderPostgresRestoreDrillCheck(w io.Writer, database string, maxAge time.Duration, check api.ManagedPostgresRestoreDrillPinnedCheck) {
	_, _ = fmt.Fprintf(w, "Restore drill check for %s — %s (%s)\n", database, check.Status, check.Code)
	_, _ = fmt.Fprintf(w, "  %s Maximum check age %s.\n", check.Detail, maxAge)
	if check.ExpectedScheduleRevision != "" {
		observed := check.ScheduleRevision
		if observed == "" {
			observed = "unavailable"
		}
		_, _ = fmt.Fprintf(w, "  Schedule revision %s observed, %s expected\n", observed, check.ExpectedScheduleRevision)
	}
	if run := check.LatestAttempt; run != nil {
		_, _ = fmt.Fprintf(w, "  Latest attempt %s — %s\n", run.RunID, postgresRestoreDrillOutcome(*run))
		if check.RequireScheduledChecks {
			for _, verdict := range run.CheckResults {
				_, _ = fmt.Fprintf(w, "    %s: %s (%s)\n", verdict.Name, verdict.Status, verdict.Code)
			}
		}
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
