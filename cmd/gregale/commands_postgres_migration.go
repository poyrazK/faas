package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

const postgresMigrationStatusUsage = "usage: gregale postgres migration status <run-id> [--app SLUG | --report FILE | --repo OWNER/REPO] [--base-sha SHA --head-sha SHA]\n       gregale postgres migration status --app SLUG --pr NUMBER [--base-sha SHA --head-sha SHA [--require-pass] [--require-traffic-pass] [--require-writer-pass --writer-migration PATH] [--wait [--timeout DURATION]]]"

func cmdPostgresMigration(args []string) int {
	if len(args) == 0 {
		PrintUsage(osStderr, "usage: gregale postgres migration <init|preflight|replay|run|status|suggest>", "postgres")
		return 1
	}
	switch args[0] {
	case "init":
		return cmdPostgresMigrationInit(args[1:])
	case "run":
		return cmdPostgresMigrationRun(args[1:])
	case "preflight":
		return cmdPostgresMigrationPreflight(args[1:])
	case "replay":
		return cmdPostgresMigrationReplay(args[1:])
	case "suggest":
		return cmdPostgresMigrationSuggest(args[1:])
	case subStatus:
		return cmdPostgresMigrationStatus(args[1:])
	default:
		PrintUsage(osStderr, "usage: gregale postgres migration <init|preflight|replay|run|status|suggest>", "postgres")
		return 1
	}
}

func cmdPostgresMigrationStatus(args []string) int {
	fs := newFlagSet("postgres migration status", flag.ContinueOnError)
	reportPath := fs.String("report", "", "read a downloaded or locally generated report.json")
	repo := fs.String("repo", "", "GitHub repository (defaults to the current repository)")
	app := fs.String("app", "", "app that owns the managed rehearsal")
	pr := fs.Int64("pr", 0, "read the current managed rehearsal for a GitHub pull request")
	baseSHA := fs.String("base-sha", "", "expected base commit")
	headSHA := fs.String("head-sha", "", "expected candidate commit")
	requirePass := fs.Bool("require-pass", false, "require a passing pull request rehearsal for the exact expected commits")
	requireTraffic := fs.Bool("require-traffic-pass", false, "also require a passing migration traffic budget for the exact expected commits")
	requireWriter := fs.Bool("require-writer-pass", false, "require passing staged writer evidence for the selected migration and exact commits")
	writerMigration := fs.String("writer-migration", "", "repository-relative migration file required by --require-writer-pass")
	wait := fs.Bool("wait", false, "wait for pending evidence with a required PR gate")
	timeout := fs.Duration("timeout", 5*time.Minute, "maximum wait with --wait")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	var byPR, explicitTimeout bool
	fs.Visit(func(f *flag.Flag) {
		byPR = byPR || f.Name == "pr"
		explicitTimeout = explicitTimeout || f.Name == "timeout"
	})
	gated := *requirePass || *requireTraffic || *requireWriter
	if *requireWriter && !api.ValidPostgresWriterMigrationPath(*writerMigration) || !*requireWriter && *writerMigration != "" {
		return printErr("Invalid flags", errors.New("--require-writer-pass and --writer-migration must be used together with a repository-relative migrations/*.sql file"))
	}
	if *wait && (!byPR || !gated) {
		return printErr("Invalid flags", errors.New("--wait requires --pr and a required gate"))
	}
	if explicitTimeout && (!*wait || *timeout <= 0) {
		return printErr("Invalid flags", errors.New("--timeout must be positive and requires --wait"))
	}
	if byPR {
		if fs.NArg() != 0 || *pr <= 0 || *app == "" || *reportPath != "" || *repo != "" {
			PrintUsage(osStderr, postgresMigrationStatusUsage, "postgres")
			return 1
		}
		var waitTimeout time.Duration
		if *wait {
			waitTimeout = *timeout
		}
		return cmdPostgresMigrationPRStatus(*app, *pr, *baseSHA, *headSHA, gated, *requireTraffic, *writerMigration, waitTimeout)
	}
	if gated || fs.NArg() != 1 || *reportPath != "" && *repo != "" || *app != "" && (*reportPath != "" || *repo != "") {
		PrintUsage(osStderr, postgresMigrationStatusUsage, "postgres")
		return 1
	}
	runID := fs.Arg(0)
	if *app != "" {
		return cmdPostgresManagedMigrationStatus(*app, runID, *baseSHA, *headSHA)
	}
	path := *reportPath
	if path == "" {
		run, artifact, ok := postgresrehearsal.GitHubArtifact(runID)
		if !ok {
			return printErr("Invalid run ID", errors.New("use RUN.ATTEMPT for GitHub or pass --report for a local run"))
		}
		dir, err := os.MkdirTemp("", "gregale-postgres-rehearsal-")
		if err != nil {
			return printErr("Could not create an artifact directory", err)
		}
		defer func() { _ = os.RemoveAll(dir) }()
		if err := downloadPostgresRehearsal(run, artifact, *repo, dir); err != nil {
			return printErr("Could not download the rehearsal report", err)
		}
		path = filepath.Join(dir, "report.json")
	}
	file, err := openCustomerFile(path)
	if err != nil {
		return printErr("Could not open the rehearsal report", err)
	}
	defer func() { _ = file.Close() }()
	report, err := postgresrehearsal.Read(file, runID, *baseSHA, *headSHA)
	if err != nil {
		return printErr("Could not read the rehearsal result", err)
	}
	if jsonOutput {
		return jsonOut(json.NewEncoder(osStdout).Encode(report))
	}
	_, _ = fmt.Fprintf(osStdout, "PostgreSQL rehearsal %s: %s\nBase: %s\nCandidate: %s\n", report.RunID, report.Status, report.BaseSHA, report.HeadSHA)
	if check := report.RuntimeChecks.Base; check != nil {
		_, _ = fmt.Fprintf(osStdout, "Previous release on upgraded schema: %s\n", check.Status)
	}
	if check := report.RuntimeChecks.Candidate; check != nil {
		_, _ = fmt.Fprintf(osStdout, "Candidate release on upgraded schema: %s\n", check.Status)
	}
	if report.FailedStep != "" {
		_, _ = fmt.Fprintf(osStdout, "Failed step: %s\n", report.FailedStep)
		if report.FailedLog != "" {
			_, _ = fmt.Fprintf(osStdout, "Artifact log: %s\n", report.FailedLog)
		}
	}
	if report.SchemaDiff != nil {
		_, _ = fmt.Fprintf(osStdout, "Schema changes: %d\n", len(report.SchemaDiff))
	}
	return 0
}

