package postgresrehearsal

import (
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// PullRequestReadinessResult preserves the live service status alongside the
// pass decision for the exact base and head requested by the caller.
type PullRequestReadinessResult struct {
	api.PostgresMigrationPullRequest
	Readiness PullRequestReadiness `json:"readiness"`
}

type PullRequestReadiness struct {
	Passed bool   `json:"passed"`
	Status string `json:"status"`
	Code   string `json:"code"`
}

func ValidExpectedPair(baseSHA, headSHA string) bool {
	zero := strings.Repeat("0", 40)
	return commitSHA.MatchString(baseSHA) && commitSHA.MatchString(headSHA) && baseSHA != zero && headSHA != zero
}

// AssessPullRequest uses a live projection whose app, PR and nested run
// identity were verified by the caller. The service only includes retained
// evidence for the current pair. The temporary database's expiry is separate
// from evidence retention.
func AssessPullRequest(result api.PostgresMigrationPullRequest, baseSHA, headSHA string) PullRequestReadinessResult {
	if !result.Matches(result.App, result.PR, baseSHA, headSHA) {
		result.WriterCompatibility = nil
	}
	if len(result.TrafficWorkloads) != 0 && !result.Matches(result.App, result.PR, baseSHA, headSHA) {
		result.TrafficWorkloads = slices.Clone(result.TrafficWorkloads)
		for i := range result.TrafficWorkloads {
			result.TrafficWorkloads[i].ReplayArgs = nil
		}
	}
	return PullRequestReadinessResult{
		PostgresMigrationPullRequest: result,
		Readiness:                    assessPullRequest(result, baseSHA, headSHA),
	}
}

// RequireTrafficBudget adds the traffic requirement after the exact-pair
// smoke gate. This also fails closed when reading an older server.
func (r PullRequestReadinessResult) RequireTrafficBudget() PullRequestReadinessResult {
	if !r.Readiness.Passed {
		return r
	}
	budget := r.TrafficBudget
	missing := false
	if setup := r.TrafficSetup; setup != nil {
		if len(setup.Workloads) != 0 {
			missing = len(r.TrafficWorkloads) == 0 || budget != nil && budget.Status == "passed" &&
				!HasNamedTrafficEvidence(setup, r.TrafficWorkloads)
		} else {
			missing = setup.Coverage == api.PostgresMigrationTrafficAllFlagged && r.TrafficCoverage == nil
		}
	}
	if budget == nil || missing {
		missing := api.DescribePostgresMigrationTrafficBudget(api.PostgresMigrationTrafficBudgetUnavailable)
		budget, r.TrafficBudget = &missing, &missing
	}
	decision := api.DescribePostgresMigrationTrafficBudget(budget.Code)
	if decision.Status != budget.Status || decision.Status == "" || decision.Status == "pending" {
		decision = api.DescribePostgresMigrationTrafficBudget(api.PostgresMigrationTrafficBudgetUnavailable)
		r.TrafficBudget = &decision
	}
	r.Readiness = PullRequestReadiness{Passed: decision.Status == "passed", Status: decision.Status, Code: decision.Code}
	return r
}

func assessPullRequest(result api.PostgresMigrationPullRequest, baseSHA, headSHA string) PullRequestReadiness {
	if !ValidExpectedPair(baseSHA, headSHA) {
		return PullRequestReadiness{Status: "unverified", Code: "invalid_commit_pair"}
	}
	if ValidExpectedPair(result.BaseSHA, result.HeadSHA) && (result.BaseSHA != baseSHA || result.HeadSHA != headSHA) {
		return PullRequestReadiness{Status: "stale", Code: "commit_pair_changed"}
	}
	// Older servers can label a live, matching pair stale while their
	// rehearsal worker still has evidence for the preceding pair.
	if result.Status == "stale" && result.Code == "commit_pair_changed" && result.BaseSHA == baseSHA && result.HeadSHA == headSHA {
		return PullRequestReadiness{Status: "pending", Code: result.Code}
	}
	switch result.Status {
	case "passed":
		if result.BaseSHA != baseSHA || result.HeadSHA != headSHA {
			return PullRequestReadiness{Status: "unverified", Code: "rehearsal_pair_unverified"}
		}
		run := result.Run
		if run == nil {
			return PullRequestReadiness{Status: "unverified", Code: "rehearsal_evidence_missing"}
		}
		if !ValidRunID(run.RunID) || run.BaseSHA != baseSHA || run.HeadSHA != headSHA ||
			run.Status != "passed" || run.Step != "complete" || run.BaseSmoke == nil || run.BaseSmoke.Status != "passed" ||
			run.HeadSmoke == nil || run.HeadSmoke.Status != "passed" {
			return PullRequestReadiness{Status: "unverified", Code: "rehearsal_evidence_invalid"}
		}
		return PullRequestReadiness{Passed: true, Status: "passed", Code: "rehearsal_passed"}
	case "checking", "waiting", "queued", "running":
		code := result.Code
		if code == "" {
			code = "rehearsal_pending"
		}
		return PullRequestReadiness{Status: "pending", Code: code}
	case "blocked", "failed", "stale", "expired", "inactive", "skipped", "unverified":
		code := result.Code
		if code == "" {
			code = "rehearsal_" + result.Status
		}
		return PullRequestReadiness{Status: result.Status, Code: code}
	default:
		return PullRequestReadiness{Status: "unverified", Code: "rehearsal_status_unknown"}
	}
}
