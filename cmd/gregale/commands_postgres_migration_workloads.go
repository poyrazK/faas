package main

import (
	"context"
	"fmt"
	"io"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

func replayNamedPostgresTraffic(ctx context.Context, input postgresMigrationReplayReport, plan postgresrehearsal.NamedPRPlan,
	workload string,
) postgresMigrationReplayReport {
	risks, truncated := localPostgresMigrationLockRisks(input.Root, plan)
	cases := postgresrehearsal.PlanNamedTraffic(plan.Traffic, plan.HeadFiles, input.Root, risks, truncated)
	if workload != "" {
		for _, item := range cases {
			if item.Name == workload {
				return runLocalPostgresTrafficCases(ctx, input, plan, []postgresrehearsal.NamedTrafficPlan{item}, nil)
			}
		}
		input.Status, input.Code, input.NextAction = "blocked", "traffic_workload_not_found",
			"Choose a named workload from the verified base commit's traffic policy."
		return input
	}
	return runLocalPostgresTrafficCases(ctx, input, plan, cases, nil)
}

func runLocalPostgresTrafficCases(ctx context.Context, input postgresMigrationReplayReport, plan postgresrehearsal.NamedPRPlan,
	cases []postgresrehearsal.NamedTrafficPlan, checks *postgresReplayChecks,
) postgresMigrationReplayReport {
	report := input
	results := make([]api.PostgresMigrationTrafficWorkload, 0, len(cases))
	allSmokePassed := true
	for _, item := range cases {
		if !allSmokePassed {
			results = append(results, postgresrehearsal.TrafficWorkloadResult(item.Name, nil, nil, nil))
			continue
		}
		// The replay runner always creates and cleans a fresh database.
		run := executeLocalPostgresMigrationReplay(ctx, input, plan, item.Plan, checks)
		report = run
		results = append(results, postgresrehearsal.TrafficWorkloadResult(item.Name, run.Traffic, run.TrafficCoverage, run.TrafficBudget))
		allSmokePassed = run.Cleanup == nil && (run.Status == "passed" || run.Phase == "traffic_budget")
	}
	budget := postgresrehearsal.EvaluateNamedTraffic(results)
	report.Traffic, report.TrafficCoverage, report.TrafficWorkloads = nil, nil, results
	report.TrafficBudget = &budget
	if allSmokePassed {
		report.Status, report.Phase, report.File, report.Revision = "passed", "complete", "", ""
		applyPostgresReplayTrafficBudget(&report, budget, "")
	}
	return report
}

func printPostgresMigrationTrafficWorkloads(w io.Writer, workloads []api.PostgresMigrationTrafficWorkload) {
	for _, workload := range workloads {
		_, _ = fmt.Fprintf(w, "Traffic workload %q: %s", workload.Name, workload.Status)
		if workload.Budget != nil {
			_, _ = fmt.Fprintf(w, " (%s)", workload.Budget.Code)
		}
		if workload.Path != "" {
			_, _ = fmt.Fprintf(w, " · %q", workload.Path)
		}
		_, _ = fmt.Fprintln(w)
		printPostgresMigrationTrafficCoverage(w, workload.TrafficCoverage)
	}
}
