package main

import (
	"context"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

func verifyStagedColumnChange(ctx context.Context, report postgresMigrationSuggestionReport, plan postgresrehearsal.NamedPRPlan,
	index int, options postgresMigrationSuggestionOptions, writers []postgresrehearsal.StagedWriterCase,
) postgresMigrationSuggestionReport {
	decision := func(status, code, action string) postgresMigrationSuggestionReport {
		report.Status, report.Code, report.NextAction = status, code, action
		return report
	}
	if plan.Traffic == nil && (options.writerCase == "" || options.workload != "") {
		code := api.PostgresMigrationTrafficWorkloadRequired
		return decision("inconclusive", code, api.DescribePostgresMigrationTrafficBudget(code).NextAction)
	}
	risks, truncated := localPostgresMigrationLockRisks(report.Root, plan)
	named := postgresrehearsal.PlanNamedTraffic(plan.Traffic, plan.HeadFiles, report.Root, risks, truncated)
	if options.workload != "" {
		selected := slices.IndexFunc(named, func(item postgresrehearsal.NamedTrafficPlan) bool { return item.Name == options.workload })
		if selected < 0 {
			return decision("blocked", "traffic_workload_not_found", "Choose a named workload from the verified base commit.")
		}
		named = named[selected : selected+1]
	}
	for i := range named {
		named[i].Plan = postgresrehearsal.PlanFileTraffic(&named[i].Plan.TrafficWorkload, plan.HeadFiles, report.Root, report.Path)
	}

	staged := report.StagedPlan
	expandSQL, batchSQL, paritySQL := staged.Stages[0].SQL, staged.Stages[2].SQL, staged.Stages[3].SQL
	expansion, backfill := plan, plan
	expansion.Request.HeadMigrations = slices.Clone(plan.Request.HeadMigrations)
	expansion.Request.HeadMigrations[index] = expandSQL
	backfill.Request.HeadMigrations = slices.Clone(plan.Request.HeadMigrations)
	backfill.Request.HeadMigrations[index] = batchSQL
	if postgresrehearsal.ValidatePlan(expansion.Request) != nil || postgresrehearsal.ValidatePlan(backfill.Request) != nil {
		return decision("blocked", "suggestion_plan_budget_exceeded", "Reduce the rehearsal SQL size and retry verification.")
	}
	input := postgresMigrationReplayReport{Root: report.Root, BaseSHA: report.BaseSHA, HeadSHA: report.HeadSHA, Major: options.major}
	check := func(ctx context.Context, conn *pgx.Conn, candidate int) error {
		if candidate == index {
			return postgresrehearsal.VerifyStagedColumnCatalog(ctx, conn, staged)
		}
		return nil
	}
	expanded := executeLocalPostgresMigrationReplay(ctx, input, expansion, nil, &postgresReplayChecks{Before: check})
	report.Expansion = &expanded
	if expanded.Status != "passed" {
		return assessStagedColumnChange(report, expanded)
	}

	phases := postgresrehearsal.StagedBackfill{Change: staged, Target: index, Count: len(plan.HeadFiles)}
	checks := &postgresReplayChecks{Before: phases.Prepare, Execute: phases.Execute, After: phases.CheckParity}
	if len(writers) != 0 {
		checks.AfterSmoke = func(ctx context.Context, runtime postgresrehearsal.SQLSession) {
			if report.Writers.Status == "not_run" {
				report.Writers.run(ctx, runtime, *staged, paritySQL, writers)
			}
		}
	}
	var filled postgresMigrationReplayReport
	if len(named) != 0 {
		filled = runLocalPostgresTrafficCases(ctx, input, backfill, named, checks)
	} else {
		traffic := postgresrehearsal.PlanFileTraffic(plan.Traffic, plan.HeadFiles, report.Root, report.Path)
		filled = executeLocalPostgresMigrationReplay(ctx, input, backfill, traffic, checks)
	}
	report.Backfill = &filled
	report = assessStagedColumnChange(report, filled)
	if ctx.Err() != nil {
		return decision("interrupted", "suggestion_interrupted", "Run the suggestion again when ready.")
	}
	switch {
	case report.Writers.Status == "failed" && (report.Status == "verified" || report.Status == "inconclusive"):
		return decision("failed", "staged_column_writer_incompatible", report.Writers.NextAction)
	case report.Status == "verified" && report.Writers.Status == "passed":
		return decision("verified", "staged_column_writer_compatibility_verified", report.NextAction)
	case report.Status == "verified" && len(writers) != 0:
		return decision("inconclusive", "staged_column_writer_evidence_incomplete", report.Writers.NextAction)
	default:
		return report
	}
}

func assessStagedColumnChange(report postgresMigrationSuggestionReport, replay postgresMigrationReplayReport) postgresMigrationSuggestionReport {
	report.Status, report.Code, report.NextAction = replay.Status, replay.Code, replay.NextAction
	switch replay.Status {
	case "passed":
		report.Status, report.Code = "verified", "staged_column_expansion_backfill_verified"
		report.NextAction = "Review the application changes before planning the production rollout."
	case "insufficient_evidence":
		report.Status = "inconclusive"
	case "blocked":
		report.Blockers = []postgresrehearsal.MigrationPlanBlocker{{Code: replay.Code, NextAction: replay.NextAction}}
	}
	return report
}
