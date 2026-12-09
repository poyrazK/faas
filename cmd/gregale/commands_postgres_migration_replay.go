package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path"
	"syscall"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

const replayUsage = "usage: gregale postgres migration replay --base-ref REF --major N [--head-ref REF] [--root DIR] [--require-traffic-pass] [--workload NAME]"

type postgresMigrationReplayReport struct {
	Status           string                                 `json:"status"`
	Code             string                                 `json:"code"`
	Phase            string                                 `json:"phase"`
	NextAction       string                                 `json:"next_action"`
	Root             string                                 `json:"root"`
	BaseSHA          string                                 `json:"base_sha,omitempty"`
	HeadSHA          string                                 `json:"head_sha,omitempty"`
	Major            int                                    `json:"postgres_major"`
	File             string                                 `json:"path,omitempty"`
	Revision         string                                 `json:"revision,omitempty"`
	SQLState         string                                 `json:"sqlstate,omitempty"`
	BaseSmoke        *api.PostgresMigrationSmoke            `json:"base_smoke,omitempty"`
	HeadSmoke        *api.PostgresMigrationSmoke            `json:"head_smoke,omitempty"`
	Cleanup          *postgresReplayProblem                 `json:"cleanup,omitempty"`
	Traffic          *api.PostgresMigrationTraffic          `json:"traffic,omitempty"`
	TrafficBudget    *api.PostgresMigrationTrafficBudget    `json:"traffic_budget,omitempty"`
	TrafficCoverage  *api.PostgresMigrationTrafficCoverage  `json:"traffic_coverage,omitempty"`
	TrafficWorkloads []api.PostgresMigrationTrafficWorkload `json:"traffic_workloads,omitempty"`
}

type postgresReplayProblem struct {
	Code       string `json:"code"`
	NextAction string `json:"next_action"`
}

