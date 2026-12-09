package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal/lockrisk"
)

const suggestMigrationUsage = "usage: gregale postgres migration suggest --base-ref REF --file PATH [--head-ref REF] [--root DIR] [--runner-transaction-mode MODE] [--verify --major N] [--workload NAME] [--writer-case NAME]"

type postgresMigrationSuggestionReport struct {
	Status     string                                   `json:"status"`
	Code       string                                   `json:"code"`
	NextAction string                                   `json:"next_action"`
	Path       string                                   `json:"path"`
	Root       string                                   `json:"root"`
	BaseSHA    string                                   `json:"base_sha,omitempty"`
	HeadSHA    string                                   `json:"head_sha,omitempty"`
	Line       int                                      `json:"line,omitempty"`
	Diff       string                                   `json:"diff,omitempty"`
	Before     *postgresMigrationReplayReport           `json:"before,omitempty"`
	After      *postgresMigrationReplayReport           `json:"after,omitempty"`
	StagedPlan *postgresrehearsal.StagedColumnChange    `json:"staged_plan,omitempty"`
	Blockers   []postgresrehearsal.MigrationPlanBlocker `json:"blockers,omitempty"`
	Expansion  *postgresMigrationReplayReport           `json:"expansion,omitempty"`
	Backfill   *postgresMigrationReplayReport           `json:"backfill,omitempty"`
	Writers    *stagedWriterCompatibilityReport         `json:"writer_compatibility,omitempty"`
}

type postgresMigrationSuggestionOptions struct {
	root, base, head, file, runnerMode, workload, writerCase string
	major                                                    int
	verify                                                   bool
}

