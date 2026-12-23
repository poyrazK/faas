package apidserver

import (
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func evaluatePostgresAppRehearsalCheck(out *api.PostgresAppRehearsalCheck, maxAge time.Duration, now func() time.Time, match func() *api.Problem) {
	set := func(status, code, detail, next string) {
		out.Status, out.Code, out.Detail, out.NextAction = status, code, detail, next
	}
	run := out.LatestAttempt
	switch {
	case run == nil:
		set("missing", "rehearsal_evidence_missing", "No rehearsal has been recorded for this app, database and environment.", "plan_rehearsal")
		return
	case !(api.APISandboxRunReport{Status: run.Status}).Terminal():
		set("pending", "rehearsal_evidence_pending", "The newest rehearsal is still in progress.", "wait_for_rehearsal")
		return
	case !run.HTTPCheckPassed():
		action := run.NextAction
		if action == "" {
			action = "inspect_rehearsal_status"
		}
		set("failed", "rehearsal_evidence_failed", "The newest rehearsal did not produce a passing HTTP check.", action)
		return
	case run.Cleanup != "complete":
		set("pending", "rehearsal_evidence_cleanup_pending", "The newest HTTP check passed and its rehearsal is still cleaning up.", "wait_for_cleanup")
		return
	}
	checkAge := func() bool {
		if run.FinishedAt == nil || run.FinishedAt.IsZero() || run.FinishedAt.After(out.EvaluatedAt) {
			out.EvidenceAgeSeconds = nil
			set("unknown", "rehearsal_evidence_time_unverified", "Gregale could not verify when the newest rehearsal finished.", "retry_rehearsal_check")
			return false
		}
		age := out.EvaluatedAt.Sub(*run.FinishedAt)
		seconds := age.Seconds()
		out.EvidenceAgeSeconds = &seconds
		if age <= maxAge {
			return true
		}
		set("stale", "rehearsal_evidence_too_old", "The newest passing rehearsal exceeds the requested maximum age.", "plan_rehearsal")
		return false
	}
	if !checkAge() {
		return
	}
	if run.SourceStatus == "changed" && run.SourceCode != "" {
		set("stale", run.SourceCode, "The rehearsal's reviewed environment, release or configuration has changed.", "plan_rehearsal")
		return
	}
	if out.Scope != api.DefaultEnvScope && run.SourceStatus != "current" {
		set("unknown", "rehearsal_source_review_unavailable", "Gregale could not confirm the rehearsal's current source environment.", "retry_rehearsal_check")
		return
	}
	if problem := match(); problem != nil {
		if problem.Status >= http.StatusInternalServerError {
			set("unknown", "rehearsal_source_review_unavailable", problem.Detail, "retry_rehearsal_check")
		} else {
			set("stale", problem.Code, problem.Detail, "plan_rehearsal")
		}
		return
	}
	out.EvaluatedAt = now().UTC()
	if !checkAge() {
		return
	}
	out.Passed, out.EvidenceRunID = true, run.ID
	set("passed", "rehearsal_evidence_passed", "The newest app rehearsal passed, completed cleanup and matches the current source.", "none")
}
