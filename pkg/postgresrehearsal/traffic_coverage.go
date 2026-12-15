package postgresrehearsal

import (
	"context"
	"path"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
)

type TrafficPlan struct {
	TrafficWorkload
	// Migration and Path are retained for legacy queued plans. For all_flagged,
	// Migration stays -1 so an older worker cannot produce a passing sample.
	Migration    int             `json:"migration"`
	Path         string          `json:"path"`
	Targets      []trafficTarget `json:"targets,omitempty"`
	AnalysisCode string          `json:"analysis_code,omitempty"`
}

type trafficTarget struct {
	Migration int    `json:"migration"`
	Path      string `json:"path"`
	SkipCode  string `json:"skip_code,omitempty"`
}

func PlanTraffic(workload *TrafficWorkload, names []string, root string, risks []api.PostgresMigrationLockRisk, truncated bool) *TrafficPlan {
	if workload == nil || len(workload.Workloads) != 0 {
		return nil
	}
	plan := &TrafficPlan{TrafficWorkload: *workload, Migration: -1}
	strict := workload.Coverage == api.PostgresMigrationTrafficAllFlagged
	flags := make(map[string]string, len(risks))
	for _, risk := range risks {
		switch risk.Code {
		case api.PostgresMigrationIndexBuildBlocksWrites, api.PostgresMigrationColumnTypeMayRewrite, api.PostgresMigrationLockAnalysisUnavailable:
			flags[risk.Path] = risk.Code
		}
	}
	first := trafficTarget{Migration: -1}
	probes := 0
	for index, name := range names {
		file := path.Join(root, "migrations", name)
		if !api.ValidPostgresMigrationLockRiskPath(file) {
			continue
		}
		target := trafficTarget{Migration: index, Path: file}
		if first.Migration < 0 {
			first = target
		}
		switch flags[file] {
		case api.PostgresMigrationLockAnalysisUnavailable:
			if strict {
				target.SkipCode = api.PostgresMigrationTrafficAnalysisUnavailable
				plan.AnalysisCode = target.SkipCode
				plan.Targets = append(plan.Targets, target)
			}
		case api.PostgresMigrationIndexBuildBlocksWrites, api.PostgresMigrationColumnTypeMayRewrite:
			if !strict {
				plan.Migration, plan.Path = index, file
				return plan
			}
			if probes == api.MaxPostgresMigrationTrafficProbes {
				target.SkipCode = api.PostgresMigrationTrafficProbeLimitReached
			} else {
				probes++
			}
			plan.Targets = append(plan.Targets, target)
		}
	}
	if !strict {
		plan.Migration, plan.Path = first.Migration, first.Path
		return plan
	}
	if truncated {
		plan.AnalysisCode = api.PostgresMigrationTrafficAnalysisTruncated
	}
	if len(plan.Targets) == 0 && first.Migration >= 0 {
		plan.Targets = append(plan.Targets, first)
	}
	return plan
}

// PlanFileTraffic measures one explicit candidate regardless of its lock
// advisories. It is used for local before-and-after verification only.
func PlanFileTraffic(workload *TrafficWorkload, names []string, root, file string) *TrafficPlan {
	if workload == nil || !api.ValidPostgresMigrationLockRiskPath(file) {
		return nil
	}
	for index, name := range names {
		if path.Join(root, "migrations", name) == file {
			plan := &TrafficPlan{TrafficWorkload: *workload, Migration: index, Path: file}
			plan.Coverage = ""
			return plan
		}
	}
	return nil
}

// ExecuteCandidate applies every migration exactly once and measures only
// scheduled files. Each observation belongs to that migration's own baseline.
func (p *TrafficPlan) ExecuteCandidate(ctx context.Context, conn *pgx.Conn, index int, sql string, evidence map[int]api.PostgresMigrationTraffic,
	open func(context.Context, func(observer, read, write *pgx.Conn)) error,
) error {
	return p.MeasureCandidate(ctx, conn, index, evidence, open, func(ctx context.Context) error {
		return ExecuteSQL(ctx, conn, sql)
	})
}

// MeasureCandidate measures an operation that uses the migration connection,
// including rehearsal-only backfills made up of separately committed batches.
func (p *TrafficPlan) MeasureCandidate(ctx context.Context, conn *pgx.Conn, index int, evidence map[int]api.PostgresMigrationTraffic,
	open func(context.Context, func(observer, read, write *pgx.Conn)) error, apply func(context.Context) error,
) error {
	file := ""
	if p.Coverage == api.PostgresMigrationTrafficAllFlagged {
		for _, target := range p.Targets {
			if target.Migration == index && target.SkipCode == "" {
				file = target.Path
				break
			}
		}
	} else if p.Migration == index {
		file = p.Path
	}
	if file == "" {
		return apply(ctx)
	}
	result, err := p.measureMigration(ctx, conn, file, apply, open)
	evidence[index] = result
	return err
}

