package api

// PostgresMigrationTrafficBudget is the decision for the synthetic read and
// write on the verified commit pair.
type PostgresMigrationTrafficBudget struct {
	Status     string `json:"status"`
	Code       string `json:"code"`
	NextAction string `json:"next_action"`
	Path       string `json:"path,omitempty"`
	Workload   string `json:"workload,omitempty"`
	Operation  string `json:"operation,omitempty"`
	LimitMS    *int64 `json:"limit_ms,omitempty"`
	ObservedMS *int64 `json:"observed_ms,omitempty"`
}

const (
	PostgresMigrationTrafficBudgetPassed      = "traffic_budget_passed"
	PostgresMigrationTrafficBudgetPending     = "traffic_budget_pending"
	PostgresMigrationTrafficBudgetUnavailable = "traffic_budget_unavailable"
	PostgresMigrationTrafficWorkloadRequired  = "traffic_workload_required"
	PostgresMigrationTrafficNoMigrations      = "traffic_budget_no_migrations"
	PostgresMigrationTrafficSamplesMissing    = "traffic_samples_missing"
	PostgresMigrationTrafficSamplesIncomplete = "traffic_samples_incomplete"
	PostgresMigrationTrafficLockTimeout       = "traffic_lock_timeout"
	PostgresMigrationTrafficLatencyExceeded   = "traffic_latency_budget_exceeded"
)

// DescribePostgresMigrationTrafficBudget keeps the status and action the same
// across the API, CLI, MCP, and GitHub. An unknown code returns a zero value.
func DescribePostgresMigrationTrafficBudget(code string) PostgresMigrationTrafficBudget {
	result := PostgresMigrationTrafficBudget{Status: "insufficient_evidence", Code: code}
	switch code {
	case PostgresMigrationTrafficBudgetPassed:
		result.Status, result.NextAction = "passed", "Continue with the verified rehearsal."
	case PostgresMigrationTrafficBudgetPending:
		result.Status, result.NextAction = "pending", "Wait for the current rehearsal to finish."
	case PostgresMigrationTrafficBudgetUnavailable:
		result.NextAction = "Use a current Gregale rehearsal with retained traffic budget evidence for these commits."
	case PostgresMigrationTrafficWorkloadRequired:
		result.NextAction = "Merge a valid traffic workload into the production branch before opening the migration pull request."
	case PostgresMigrationTrafficNoMigrations:
		result.NextAction = "Apply the traffic gate to a pull request that adds a migration."
	case PostgresMigrationTrafficSamplesMissing:
		result.NextAction = "Review traffic measurement and setup for this rehearsal before retrying."
	case PostgresMigrationTrafficSamplesIncomplete:
		result.NextAction = "Check the sample outcomes and rehearse again with both queries completing before and overlapping the migration."
	case PostgresMigrationTrafficAnalysisTruncated:
		result.NextAction = "Split the migration into smaller pull requests so Gregale can analyze every required file."
	case PostgresMigrationTrafficAnalysisUnavailable:
		result.NextAction = "Review the migration files whose lock analysis was unavailable and rehearse again."
	case PostgresMigrationTrafficProbeLimitReached:
		result.NextAction = "Split the migration into pull requests within the probe limit and rehearse again."
	case PostgresMigrationTrafficLockTimeout:
		result.Status, result.NextAction = "failed", "Review the migration's locking behavior and rehearse the revised migration."
	case PostgresMigrationTrafficLatencyExceeded:
		result.Status, result.NextAction = "failed", "Review the sample and migration for the added latency, then rehearse the revised migration."
	default:
		return PostgresMigrationTrafficBudget{}
	}
	return result
}
