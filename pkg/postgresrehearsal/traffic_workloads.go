package postgresrehearsal

import "github.com/onebox-faas/faas/pkg/api"

type NamedTrafficPlan struct {
	Name string       `json:"name"`
	Plan *TrafficPlan `json:"plan"`
}

func PlanNamedTraffic(workload *TrafficWorkload, names []string, root string, risks []api.PostgresMigrationLockRisk, truncated bool) []NamedTrafficPlan {
	if workload == nil {
		return nil
	}
	var plans []NamedTrafficPlan
	for _, item := range workload.Workloads {
		input := TrafficWorkload{ReadSQL: item.ReadSQL, WriteSQL: item.WriteSQL, Budget: item.Budget, Coverage: workload.Coverage}
		plans = append(plans, NamedTrafficPlan{Name: item.Name, Plan: PlanTraffic(&input, names, root, risks, truncated)})
	}
	return plans
}

// TrafficEvidence retains the base limits and observations without retaining SQL.
type TrafficEvidence struct {
	*api.PostgresMigrationTraffic
	Budget   *TrafficBudgetLimits                  `json:"budget,omitempty"`
	Coverage *api.PostgresMigrationTrafficCoverage `json:"coverage,omitempty"`
}

func (p *TrafficPlan) RetainEvidence(measurements map[int]api.PostgresMigrationTraffic) TrafficEvidence {
	traffic, coverage := p.Evidence(measurements)
	return TrafficEvidence{PostgresMigrationTraffic: traffic, Budget: p.BudgetLimits(), Coverage: coverage}
}

func (e TrafficEvidence) Evaluate() *api.PostgresMigrationTrafficBudget {
	switch {
	case e.Coverage != nil && e.Coverage.Mode == api.PostgresMigrationTrafficAllFlagged:
		budget := EvaluateTrafficCoverage(e.Coverage, e.Budget)
		return &budget
	case e.Coverage == nil && e.PostgresMigrationTraffic != nil:
		budget := EvaluateTrafficBudget(*e.PostgresMigrationTraffic, e.Budget)
		return &budget
	default:
		return nil
	}
}

func TrafficWorkloadResult(name string, traffic *api.PostgresMigrationTraffic, coverage *api.PostgresMigrationTrafficCoverage,
	budget *api.PostgresMigrationTrafficBudget,
) api.PostgresMigrationTrafficWorkload {
	result := api.PostgresMigrationTrafficWorkload{
		Name: name, Status: "unmeasured", Traffic: traffic, TrafficCoverage: coverage, Budget: budget,
	}
	if traffic != nil {
		result.Path = traffic.Path
	}
	if budget != nil && (budget.Status == "passed" || budget.Status == "failed") {
		result.Status = budget.Status
	}
	return result
}

// EvaluateNamedTraffic prioritizes confirmed failures over missing evidence.
func EvaluateNamedTraffic(workloads []api.PostgresMigrationTrafficWorkload) api.PostgresMigrationTrafficBudget {
	var incomplete *api.PostgresMigrationTrafficBudget
	for _, item := range workloads {
		budget := api.DescribePostgresMigrationTrafficBudget(api.PostgresMigrationTrafficSamplesMissing)
		if item.Budget != nil {
			budget = *item.Budget
		}
		budget.Workload = item.Name
		switch budget.Status {
		case "failed":
			return budget
		case "passed":
			continue
		default:
			if incomplete == nil {
				incomplete = &budget
			}
		}
	}
	if incomplete != nil {
		return *incomplete
	}
	if len(workloads) == 0 {
		return api.DescribePostgresMigrationTrafficBudget(api.PostgresMigrationTrafficSamplesMissing)
	}
	return api.DescribePostgresMigrationTrafficBudget(api.PostgresMigrationTrafficBudgetPassed)
}

// HasNamedTrafficEvidence checks the retained case scope against the committed
// configuration before accepting a passing gate.
func HasNamedTrafficEvidence(setup *api.PostgresMigrationTrafficSetup, workloads []api.PostgresMigrationTrafficWorkload) bool {
	if len(setup.Workloads) != len(workloads) {
		return false
	}
	for i, name := range setup.Workloads {
		item := workloads[i]
		if item.Name != name || item.Status != "passed" || item.Budget == nil || item.Budget.Code != api.PostgresMigrationTrafficBudgetPassed {
			return false
		}
		if setup.Coverage == api.PostgresMigrationTrafficAllFlagged && (item.TrafficCoverage == nil ||
			item.TrafficCoverage.AnalysisCode != "" || len(item.TrafficCoverage.Files) == 0) {
			return false
		}
	}
	return true
}