func unmeasuredTraffic(file, code string) api.PostgresMigrationTraffic {
	return api.PostgresMigrationTraffic{Outcome: api.PostgresMigrationTrafficNotMeasured, Code: code,
		Path: file, LockBudgetMS: api.PostgresMigrationTrafficLockBudgetMS}
}

func (p *TrafficPlan) CoveragePlan() *api.PostgresMigrationTrafficCoverage {
	if p == nil || p.Coverage != api.PostgresMigrationTrafficAllFlagged {
		return nil
	}
	report := &api.PostgresMigrationTrafficCoverage{Mode: p.Coverage, ProbeLimit: api.MaxPostgresMigrationTrafficProbes,
		AnalysisCode: p.AnalysisCode, Files: make([]api.PostgresMigrationTrafficFile, 0, len(p.Targets))}
	for _, target := range p.Targets {
		file := api.PostgresMigrationTrafficFile{Path: target.Path, Status: "scheduled", Code: "traffic_probe_scheduled"}
		if target.SkipCode != "" {
			file.Status, file.Code = "unmeasured", target.SkipCode
		}
		report.Files = append(report.Files, file)
	}
	return report
}

// Evidence supplies the legacy single-file record or the per-file record.
func (p *TrafficPlan) Evidence(measurements map[int]api.PostgresMigrationTraffic) (*api.PostgresMigrationTraffic, *api.PostgresMigrationTrafficCoverage) {
	coverage := p.CoveragePlan()
	if coverage == nil {
		if result, ok := measurements[p.Migration]; ok {
			return &result, nil
		}
		code := "rehearsal_did_not_reach_migration"
		if p.Path == "" {
			code = "no_eligible_migration_path"
		}
		result := unmeasuredTraffic(p.Path, code)
		return &result, nil
	}
	for index, target := range p.Targets {
		if target.SkipCode != "" {
			continue
		}
		file := &coverage.Files[index]
		if result, ok := measurements[target.Migration]; ok {
			file.Traffic = &result
		} else {
			file.Status, file.Code = "unmeasured", "rehearsal_did_not_reach_migration"
		}
	}
	return nil, coverage
}

// EvaluateTrafficCoverage decorates each file and derives one gate decision.
// Continue through all files so incomplete evidence cannot hide a violation.
func EvaluateTrafficCoverage(coverage *api.PostgresMigrationTrafficCoverage, limits *TrafficBudgetLimits) api.PostgresMigrationTrafficBudget {
	var failed api.PostgresMigrationTrafficBudget
	incomplete := coverage.AnalysisCode
	for i := range coverage.Files {
		file := &coverage.Files[i]
		code := file.Code
		if traffic := file.Traffic; traffic != nil && traffic.Path == file.Path {
			budget := EvaluateTrafficBudget(*traffic, limits)
			file.Budget, file.Status, file.Code = &budget, budget.Status, budget.Code
			if budget.Status == "failed" && failed.Code == "" {
				failed = budget
			}
			code = budget.Code
			if budget.Status == "passed" || budget.Status == "failed" {
				continue
			}
			if traffic.Outcome == api.PostgresMigrationTrafficNotMeasured && traffic.Code != "" {
				file.Code = traffic.Code
			}
		}
		file.Status = "unmeasured"
		if incomplete == "" {
			incomplete = api.PostgresMigrationTrafficSamplesMissing
			if code != "" {
				incomplete = code
			}
		}
	}
	if failed.Code != "" {
		return failed
	}
	if incomplete != "" || len(coverage.Files) == 0 {
		budget := api.DescribePostgresMigrationTrafficBudget(incomplete)
		if budget.Status == "insufficient_evidence" {
			return budget
		}
		return api.DescribePostgresMigrationTrafficBudget(api.PostgresMigrationTrafficSamplesMissing)
	}
	return api.DescribePostgresMigrationTrafficBudget(api.PostgresMigrationTrafficBudgetPassed)
}

func (p *TrafficPlan) BudgetLimits() *TrafficBudgetLimits {
	if p.Budget == nil {
		return &TrafficBudgetLimits{}
	}
	return p.Budget
}