func cmdPostgresMigrationSuggest(args []string) int {
	var options postgresMigrationSuggestionOptions
	fs := newFlagSet("postgres migration suggest", flag.ContinueOnError)
	fs.StringVar(&options.root, "root", ".", "app source directory relative to the Git repository root")
	fs.StringVar(&options.base, "base-ref", "", "local Git ref for the deployed base commit")
	fs.StringVar(&options.head, "head-ref", "HEAD", "local Git ref for the candidate commit")
	fs.StringVar(&options.file, "file", "", "repository-relative candidate migration file")
	fs.StringVar(&options.runnerMode, "runner-transaction-mode", "", "transactional or nontransactional")
	fs.StringVar(&options.workload, "workload", "", "named base workload to verify")
	fs.StringVar(&options.writerCase, "writer-case", "", "verify only this named staged writer case")
	fs.IntVar(&options.major, "major", 0, "PostgreSQL major used for verification")
	fs.BoolVar(&options.verify, "verify", false, "rehearse the preview on fresh local PostgreSQL databases")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if options.root == "" || options.base == "" || options.head == "" || options.file == "" || fs.NArg() != 0 {
		PrintUsage(osStderr, suggestMigrationUsage, "postgres")
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	options.root = path.Clean(options.root)
	return renderPostgresMigrationSuggestion(suggestPostgresMigration(ctx, options))
}

func suggestPostgresMigration(ctx context.Context, options postgresMigrationSuggestionOptions) postgresMigrationSuggestionReport {
	report := postgresMigrationSuggestionReport{Path: options.file, Root: options.root}
	decision := func(status, code, action string) postgresMigrationSuggestionReport {
		report.Status, report.Code, report.NextAction = status, code, action
		return report
	}
	if !api.ValidPostgresMigrationLockRiskPath(options.file) || !filepath.IsLocal(options.file) ||
		path.Dir(options.file) != path.Join(options.root, "migrations") {
		return decision("blocked", "invalid_candidate_migration_file", "Use a repository-relative SQL file in the selected app's migrations directory.")
	}
	if options.runnerMode != "" && options.runnerMode != "transactional" && options.runnerMode != "nontransactional" {
		return decision("blocked", "invalid_runner_transaction_mode", "Set --runner-transaction-mode to transactional or nontransactional.")
	}
	if options.writerCase != "" && !options.verify {
		return decision("blocked", "writer_case_requires_verification", "Pass --verify with the source PostgreSQL major to run a writer case.")
	}
	if options.verify && (options.major < 15 || options.major > 18) {
		return decision("blocked", "postgres_major_required", "Set --major to the source database's PostgreSQL major version from 15 through 18.")
	}
	planCtx, cancel := context.WithTimeout(ctx, gitMetadataTimeout)
	preflight, plan := planLocalPostgresMigration(planCtx, "", options.root, options.base, options.head)
	defer cancel()
	report.BaseSHA, report.HeadSHA = preflight.BaseSHA, preflight.HeadSHA
	if ctx.Err() != nil {
		return decision("interrupted", "suggestion_interrupted", "Run the suggestion again when ready.")
	}
	if preflight.Status != "ready" {
		finding := preflight.Findings[0]
		return decision("blocked", finding.Code, finding.NextAction)
	}
	target := slices.Index(plan.HeadFiles, path.Base(options.file))
	if target < 0 {
		return decision("blocked", "candidate_migration_file_required", "Choose a newly added migration from the verified candidate commit.")
	}
	sql := plan.Request.HeadMigrations[target]
	if column, line, code := lockrisk.ReviewColumnWidening(sql, plan.Request.BaseMigrations); column.Table != "" || code != "" {
		report.Line = line
		if code != "" {
			action := postgresrehearsal.ColumnChangeBlockerAction(code)
			report.Blockers = []postgresrehearsal.MigrationPlanBlocker{{Code: code, NextAction: action}}
			return decision("manual_review", code, action)
		}
		staged := postgresrehearsal.PlanStagedColumnChange(column)
		report.StagedPlan = &staged
		if !options.verify {
			return decision("suggested", postgresrehearsal.StagedColumnChangeSuggestionCode,
				"Review the staged plan and the changes each writer needs. Use --verify with the source PostgreSQL major to rehearse expansion and backfill.")
		}
		cases, writers := loadStagedWriterCases(planCtx, report, options)
		if ctx.Err() != nil {
			return decision("interrupted", "suggestion_interrupted", "Run the suggestion again when ready.")
		}
		report.Writers = writers
		if writers.Status == "blocked" {
			return decision(writers.Status, writers.Code, writers.NextAction)
		}
		return verifyStagedColumnChange(ctx, report, plan, target, options, cases)
	}
	if options.writerCase != "" {
		return decision("blocked", "writer_case_requires_staged_change", "Choose a supported staged column widening to run writer cases.")
	}
	draft, ok := lockrisk.SuggestConcurrentIndex(sql)
	if !ok {
		return decision("manual_review", "index_rewrite_unsupported", "Review the file manually. The preview supports a standalone index build or a supported integer-to-bigint column change.")
	}
	report.Line = draft.Line
	if options.runnerMode == "transactional" {
		return decision("manual_review", "runner_wraps_migrations", "Use the runner's supported nontransactional migration mechanism before trying a concurrent index build.")
	}
	if options.runnerMode == "" {
		return decision("manual_review", "runner_transaction_mode_required", "Confirm this file runs outside a transaction block, then add --runner-transaction-mode nontransactional.")
	}
	diff, err := postgresMigrationSuggestionDiff(planCtx, options.file, sql, draft.SQL)
	if err != nil {
		if ctx.Err() != nil {
			return decision("interrupted", "suggestion_interrupted", "Run the suggestion again when ready.")
		}
		return decision("blocked", "local_patch_unavailable", "Check local Git and temporary storage, then retry.")
	}
	report.Diff = diff
	if !options.verify {
		return decision("suggested", postgresrehearsal.ConcurrentIndexSuggestionCode, "Review the local diff and confirm the target is an ordinary non-partitioned table. Use --verify with the source PostgreSQL major to compare traffic and smoke checks.")
	}
	if plan.Traffic == nil {
		return decision("inconclusive", api.PostgresMigrationTrafficWorkloadRequired, api.DescribePostgresMigrationTrafficBudget(api.PostgresMigrationTrafficWorkloadRequired).NextAction)
	}
	if options.workload != "" || len(plan.Traffic.Workloads) != 0 {
		var selected *postgresrehearsal.TrafficWorkload
		for _, workload := range plan.Traffic.Workloads {
			if workload.Name == options.workload {
				selected = &postgresrehearsal.TrafficWorkload{ReadSQL: workload.ReadSQL, WriteSQL: workload.WriteSQL, Budget: workload.Budget}
				break
			}
		}
		if selected == nil {
			return decision("blocked", "traffic_workload_selection_required", "Pass --workload with a name from the verified base commit.")
		}
		plan.Traffic = selected
	}
	return verifyPostgresMigrationSuggestion(ctx, report, plan, target, draft, options.major)
}

func postgresMigrationSuggestionDiff(ctx context.Context, file, before, after string) (string, error) {
	tmp, err := os.MkdirTemp("", "gregale-migration-suggestion-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	for _, revision := range []struct{ dir, sql string }{{"a", before}, {"b", after}} {
		target := filepath.Join(tmp, revision.dir, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(target, []byte(revision.sql), 0o600); err != nil {
			return "", err
		}
	}
	cmd := rehearsalGitCommand(ctx, tmp, "-c", "core.quotePath=true", "-c", "core.autocrlf=false", "diff",
		"--no-index", "--no-ext-diff", "--no-textconv", "--no-color", "--no-prefix", "--", "a/"+file, "b/"+file)
	diff, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && len(diff) != 0 {
		return string(diff), nil
	}
	return "", errors.New("could not render draft migration diff")
}

var errSuggestionIndexTable = errors.New("concurrent index requires an ordinary non-partitioned table")

func verifyPostgresMigrationSuggestion(ctx context.Context, report postgresMigrationSuggestionReport, plan postgresrehearsal.NamedPRPlan,
	target int, draft lockrisk.ConcurrentIndexDraft, major int,
) postgresMigrationSuggestionReport {
	draftPlan := plan
	draftPlan.Request.HeadMigrations = slices.Clone(plan.Request.HeadMigrations)
	draftPlan.Request.HeadMigrations[target] = draft.SQL
	if err := postgresrehearsal.ValidatePlan(draftPlan.Request); err != nil {
		report.Status, report.Code = "blocked", "suggestion_plan_budget_exceeded"
		report.NextAction = "Reduce the rehearsal SQL size and retry verification."
		return report
	}
	traffic := postgresrehearsal.PlanFileTraffic(plan.Traffic, plan.HeadFiles, report.Root, report.Path)
	input := postgresMigrationReplayReport{Root: report.Root, BaseSHA: report.BaseSHA, HeadSHA: report.HeadSHA, Major: major}
	before := executeLocalPostgresMigrationReplay(ctx, input, plan, traffic, nil)
	report.Before = &before
	if ctx.Err() == nil && before.Status != "blocked" && before.Cleanup == nil {
		identifier := pgx.Identifier{draft.Table}
		if draft.Schema != "" {
			identifier = pgx.Identifier{draft.Schema, draft.Table}
		}
		check := func(ctx context.Context, conn *pgx.Conn, index int) error {
			if index != target {
				return nil
			}
			// Check in the actual migration session. Earlier migration files
			// may have set search_path or opened a transaction.
			var ordinary bool
			err := conn.QueryRow(ctx, `SELECT EXISTS (
				SELECT 1 FROM pg_catalog.pg_class WHERE oid = pg_catalog.to_regclass($1)
					AND relkind = 'r' AND relpersistence <> 't' AND NOT relispartition
			)`, identifier.Sanitize()).Scan(&ordinary)
			if err != nil {
				return err
			}
			if !ordinary {
				return errSuggestionIndexTable
			}
			return nil
		}
		after := executeLocalPostgresMigrationReplay(ctx, input, draftPlan, traffic, &postgresReplayChecks{Before: check})
		report.After = &after
	}
	return assessPostgresMigrationSuggestion(ctx, report)
}

func assessPostgresMigrationSuggestion(ctx context.Context, report postgresMigrationSuggestionReport) postgresMigrationSuggestionReport {
	before, after := report.Before, report.After
	switch {
	case ctx.Err() != nil:
		report.Status, report.Code, report.NextAction = "interrupted", "suggestion_interrupted", "Run the comparison again when ready."
	case after != nil && after.Code == "concurrent_index_table_unsupported":
		report.Status, report.Code, report.NextAction = "manual_review", after.Code, after.NextAction
	case before.Cleanup != nil || after != nil && after.Cleanup != nil:
		report.Status, report.Code, report.NextAction = "inconclusive", "suggestion_cleanup_failed", "Review the cleanup status and rerun verification."
	case after == nil || after.Status == "blocked":
		report.Status, report.Code, report.NextAction = "inconclusive", "suggestion_replay_unavailable", "Review the replay setup before retrying the comparison."
	case after.Status == "failed":
		report.Status, report.Code, report.NextAction = "failed", "suggestion_replay_failed", "Review the after replay, including SQL, smoke and traffic evidence."
	case after.Status != "passed" || after.Traffic == nil || after.Traffic.Path != report.Path ||
		after.TrafficBudget == nil || after.TrafficBudget.Code != api.PostgresMigrationTrafficBudgetPassed ||
		!postgresMigrationSuggestionSmokePassed(after):
		report.Status, report.Code, report.NextAction = "inconclusive", "suggestion_after_evidence_incomplete", "Collect overlapping traffic and both smoke results for the same file after the rewrite."
	case before.TrafficBudget == nil || before.Code != api.PostgresMigrationTrafficLockTimeout ||
		before.TrafficBudget.Path != report.Path || !postgresMigrationSuggestionSmokePassed(before):
		report.Status, report.Code, report.NextAction = "inconclusive", "suggestion_lock_timeout_not_reproduced", "Use a representative synthetic fixture and workload that reproduces the original lock timeout on this file."
	default:
		report.Status, report.Code, report.NextAction = "verified", "concurrent_index_suggestion_verified", "Review and commit the proposed change, then run the hosted rehearsal for the new commit pair."
	}
	return report
}

func postgresMigrationSuggestionSmokePassed(report *postgresMigrationReplayReport) bool {
	return report.BaseSmoke != nil && report.BaseSmoke.Status == "passed" && report.HeadSmoke != nil && report.HeadSmoke.Status == "passed"
}

func renderPostgresMigrationSuggestion(report postgresMigrationSuggestionReport) int {
	if jsonOutput {
		if exit := jsonOut(json.NewEncoder(osStdout).Encode(report)); exit != 0 {
			return exit
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "PostgreSQL migration suggestion: %s (%s)\nFile: %q\n%s\n", report.Status, report.Code, report.Path, report.NextAction)
		if report.Before != nil {
			_, _ = fmt.Fprintf(osStdout, "Before: %s (%s)\n", report.Before.Status, report.Before.Code)
		}
		if report.After != nil {
			_, _ = fmt.Fprintf(osStdout, "After: %s (%s)\n", report.After.Status, report.After.Code)
		}
		if report.StagedPlan != nil {
			for _, stage := range report.StagedPlan.Stages {
				_, _ = fmt.Fprintf(osStdout, "\n%s · %s\n", stage.ID, stage.Action)
				for _, change := range stage.ApplicationChanges {
					_, _ = fmt.Fprintln(osStdout, "  "+change)
				}
				for _, check := range stage.Checks {
					_, _ = fmt.Fprintln(osStdout, "  "+check)
				}
				if stage.SQL != "" {
					_, _ = fmt.Fprintln(osStdout, stage.SQL)
				}
			}
			if report.Expansion != nil {
				_, _ = fmt.Fprintf(osStdout, "\nExpansion rehearsal: %s (%s)\n", report.Expansion.Status, report.Expansion.Code)
			}
			if report.Backfill != nil {
				_, _ = fmt.Fprintf(osStdout, "Backfill rehearsal: %s (%s)\n", report.Backfill.Status, report.Backfill.Code)
				printPostgresMigrationTrafficWorkloads(osStdout, report.Backfill.TrafficWorkloads)
			}
		}
		if report.Writers != nil {
			_, _ = fmt.Fprintf(osStdout, "\nWriter compatibility: %s (%s) · %q\n",
				report.Writers.Status, report.Writers.Code, report.Writers.Path)
			for _, item := range report.Writers.Cases {
				_, _ = fmt.Fprintf(osStdout, "  %q: %s (%s)", item.Name, item.Status, item.Code)
				if item.Check != "" {
					_, _ = fmt.Fprintf(osStdout, " · %s", item.Check)
				}
				if item.SQLState != "" {
					_, _ = fmt.Fprintf(osStdout, " · SQLSTATE %s", item.SQLState)
				}
				_, _ = fmt.Fprintln(osStdout)
			}
			if report.Writers.NextAction != "" && report.Writers.NextAction != report.NextAction {
				_, _ = fmt.Fprintln(osStdout, report.Writers.NextAction)
			}
		}
		if report.Diff != "" {
			_, _ = fmt.Fprintln(osStdout, report.Diff)
		}
	}
	switch report.Status {
	case "suggested", "verified":
		return 0
	case "interrupted":
		return 130
	default:
		return 1
	}
}
