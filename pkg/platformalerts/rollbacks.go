package platformalerts

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Failed alert rollbacks (ADR-602 amendment 2026-12-24). A rule with action
// rollback told its owner that it fired, never that the release stayed in
// place: the reason was only in the receipt and in meterd's log.

type rollbackFailedDetail struct {
	Code         string    `json:"code"`
	Reason       string    `json:"reason"`
	Blocked      bool      `json:"blocked,omitempty"`
	DeploymentID string    `json:"deployment_id,omitempty"`
	FiredAt      time.Time `json:"fired_at"`
}

// DetectFailedRollbacks queues a rollback_failed notice for every rollback an
// alert asked for that failed, or has been blocked for
// api.AlertRollbackBlockedNoticeAfter.
func (w *Worker) DetectFailedRollbacks(ctx context.Context) error {
	store, ok := w.Store.(state.UnfinishedAlertRollbackStore)
	if !ok {
		return nil
	}
	now := w.now()
	rows, err := store.ListUnfinishedAlertRollbacks(ctx, now.Add(-api.AlertRollbackNoticeLookback))
	if err != nil {
		return fmt.Errorf("list unfinished alert rollbacks: %w", err)
	}
	for _, r := range rows {
		if !rollbackNeedsNotice(r, now) {
			continue
		}
		detail, _ := json.Marshal(rollbackFailedDetail{Code: r.Code, Reason: r.Reason, Blocked: r.Status == "blocked",
			DeploymentID: r.CandidateDeploymentID, FiredAt: r.FiredAt})
		w.queue(ctx, state.PlatformAlertNotice{AccountID: r.AccountID, AppID: r.AppID, Kind: state.PlatformAlertRollbackFailed, SubjectID: r.ID, Detail: detail})
	}
	return nil
}

// rollbackNeedsNotice leaves out the outcomes where not rolling back is right:
// the release already changed, its own requests were healthy, the alert fired
// after the rule's window, there was no release to undo, or the release it
// would undo was already rolled back (the post-release watch usually acts on
// 5xx first, and the alert's window still holds the bad release's errors).
func rollbackNeedsNotice(r api.AlertRollback, now time.Time) bool {
	if r.AppID == "" || r.Status == "blocked" && now.Sub(r.FiredAt) < api.AlertRollbackBlockedNoticeAfter {
		return false
	}
	switch r.Code {
	case "alert_rollback_deployment_changed", "alert_rollback_deployment_healthy", "alert_rollback_window_expired",
		"alert_rollback_chain_prevented":
		return false
	case "alert_rollback_target_unavailable":
		return r.CandidateDeploymentID != ""
	}
	return true
}

// rollbackFailure says in plain words why a rollback did not happen.
func rollbackFailure(code string) string {
	switch code {
	case "alert_rollback_target_ambiguous":
		return "More than one release could be the one to undo, so Gregale did not guess."
	case "alert_rollback_target_unavailable", "alert_rollback_lineage_missing":
		return "The release it replaced is no longer available to roll back to."
	case "alert_rollback_evidence_expired", "alert_rollback_evidence_insufficient", "alert_rollback_evidence_missing", "alert_rollback_evidence_stale":
		return fmt.Sprintf("There was not enough recent evidence from the release itself to show it caused the problem (request alerts need at least %d requests).", api.AlertRollbackEvidenceMinRequests)
	case "alert_rollback_metric_unsupported", "alert_rollback_rule_invalid":
		return "The alert rule was changed or its metric cannot trigger this rollback."
	case "account_deploy_blocked":
		return "The account cannot deploy right now, for example because of an unpaid bill."
	case "plan_traffic_split_not_allowed":
		return "The account's plan no longer includes traffic splitting."
	}
	return "Gregale could not complete it safely."
}

func rollbackFailedMessage(b *strings.Builder, n state.PlatformAlertNotice, app state.App) string {
	var d rollbackFailedDetail
	_ = json.Unmarshal(n.Detail, &d)
	outcome := "did not happen"
	if d.Blocked {
		outcome = "is still blocked"
	}
	fmt.Fprintf(b, "An alert rule on %s asked for an automatic rollback at %s, but it %s. The release is still live.\n\n",
		app.Slug, d.FiredAt.UTC().Format("2006-01-02 15:04 MST"), outcome)
	fmt.Fprintf(b, "Alert:  %s\nReason: %s", d.Reason, rollbackFailure(d.Code))
	if d.Code != "" {
		fmt.Fprintf(b, " (%s)", d.Code)
	}
	b.WriteString("\n")
	if d.DeploymentID != "" {
		fmt.Fprintf(b, "Release: %s\n", d.DeploymentID)
	}
	fmt.Fprintf(b, "\nSee the details, then roll back yourself if you need to:\n  gregale alert actions --app %s --fire %s\n  gregale rollback %s\n", app.Slug, n.SubjectID, app.Slug)
	return fmt.Sprintf("Gregale: automatic rollback of %s %s", app.Slug, outcome)
}