func cmdPostgresMigrationReplay(args []string) int {
	fs := newFlagSet("postgres migration replay", flag.ContinueOnError)
	root := fs.String("root", ".", "app source directory relative to the Git repository root")
	base := fs.String("base-ref", "", "local Git ref for the deployed base commit")
	head := fs.String("head-ref", "HEAD", "local Git ref for the candidate commit")
	major := fs.Int("major", 0, "PostgreSQL major version of the source database")
	requireTraffic := fs.Bool("require-traffic-pass", false, "require a passing synthetic traffic budget")
	workload := fs.String("workload", "", "replay only this named base workload")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if *base == "" || *head == "" || *root == "" || fs.NArg() != 0 {
		PrintUsage(osStderr, replayUsage, "postgres")
		return 1
	}
	if *major < 15 || *major > 18 {
		return renderPostgresMigrationReplay(postgresMigrationReplayReport{
			Status: "blocked", Code: "postgres_major_required", Phase: "preflight", Root: path.Clean(*root), Major: *major,
			NextAction: "Set --major to the source database's PostgreSQL major version from 15 through 18.",
		})
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return renderPostgresMigrationReplay(replayLocalPostgresMigration(ctx, path.Clean(*root), *base, *head, *major, *requireTraffic, *workload))
}

func replayLocalPostgresMigration(ctx context.Context, root, base, head string, major int, requireTraffic bool, workload string) (report postgresMigrationReplayReport) {
	planCtx, cancelPlan := context.WithTimeout(ctx, gitMetadataTimeout)
	preflight, plan := planLocalPostgresMigration(planCtx, "", root, base, head)
	cancelPlan()
	report = postgresMigrationReplayReport{Root: root, Major: major, BaseSHA: preflight.BaseSHA, HeadSHA: preflight.HeadSHA, Phase: "preflight"}
	if ctx.Err() != nil {
		report.Status, report.Code, report.NextAction = "interrupted", "replay_interrupted", "Run replay again when ready."
		return report
	}
	if preflight.Status != "ready" {
		finding := preflight.Findings[0]
		report.Status, report.Code, report.NextAction = "blocked", finding.Code, finding.NextAction
		report.File, report.Revision = finding.Path, finding.Revision
		if finding.Code == "no_new_migrations" {
			report.Status, report.NextAction = "skipped", "Choose a candidate commit that adds a migration to run a replay."
		}
		return report
	}

	if workload != "" && !api.ValidPostgresMigrationWorkloadName(workload) {
		report.Status, report.Code, report.NextAction = "blocked", "invalid_traffic_workload_name",
			"Use the workload name shown by migration preflight."
		return report
	}
	if workload != "" || requireTraffic && plan.Traffic != nil && len(plan.Traffic.Workloads) != 0 {
		return replayNamedPostgresTraffic(ctx, report, plan, workload)
	}
	if requireTraffic && plan.Traffic == nil {
		budget := api.DescribePostgresMigrationTrafficBudget(api.PostgresMigrationTrafficWorkloadRequired)
		report.Status, report.Code, report.NextAction, report.TrafficBudget = budget.Status, budget.Code, budget.NextAction, &budget
		report.File, report.Revision = path.Join(root, postgresrehearsal.PRTrafficPath), "base"
		return report
	}
	var trafficPlan *postgresrehearsal.TrafficPlan
	if requireTraffic {
		trafficPlan = localPostgresMigrationTrafficPlan(root, plan)
	}
	return executeLocalPostgresMigrationReplay(ctx, report, plan, trafficPlan, nil)
}

type postgresReplayCandidateCheck func(context.Context, *pgx.Conn, int) error

type postgresReplayChecks struct {
	Before  postgresReplayCandidateCheck
	Execute func(context.Context, *pgx.Conn, int, string) error
	After   postgresReplayCandidateCheck

	// AfterSmoke runs against the migrated database before cleanup once both
	// release assertions pass. Its evidence is independent of traffic budgets.
	AfterSmoke func(context.Context, postgresrehearsal.SQLSession)
}

func executeLocalPostgresMigrationReplay(ctx context.Context, input postgresMigrationReplayReport, plan postgresrehearsal.NamedPRPlan,
	trafficPlan *postgresrehearsal.TrafficPlan, checks *postgresReplayChecks,
) (report postgresMigrationReplayReport) {
	report = input
	report.Phase = "prepare"
	database, problem := startPostgresReplayDatabase(ctx, report.Major)
	if database.name != "" {
		defer func() {
			if cleanup := database.close(ctx); cleanup != nil {
				report.Cleanup = cleanup
				if report.Status == "passed" {
					report.Status, report.Phase = "blocked", "cleanup"
					report.Code, report.NextAction = cleanup.Code, cleanup.NextAction
				}
			}
		}()
	}
	if ctx.Err() != nil {
		report.Status, report.Code, report.NextAction = "interrupted", "replay_interrupted", "Run replay again when ready."
		return report
	}
	if problem != nil {
		report.Status, report.Code, report.NextAction = "blocked", problem.Code, problem.NextAction
		return report
	}

	execution, cancel := context.WithTimeout(ctx, api.PostgresMigrationRehearsalExecutionTTL)
	defer cancel()
	hooks := postgresrehearsal.SQLExecutionHooks{
		Migration: database.session(replayMigrationRole, database.migrationPassword, true),
		Runtime:   database.session(replayRuntimeRole, database.runtimePassword, false),
	}
	measurements := make(map[int]api.PostgresMigrationTraffic)
	if trafficPlan != nil || checks != nil {
		hooks.Candidate = func(ctx context.Context, conn *pgx.Conn, _ string, index int, sql string) error {
			if checks != nil && checks.Before != nil {
				if err := checks.Before(ctx, conn, index); err != nil {
					return err
				}
			}
			apply := func(ctx context.Context) error {
				if checks != nil && checks.Execute != nil {
					return checks.Execute(ctx, conn, index, sql)
				}
				return postgresrehearsal.ExecuteSQL(ctx, conn, sql)
			}
			err := executeLocalReplayCandidate(ctx, conn, index, trafficPlan, measurements, hooks, apply)
			if err == nil && checks != nil && checks.After != nil {
				err = checks.After(ctx, conn, index)
			}
			return err
		}
	}
	result, err := postgresrehearsal.ExecuteSQLPlan(execution, plan.Request, hooks)
	report = finishPostgresReplay(report, plan, result, err, execution.Err())
	if report.Status == "passed" && checks != nil && checks.AfterSmoke != nil {
		checks.AfterSmoke(execution, hooks.Runtime)
	}
	if trafficPlan != nil {
		report.Traffic, report.TrafficCoverage = trafficPlan.Evidence(measurements)
		var budget api.PostgresMigrationTrafficBudget
		if report.TrafficCoverage != nil {
			budget = postgresrehearsal.EvaluateTrafficCoverage(report.TrafficCoverage, trafficPlan.BudgetLimits())
		} else {
			budget = postgresrehearsal.EvaluateTrafficBudget(*report.Traffic, trafficPlan.BudgetLimits())
		}
		report.TrafficBudget = &budget
		if report.Status == "passed" {
			file := ""
			if report.Traffic != nil {
				file = report.Traffic.Path
			}
			applyPostgresReplayTrafficBudget(&report, budget, file)
		}
	}
	return report
}

func executeLocalReplayCandidate(ctx context.Context, conn *pgx.Conn, index int, trafficPlan *postgresrehearsal.TrafficPlan,
	measurements map[int]api.PostgresMigrationTraffic, hooks postgresrehearsal.SQLExecutionHooks, apply func(context.Context) error,
) error {
	if trafficPlan == nil {
		return apply(ctx)
	}
	return trafficPlan.MeasureCandidate(ctx, conn, index, measurements, func(setup context.Context, measure func(observer, read, write *pgx.Conn)) error {
		return hooks.Migration(setup, func(observer *pgx.Conn, _ string) error {
			return hooks.Runtime(setup, func(read *pgx.Conn, _ string) error {
				return hooks.Runtime(setup, func(write *pgx.Conn, _ string) error {
					measure(observer, read, write)
					return nil
				})
			})
		})
	}, apply)
}

func applyPostgresReplayTrafficBudget(report *postgresMigrationReplayReport, budget api.PostgresMigrationTrafficBudget, fallbackPath string) {
	report.Code = budget.Code
	if budget.Status == "passed" {
		return
	}
	report.Status, report.Phase, report.NextAction = budget.Status, "traffic_budget", budget.NextAction
	file := budget.Path
	if file == "" {
		file = fallbackPath
	}
	if file != "" {
		report.File, report.Revision = file, "head"
	}
}

func finishPostgresReplay(report postgresMigrationReplayReport, plan postgresrehearsal.NamedPRPlan, result postgresrehearsal.SQLExecution, err, stop error) postgresMigrationReplayReport {
	report.BaseSmoke, report.HeadSmoke = result.BaseSmoke, result.HeadSmoke
	if result.Phase != "" {
		report.Phase = result.Phase
	}
	switch {
	case errors.Is(stop, context.Canceled):
		report.Status, report.Code, report.NextAction = "interrupted", "replay_interrupted", "Run replay again when ready."
	case errors.Is(stop, context.DeadlineExceeded):
		report.Status, report.Code, report.NextAction = "failed", "replay_timed_out", "Review the current phase for slow SQL before rerunning replay."
	case errors.Is(err, postgresrehearsal.ErrStagedColumnCatalog):
		report.Status, report.Code = "blocked", "column_widening_catalog_mismatch"
		report.NextAction = "Review the target table, primary key, shadow column name, and column dependencies against the committed schema."
	case errors.Is(err, postgresrehearsal.ErrStagedColumnTransaction):
		report.Status, report.Code = "blocked", "column_widening_transaction_open"
		report.NextAction = "Finish the open migration transaction before rehearsing independently committed backfill batches."
	case errors.Is(err, postgresrehearsal.ErrStagedBackfillFixture):
		report.Status, report.Code = "blocked", "column_widening_fixture_rows_required"
		report.NextAction = "Add a synthetic row with a non-null source value to the committed base fixture."
	case errors.Is(err, postgresrehearsal.ErrStagedBackfillParity):
		report.Status, report.Code = "blocked", "column_widening_backfill_incomplete"
		report.NextAction = "Review the fixture size and the parity check. Rehearsal allows up to 16 backfill batches."
	case errors.Is(err, errSuggestionIndexTable):
		report.Status, report.Code = "blocked", "concurrent_index_table_unsupported"
		report.NextAction = "Review the target table manually. This fix preview supports ordinary non-partitioned tables."
	case err != nil:
		report.Status, report.Code, report.SQLState = "failed", postgresrehearsal.SQLFailureCode(err), postgresrehearsal.SQLState(err)
		report.NextAction = "Review the SQL in this phase, commit the fix, then rerun replay."
		if report.Code == "rehearsal_unavailable" {
			report.Status, report.NextAction = "blocked", "Check that the local Docker database is reachable, then rerun replay."
			return report
		}
		if report.Code == "migration_transaction_open" {
			report.NextAction = "Finish the migration transaction with COMMIT or ROLLBACK, commit the fix, then rerun replay."
		}
	default:
		if phase, code, smoke := result.SmokeFailure(); smoke != nil {
			report.Status, report.Phase, report.Code, report.SQLState = "failed", phase, code, smoke.SQLState
			if phase == postgresrehearsal.PhaseBaseSmoke {
				report.NextAction = "Keep the deployed release compatible with the migrated schema, then rerun replay."
			} else {
				report.NextAction = "Review the candidate smoke check and migrated schema, then rerun replay."
			}
		} else {
			report.Status, report.Phase, report.Code = "passed", "complete", "replay_passed"
			report.NextAction = "Use the hosted rehearsal to verify the pull request before merging."
		}
	}
	switch report.Phase {
	case postgresrehearsal.PhaseBaseMigrations:
		if result.Index >= 0 {
			report.File, report.Revision = path.Join(report.Root, "migrations", plan.BaseFiles[result.Index]), "base"
		}
	case postgresrehearsal.PhaseFixtures:
		report.File, report.Revision = path.Join(report.Root, postgresrehearsal.PRFixturePath), "base"
	case postgresrehearsal.PhaseCandidateMigrations:
		if result.Index >= 0 {
			report.File, report.Revision = path.Join(report.Root, "migrations", plan.HeadFiles[result.Index]), "head"
		}
	case postgresrehearsal.PhaseBaseSmoke:
		report.File, report.Revision = path.Join(report.Root, postgresrehearsal.PRSmokePath), "base"
	case postgresrehearsal.PhaseCandidateSmoke:
		report.File, report.Revision = path.Join(report.Root, postgresrehearsal.PRSmokePath), "head"
	}
	return report
}

func renderPostgresMigrationReplay(report postgresMigrationReplayReport) int {
	if jsonOutput {
		if exit := jsonOut(json.NewEncoder(osStdout).Encode(report)); exit != 0 {
			return exit
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "PostgreSQL %d migration replay: %s (%s)\nPhase: %s\n", report.Major, report.Status, report.Code, report.Phase)
		if report.BaseSHA != "" {
			_, _ = fmt.Fprintf(osStdout, "Base: %s\nCandidate: %s\n", report.BaseSHA, report.HeadSHA)
		}
		if report.File != "" {
			_, _ = fmt.Fprintf(osStdout, "File: %q (%s)\n", report.File, report.Revision)
		}
		if report.SQLState != "" {
			_, _ = fmt.Fprintf(osStdout, "SQLSTATE: %s\n", report.SQLState)
		}
		printManagedMigrationRunChecks(api.PostgresMigrationRehearsal{BaseSmoke: report.BaseSmoke, HeadSmoke: report.HeadSmoke})
		if report.Traffic != nil {
			printPostgresMigrationTraffic(report.Traffic)
		}
		printPostgresMigrationTrafficCoverage(osStdout, report.TrafficCoverage)
		printPostgresMigrationTrafficWorkloads(osStdout, report.TrafficWorkloads)
		if report.TrafficBudget != nil {
			printPostgresMigrationTrafficBudget(report.TrafficBudget)
		}
		if report.TrafficBudget == nil || report.TrafficBudget.NextAction != report.NextAction {
			_, _ = fmt.Fprintln(osStdout, report.NextAction)
		}
		if report.Cleanup != nil && report.Phase != "cleanup" {
			_, _ = fmt.Fprintln(osStdout, report.Cleanup.NextAction)
		}
	}
	switch report.Status {
	case "passed", "skipped":
		return 0
	case "interrupted":
		return 130
	default:
		return 1
	}
}
