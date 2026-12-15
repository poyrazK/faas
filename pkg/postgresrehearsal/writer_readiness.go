package postgresrehearsal

import (
	"path"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const WriterGatePassed = "writer_cases_passed"

// WriterRehearsalID identifies the separate managed attempt reserved for the
// primary rehearsal. The primary run is already bound to the app and pair.
func WriterRehearsalID(primary string) string {
	id, err := uuid.Parse(primary)
	if err != nil || id == uuid.Nil {
		return ""
	}
	return uuid.NewSHA1(id, []byte("staged-writer-rehearsal")).String()
}

// RequireWriterCompatibility applies an opt-in requirement after smoke and
// any requested traffic gate. One writer attempt can attest to one file.
func (r PullRequestReadinessResult) RequireWriterCompatibility(file string) PullRequestReadinessResult {
	if !r.Readiness.Passed {
		return r
	}
	r.Readiness = assessWriterCompatibility(r.PostgresMigrationPullRequest, file)
	if r.Readiness.Code == "writer_cases_failed" {
		// Rebuild arguments from the verified identity. Do not echo commands
		// supplied by the API response when presenting a required failure.
		evidence := *r.WriterCompatibility
		evidence.Cases = slices.Clone(evidence.Cases)
		r.WriterCompatibility = &evidence
		AttachHostedWriterVerifyArgs(&r.PostgresMigrationPullRequest)
	}
	return r
}

func assessWriterCompatibility(result api.PostgresMigrationPullRequest, file string) PullRequestReadiness {
	invalid := PullRequestReadiness{Status: "insufficient_evidence", Code: "writer_rehearsal_evidence_invalid"}
	evidence := result.WriterCompatibility
	if evidence == nil {
		return PullRequestReadiness{Status: "insufficient_evidence", Code: "writer_rehearsal_unavailable"}
	}
	if !api.ValidPostgresWriterMigrationPath(file) || evidence.Path != file {
		return PullRequestReadiness{Status: "blocked", Code: "writer_migration_mismatch"}
	}
	root := result.AppRoot
	if root == "" || root != path.Clean(root) || path.IsAbs(root) || root == ".." || strings.HasPrefix(root, "../") ||
		path.Dir(file) != path.Join(root, "migrations") || evidence.FixturePath != path.Join(root, StagedWriterFixturePath(file)) {
		return invalid
	}
	if result.Run == nil || !ValidRunID(result.Run.RunID) ||
		evidence.RunID != "" && evidence.RunID != WriterRehearsalID(result.Run.RunID) {
		return invalid
	}
	switch evidence.Status {
	case "not_configured":
		if evidence.Code == "writer_cases_not_configured" {
			return PullRequestReadiness{Status: "blocked", Code: evidence.Code}
		}
	case "pending":
		if evidence.Code == "writer_rehearsal_pending" ||
			evidence.RunID != "" && (evidence.Code == "writer_rehearsal_queued" || evidence.Code == "writer_rehearsal_running") {
			return PullRequestReadiness{Status: "pending", Code: evidence.Code}
		}
	case "blocked":
		switch evidence.Code {
		case "writer_fixture_limit_exceeded", "writer_staged_change_unsupported", "invalid_writer_case_config", "writer_staged_plan_too_large":
			return PullRequestReadiness{Status: "blocked", Code: evidence.Code}
		}
	case "incomplete":
		switch evidence.Code {
		case "writer_rehearsal_expired":
			return PullRequestReadiness{Status: "expired", Code: evidence.Code}
		case "writer_rehearsal_unavailable", "writer_postgres_major_changed", "writer_staged_sql_failed",
			"writer_staged_catalog_unsupported", "writer_backfill_fixture_required", "writer_backfill_incomplete", "writer_cases_incomplete":
			return PullRequestReadiness{Status: "insufficient_evidence", Code: evidence.Code}
		}
	case "passed", "failed":
		if evidence.RunID == "" || evidence.PostgresMajor < 15 || evidence.PostgresMajor > 18 ||
			evidence.PostgresMajor != result.Run.TestedPostgresMajor {
			return invalid
		}
		if evidence.Status == "failed" && evidence.Code == "writer_staged_smoke_failed" && len(evidence.Cases) == 0 {
			return PullRequestReadiness{Status: "failed", Code: evidence.Code}
		}
		passed, failed, ok := writerCaseCounts(evidence.Cases)
		if ok && evidence.Status == "passed" && evidence.Code == WriterGatePassed && passed == len(evidence.Cases) {
			return PullRequestReadiness{Passed: true, Status: "passed", Code: WriterGatePassed}
		}
		if ok && evidence.Status == "failed" && evidence.Code == "writer_cases_failed" && failed > 0 {
			return PullRequestReadiness{Status: "failed", Code: evidence.Code}
		}
	}
	return invalid
}

func writerCaseCounts(cases []api.PostgresMigrationWriterCase) (passed, failed int, ok bool) {
	if len(cases) == 0 || len(cases) > api.MaxPostgresMigrationWriterCases {
		return 0, 0, false
	}
	names := make(map[string]bool, len(cases))
	for _, item := range cases {
		if !api.ValidPostgresMigrationWorkloadName(item.Name) || names[item.Name] || item.Code == "" || item.RowsAffected < 0 {
			return 0, 0, false
		}
		names[item.Name] = true
		switch item.Status {
		case "passed":
			if item.Code != "writer_case_passed" || item.RowsAffected == 0 || item.Check != "" || item.SQLState != "" {
				return 0, 0, false
			}
			passed++
		case "failed":
			if item.Check != "write" && item.Check != "parity" && item.Check != "legacy_read" {
				return 0, 0, false
			}
			failed++
		case "unavailable", "not_run":
		default:
			return 0, 0, false
		}
	}
	return passed, failed, true
}