func cmdPostgresMigrationRun(args []string) int {
	fs := newFlagSet("postgres migration run", flag.ContinueOnError)
	app := fs.String("app", "", "app that owns the migration binding")
	plan := fs.String("plan", "", "JSON rehearsal plan containing SQL and an attempt ID")
	wait := fs.Bool("wait", false, "wait for the rehearsal verdict")
	defaultWait := api.PostgresMigrationRehearsalQueueTTL + api.PostgresMigrationRehearsalExecutionTTL + time.Minute
	waitTimeout := fs.Duration("wait-timeout", defaultWait, "maximum time to wait for the rehearsal verdict")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if !api.ValidAppSlug(*app) || *plan == "" || fs.NArg() != 0 || *waitTimeout <= 0 {
		PrintUsage(osStderr, "usage: gregale postgres migration run --app SLUG --plan FILE [--wait] [--wait-timeout DURATION]", "postgres")
		return 1
	}
	file, err := openCustomerFile(*plan)
	if err != nil {
		return printErr("Could not open migration rehearsal plan", err)
	}
	defer func() { _ = file.Close() }()
	const planLimit = 1 << 20
	body, err := io.ReadAll(io.LimitReader(file, planLimit+1))
	var request api.PostgresMigrationRehearsalRequest
	if err != nil || len(body) > planLimit || json.Unmarshal(body, &request) != nil {
		return printErr("Invalid plan", errors.New("provide a JSON rehearsal plan less than 1 MiB"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	run, err := client.StartPostgresMigrationRehearsal(ctx, *app, request)
	if err != nil {
		return printErr("Could not start the managed migration rehearsal", err)
	}
	matches := func(run api.PostgresMigrationRehearsal) bool {
		return run.RunID == request.AttemptID && run.BaseSHA == request.BaseSHA && run.HeadSHA == request.HeadSHA && run.SourceDatabaseID == request.SourceDatabaseID
	}
	if !matches(run) {
		return printErr("Could not confirm rehearsal result", errors.New("the response does not match the submitted plan"))
	}
	if !*wait {
		return renderManagedMigrationRehearsal(run)
	}
	PrintProgress(osStderr, "Waiting for rehearsal %s", run.RunID)
	ctx, cancel := context.WithTimeout(ctx, *waitTimeout)
	defer cancel()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for run.Status == "queued" || run.Status == "running" {
		select {
		case <-ctx.Done():
			return printErr("Stopped waiting", fmt.Errorf("read run %s with `gregale postgres migration status %s --app %s`", run.RunID, run.RunID, *app))
		case <-ticker.C:
			observed, err := client.GetPostgresMigrationRehearsal(ctx, *app, run.RunID)
			if ctx.Err() != nil {
				return printErr("Stopped waiting", fmt.Errorf("read run %s with `gregale postgres migration status %s --app %s`", run.RunID, run.RunID, *app))
			}
			if err != nil {
				return printErr("Could not read the managed migration rehearsal", err)
			}
			if !matches(observed) {
				return printErr("Could not confirm rehearsal result", errors.New("the response does not match the submitted plan"))
			}
			run = observed
		}
	}
	if code := renderManagedMigrationRehearsal(run); code != 0 {
		return code
	}
	if run.Status != "passed" {
		return 1
	}
	return 0
}

func cmdPostgresManagedMigrationStatus(app, runID, baseSHA, headSHA string) int {
	if !api.ValidAppSlug(app) || (baseSHA == "") != (headSHA == "") {
		return printErr("Invalid flags", errors.New("choose a valid app slug and supply both expected SHAs together"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	run, err := client.GetPostgresMigrationRehearsal(context.Background(), app, runID)
	if err != nil {
		return printErr("Could not read the managed migration rehearsal", err)
	}
	if run.RunID != runID || baseSHA != "" && (run.BaseSHA != baseSHA || run.HeadSHA != headSHA) {
		return printErr("Could not confirm rehearsal result", errors.New("the result does not match the requested run and commits"))
	}
	return renderManagedMigrationRehearsal(run)
}

func renderManagedMigrationRehearsal(run api.PostgresMigrationRehearsal) int {
	if jsonOutput {
		return jsonOut(json.NewEncoder(osStdout).Encode(run))
	}
	_, _ = fmt.Fprintf(osStdout, "Managed PostgreSQL rehearsal %s: %s\nStep: %s\nBase: %s\nCandidate: %s\n", run.RunID, run.Status, run.Step, run.BaseSHA, run.HeadSHA)
	if run.Code != "" {
		_, _ = fmt.Fprintf(osStdout, "Reason: %s\n", run.Code)
	}
	printManagedMigrationRunChecks(run)
	return 0
}

func printManagedMigrationRunChecks(run api.PostgresMigrationRehearsal) {
	if run.TestedPostgresMajor > 0 {
		_, _ = fmt.Fprintf(osStdout, "Tested PostgreSQL major: %d\n", run.TestedPostgresMajor)
	}
	if run.BaseSmoke != nil {
		_, _ = fmt.Fprintf(osStdout, "Previous release smoke query: %s\n", run.BaseSmoke.Status)
	}
	if run.HeadSmoke != nil {
		_, _ = fmt.Fprintf(osStdout, "Candidate release smoke query: %s\n", run.HeadSmoke.Status)
	}
	if run.CleanedAt != nil {
		_, _ = fmt.Fprintf(osStdout, "Database removed: %s\n", run.CleanedAt.Format(time.RFC3339))
	} else if !run.ExpiresAt.IsZero() {
		_, _ = fmt.Fprintf(osStdout, "Run expires: %s\n", run.ExpiresAt.Format(time.RFC3339))
	}
}

func downloadPostgresRehearsal(run, artifact, repo, dir string) error {
	gh, err := exec.LookPath("gh")
	if err != nil {
		return errors.New("install and authenticate GitHub CLI or pass --report with a downloaded artifact")
	}
	args := []string{"run", "download", run, "--name", artifact, "--dir", dir}
	if repo != "" {
		args = append(args, "--repo="+repo)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, gh, args...)
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1")
	if err := cmd.Run(); err != nil {
		return errors.New("check GitHub access, the repository and the run attempt; download the artifact manually to use --report")
	}
	return nil
}
