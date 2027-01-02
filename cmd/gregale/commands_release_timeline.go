package main

// ADR-20261022120744: the release page and its timeline.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// cmdDeploymentTimeline prints one release's phase and what happened to it.
func cmdDeploymentTimeline(args []string) int {
	fs := newFlagSet("deployment timeline", flag.ContinueOnError)
	app := fs.String("app", "", "app slug, to resolve vN revisions (defaults to linked project app)")
	incident := fs.String("routing-incident", "", "show delivery impact for this routing incident")
	previewRecovery := fs.Bool("preview-recovery", false, "preview confirmed delivery misses for the restored routing incident")
	recoveryStatus := fs.Bool("recovery-status", false, "show approved items for this routing incident")
	retryableOnly := fs.Bool("retryable-only", false, "show only routing failures with a retry path")
	after := fs.String("after", "", "continue the recovery preview or status using its next cursor")
	approveRecovery := fs.String("approve-recovery", "", "approve the exact selection returned by the routing incident recovery preview")
	recheckReceipt := fs.String("recheck-receipt", "", "recheck the evidence for one event ID in the routing incident")
	watchReceipt := fs.String("watch-receipt", "", "watch an unresolved receipt in the routing incident")
	eventSource := fs.String("source", "", "source of the receipt to recheck or watch")
	expectedAcceptedAt := fs.String("expected-accepted-at", "", "acceptance timestamp of the receipt to recheck or watch")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	recheck := *recheckReceipt != ""
	watch := *watchReceipt != ""
	receiptAction := recheck || watch
	invalidReceipt := receiptAction != (*eventSource != "") || (!receiptAction && *expectedAcceptedAt != "") || (watch && *expectedAcceptedAt == "")
	invalidAction := (recheck && watch) || (*previewRecovery && *approveRecovery != "") || (receiptAction && (*previewRecovery || *approveRecovery != ""))
	invalidStatus := (*retryableOnly && !*recoveryStatus) || (*recoveryStatus && (*previewRecovery || *approveRecovery != "" || receiptAction))
	if fs.NArg() != 1 || invalidReceipt || invalidAction || invalidStatus || (*after != "" && !*previewRecovery && !*recoveryStatus) ||
		(*incident == "" && (*previewRecovery || *recoveryStatus || *approveRecovery != "" || receiptAction)) {
		PrintUsage(os.Stderr, "usage: gregale release timeline <id|vN> [--app <slug>] [--routing-incident <id> [--preview-recovery [--after <cursor>] | --recovery-status [--retryable-only] [--after <cursor>] | --approve-recovery <selection> | --recheck-receipt <event-id> --source <source> [--expected-accepted-at <time>] | --watch-receipt <event-id> --source <source> --expected-accepted-at <time>]]", "deployment")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	id, err := resolveDeploymentArg(ctx, client, *app, fs.Arg(0))
	if err != nil {
		return printErr("Could not resolve the deployment", err)
	}
	if receiptAction {
		guard, err := api.ParseAppEventAcceptanceGuard(*expectedAcceptedAt)
		if err != nil {
			return printErr("Invalid acceptance timestamp", err)
		}
		if watch {
			result, err := client.StartReleaseEventRoutingReceiptWatch(ctx, id, *incident, api.ReleaseEventRoutingReceiptWatchRequest{
				EventSource: *eventSource, EventID: *watchReceipt, ExpectedAcceptedAt: *guard.ExpectedAcceptedAt,
			})
			if err != nil {
				return printErr("Could not start the receipt watch", err)
			}
			if jsonOutput {
				return jsonOut(writeJSON(result))
			}
			_, _ = fmt.Fprintf(osStdout, "%s/%s · %s · watch %s\n", result.Receipt.EventSource, result.Receipt.EventID, strings.ReplaceAll(result.Status, "_", " "), result.ID)
			return 0
		}
		evidence, err := client.RecheckReleaseEventRoutingReceipt(ctx, id, *incident, api.ReleaseEventRoutingReceiptQuery{
			EventSource: *eventSource, EventID: *recheckReceipt, ExpectedAcceptedAt: guard.ExpectedAcceptedAt,
		})
		if err != nil {
			return printErr("Could not recheck routing receipt evidence", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(evidence))
		}
		_, _ = fmt.Fprintln(osStdout, routingReceiptEvidenceLine(evidence))
		if evidence.Recovery != nil {
			_, _ = fmt.Fprintln(osStdout, "Selection "+evidence.Recovery.Selection)
		}
		return 0
	}
	if *previewRecovery {
		preview, err := client.PreviewReleaseEventRoutingRecoveryPage(ctx, id, *incident, *after)
		if err != nil {
			return printErr("Could not preview routing incident recovery", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(preview))
		}
		_, _ = fmt.Fprintln(osStdout, strings.Join(releaseRoutingRecoveryPageLines(preview), "\n"))
		return 0
	}
	if *approveRecovery != "" {
		job, err := client.ApplyReleaseEventRoutingRecovery(ctx, id, *incident, *approveRecovery)
		if err != nil {
			return printErr("Could not approve routing incident recovery", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(job))
		}
		_, _ = fmt.Fprintln(osStdout, "Approved routing incident backfill", job.ID)
		return 0
	}
	if *recoveryStatus {
		status, err := client.GetReleaseEventRoutingRecoveryStatus(ctx, id, *incident, api.ReleaseEventRoutingRecoveryStatusOptions{
			After: *after, RetryableOnly: *retryableOnly,
		})
		if err != nil {
			return printErr("Could not read routing incident recovery status", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(status))
		}
		_, _ = fmt.Fprintln(osStdout, strings.Join(releaseRoutingRecoveryStatusLines(status, *retryableOnly), "\n"))
		return 0
	}
	if *incident != "" {
		impact, err := client.GetReleaseEventRoutingImpact(ctx, id, *incident)
		if err != nil {
			return printErr("Could not read delivery impact", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(impact))
		}
		_, _ = fmt.Fprintln(osStdout, strings.Join(releaseRoutingImpactLines(impact, client.BaseURL()), "\n"))
		return 0
	}
	timeline, err := client.GetReleaseTimeline(ctx, id)
	if err != nil {
		return printErr("Could not read the release's history", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(timeline))
	}
	lines := releaseTimelineLines(timeline)
	lines = append(lines, "", "Page: "+dashboardBaseURL(client.BaseURL())+"/dashboard/releases/"+timeline.DeploymentID)
	_, _ = fmt.Fprint(osStdout, strings.Join(lines, "\n")+"\n")
	return 0
}

func releaseRoutingRecoveryStatusLines(status api.ReleaseEventRoutingRecoveryStatus, retryableOnly bool) []string {
	lines := []string{"Routing incident " + status.IncidentID + " · recovery status"}
	if len(status.Items) == 0 {
		if retryableOnly {
			lines = append(lines, "No retryable routing failures on this page.")
		} else {
			lines = append(lines, "No retained approved items on this page.")
		}
	}
	for _, item := range status.Items {
		progress := "Routing " + strings.ReplaceAll(item.RoutingState, "_", " ")
		switch item.Status {
		case api.ReleaseEventRoutingRecoveryRoutingRetryable:
			progress = "Routing failed · retry available"
		case api.ReleaseEventRoutingRecoveryHandlerPending, api.ReleaseEventRoutingRecoveryHandlerTerminal:
			progress = "Handler " + strings.ReplaceAll(item.Execution.State, "_", " ")
		case api.ReleaseEventRoutingRecoveryUnknown:
			progress = "Handler outcome unavailable"
		}
		if item.RoutingReason != "" {
			progress += " · " + item.RoutingReason
		}
		if !item.ReceiptAvailable {
			progress += " · receipt unavailable"
		}
		if item.DeferredRetry != nil {
			switch item.DeferredRetry.State {
			case "waiting":
				progress += " · Waiting for backfill capacity"
			case "queued":
				progress += " · Deferred retry queued"
			case "stopped":
				progress += " · Deferred retry stopped · " + strings.ReplaceAll(item.DeferredRetry.Reason, "_", " ")
			}
		}
		lines = append(lines, fmt.Sprintf("%s/%s · %s · %s · %s",
			item.EventSource, item.EventID, item.AcceptedAt.Format(time.RFC3339Nano), progress, item.ItemURL))
	}
	if status.NextCursor != "" {
		lines = append(lines, "", "More approved items remain. Continue with --after "+status.NextCursor)
	}
	return lines
}

func releaseRoutingRecoveryPageLines(preview api.ReleaseEventRoutingRecoveryPreview) []string {
	at := func(t time.Time) string { return releaseEventTime(t.Format(time.RFC3339Nano)) }
	lines := []string{fmt.Sprintf("Tested subscriber %s · deployment %s", preview.SubscriberApp, preview.SubscriberDeployment)}
	if !preview.WindowStart.IsZero() && !preview.WindowEnd.IsZero() {
		lines = append(lines, fmt.Sprintf("Incident window %s to %s", at(preview.WindowStart), at(preview.WindowEnd)))
		if preview.ScannedFrom != nil && preview.ScannedThrough != nil {
			lines = append(lines, fmt.Sprintf("Page scanned %s to %s", at(*preview.ScannedFrom), at(*preview.ScannedThrough)))
		}
		lines = append(lines, fmt.Sprintf("Publisher receipts on this page · %d examined · %d unverified", preview.ExaminedCount, preview.UnverifiedCount))
	} else if preview.Partial {
		lines = append(lines, "Receipt coverage is partial.")
	}
	for _, reason := range preview.CoverageReasons {
		lines = append(lines, "Coverage gap · "+strings.ReplaceAll(reason, "_", " "))
	}
	if len(preview.Groups) == 0 {
		lines = append(lines, "No confirmed misses are eligible on this page.")
	}
	for _, group := range preview.Groups {
		lines = append(lines, "", fmt.Sprintf("Subscription %s · %s/%s", group.Target.SubscriptionID, group.Target.Source, group.Target.Type))
		for _, receipt := range group.Receipts {
			line := fmt.Sprintf("  %s/%s · %s", receipt.EventSource, receipt.EventID, at(receipt.AcceptedAt))
			if receipt.RoutingFailureCode != "" {
				line += " · original routing failure " + receipt.RoutingFailureCode
				if receipt.RoutingFailedAt != nil {
					line += " · " + at(*receipt.RoutingFailedAt)
				}
			}
			lines = append(lines, line)
		}
		lines = append(lines, "Selection "+group.Selection)
	}
	for _, review := range preview.UnverifiedReceipts {
		lines = append(lines, routingReceiptEvidenceLine(review))
	}
	if preview.NextCursor != "" {
		lines = append(lines, "", "More receipts remain. Continue with --after "+preview.NextCursor)
	}
	return lines
}

func routingReceiptEvidenceLine(evidence api.ReleaseEventRoutingReceiptEvidence) string {
	receipt := evidence.Receipt
	line := fmt.Sprintf("%s/%s · %s", receipt.EventSource, receipt.EventID, strings.ReplaceAll(evidence.Status, "_", " "))
	if evidence.Reason != "" {
		line += " · " + strings.ReplaceAll(evidence.Reason, "_", " ")
	}
	line += " · checked " + releaseEventTime(evidence.ObservedAt.Format(time.RFC3339Nano))
	return line + " · " + receipt.ReceiptURL
}

// releaseTimelineLines renders a timeline for a terminal: the release, its
// gates and approvals, then one line per event, oldest first.
func releaseTimelineLines(t api.ReleaseTimeline) []string {
	name := func(revision int, id string) string {
		if revision > 0 {
			return fmt.Sprintf("v%d", revision)
		}
		return id
	}
	lines := []string{fmt.Sprintf("%s of %s · %s · %s", name(t.Revision, t.DeploymentID), t.App, strings.ReplaceAll(t.Phase, "_", " "), t.Summary)}
	var facts []string
	if t.StableDeploymentID != "" {
		facts = append(facts, "replaces "+name(t.StableRevision, t.StableDeploymentID))
	}
	if t.ReplacedByDeploymentID != "" {
		facts = append(facts, "replaced by "+name(t.ReplacedByRevision, t.ReplacedByDeploymentID))
	}
	if t.DeployedBy != "" {
		facts = append(facts, "deployed by "+t.DeployedBy)
	}
	if t.CommitSHA != "" {
		facts = append(facts, "commit "+shortCommit(t.CommitSHA))
	}
	if t.WatchUntil != "" {
		facts = append(facts, "watched until "+releaseEventTime(t.WatchUntil))
	}
	if len(facts) > 0 {
		lines = append(lines, strings.Join(facts, " · "))
	}
	if t.Phase == api.ReleasePhaseRolledBack {
		lines = append(lines, fmt.Sprintf("Which change broke it: gregale release cause %s --app %s", name(t.Revision, t.DeploymentID), t.App))
	}
	if a := t.Approval; a != nil {
		lines = append(lines, fmt.Sprintf("Approvals: %s, %d of %d", strings.ReplaceAll(a.State, "_", " "), a.Approvals, a.RequiredApprovals))
	}
	lines = append(lines, releaseEvidenceLines(t)...)
	lines = append(lines, releaseEventLossWatchLines(t.EventLossWatch)...)
	lines = append(lines, releaseEventExecutionWatchLines(t.EventExecutionWatch)...)
	lines = append(lines, releaseEventRecoveryLines(t.DeploymentID, t.EventRecovery)...)
	lines = append(lines, releaseEventHandlerCheckLines(t.EventHandlerCheck)...)
	for _, g := range t.Gates {
		result := "passed: "
		switch {
		case g.NotJudged:
			// The summary reads "not judged: <what it waited for>".
			result = ""
		case !g.Passed:
			result = "failed: "
		}
		lines = append(lines, fmt.Sprintf("Gate %s %s%s", g.Name, result, g.Summary))
	}
	lines = append(lines, "")
	for _, e := range t.Events {
		line := fmt.Sprintf("%s  %-18s %s", releaseEventTime(e.At), e.Kind, e.Summary)
		if e.RoutingIncidentID != "" {
			line += " · incident " + e.RoutingIncidentID
		}
		if e.Repeats > 0 {
			line += fmt.Sprintf(" (%d times)", e.Repeats+1)
		}
		if e.Actor != "" {
			line += " · " + e.Actor
		}
		lines = append(lines, line)
		if e.Decision != nil && e.Decision.Rule == api.RolloutRuleAbortEventLossTimeout && e.Decision.EventLossPromotion != nil {
			for _, example := range e.Decision.EventLossPromotion.History.Examples {
				lines = append(lines, "  Event receipt "+example.ReceiptURL)
			}
		}
	}
	if t.Truncated {
		lines = append(lines, "(older history is not shown)")
	}
	return lines
}

func releaseEvidenceLines(t api.ReleaseTimeline) []string {
	e := t.Evidence
	if e == nil {
		return nil
	}
	var lines []string
	if t.Approval == nil && e.ApprovalState != "" {
		lines = append(lines, "Approval: "+strings.ReplaceAll(e.ApprovalState, "_", " "))
	}
	if stage := e.Staging; stage != nil {
		line := "Staged response: " + stage.Status + " on " + stage.Path
		if stage.HTTPStatus != 0 {
			line += fmt.Sprintf(" (HTTP %d)", stage.HTTPStatus)
		}
		lines = append(lines, line)
		if stage.BrowserStatus != "" {
			lines = append(lines, "Browser check: "+stage.BrowserStatus)
		}
		if check := stage.GitHubCheck; check != nil {
			line := fmt.Sprintf("GitHub Actions job: %s · %s · %s", check.Status, check.Workflow, check.Job)
			if check.DeploymentID != "" {
				line += " · deployment " + check.DeploymentID
			}
			if check.RunURL != "" {
				line += " · " + check.RunURL
			}
			lines = append(lines, line)
		}
		if policy := stage.CheckPolicy; policy != nil {
			lines = append(lines, fmt.Sprintf("Deployment checks · %s · revision %d", strings.ReplaceAll(policy.Status, "_", " "), policy.Revision))
			if policy.Status == api.DeploymentCheckPolicyChanged {
				lines = append(lines, fmt.Sprintf("  Current policy revision %d", policy.CurrentRevision))
			}
			for _, check := range policy.Checks {
				line := fmt.Sprintf("  %s · %s · %s", check.Job, check.Status, check.Workflow)
				if check.RunURL != "" {
					line += " · " + check.RunURL
				}
				lines = append(lines, line)
			}
		}
		if stage.FirstFailure != "" {
			lines = append(lines, "First failure: "+stage.FirstFailure)
		}
	}
	if automation := e.Automation; automation != nil {
		lines = append(lines, "Automatic promotion · "+releaseAutomationText(*automation))
	}
	comparison := e.ComparisonRepair
	if comparison != nil {
		lines = append(lines, "Comparison repair · "+comparison.ComparisonID+" · "+comparison.Message)
	}
	if check := e.GitHubProductionCheck; check != nil {
		line := "GitHub production verification · " + strings.ReplaceAll(check.Status, "_", " ")
		if comparison == nil {
			line += " · " + check.Message
		}
		lines = append(lines, line)
		if check.URL != "" {
			lines = append(lines, "  "+check.URL)
		}
		if delivery := check.WorkflowDelivery; delivery != nil {
			lines = append(lines, "GitHub Actions event · "+strings.ReplaceAll(delivery.Status, "_", " ")+" · "+delivery.EventID)
			if smoke := delivery.Smoke; smoke != nil {
				lines = append(lines, "Production smoke · "+strings.ReplaceAll(smoke.Status, "_", " "))
				for _, attempt := range smoke.Attempts {
					lines = append(lines, fmt.Sprintf("  Attempt %d · %s · %s", attempt.RunAttempt, attempt.Status, attempt.JobURL))
				}
			}
		}
	}
	if traffic := e.CurrentTraffic; traffic != nil {
		var targets []string
		for _, d := range traffic.Deployments {
			targets = append(targets, fmt.Sprintf("%s (%d%%)", d.DeploymentID, d.TrafficPercent))
		}
		if len(targets) == 0 {
			targets = append(targets, "no deployment receiving traffic")
		}
		lines = append(lines, "Current production traffic: "+strings.Join(targets, ", ")+" · observed "+traffic.ObservedAt.UTC().Format(time.RFC3339))
	} else {
		lines = append(lines, "Current production traffic: unavailable")
	}
	if p := e.Promotion; p != nil {
		lines = append(lines, "Accepted promotion attempt: "+p.AttemptID)
		if v := p.Verification; v != nil {
			for _, entry := range []struct {
				label string
				proof *api.PromotionServingVerification
			}{{"Candidate", v.Production}, {"Predecessor", v.Predecessor}} {
				if proof := entry.proof; proof != nil {
					line := fmt.Sprintf("%s production check: %s", entry.label, proof.Status)
					if proof.HTTPStatus > 0 {
						line += fmt.Sprintf(" · HTTP %d", proof.HTTPStatus)
					}
					if proof.ObservedDeploymentID != "" {
						line += " from " + proof.ObservedDeploymentID
					}
					if proof.Status != api.PromotionServingPending {
						line += " · checked " + proof.CheckedAt.UTC().Format(time.RFC3339)
					}
					if api.ValidPromotionServingRequestID(proof.RequestID) {
						line += " · request " + proof.RequestID
					}
					lines = append(lines, line)
				}
			}
			if proof := v.Production; proof != nil && proof.Status == api.PromotionServingFailed &&
				proof.MatchesExpectedDeployment(t.DeploymentID) && proof.MatchesExpectedDeployment(proof.ObservedDeploymentID) &&
				api.ValidPromotionServingRequestID(proof.RequestID) && api.ValidAppSlug(t.App) && api.ValidDeploymentAttemptID(p.AttemptID) {
				lines = append(lines, fmt.Sprintf("Diagnose request:\n  gregale release diagnose --app %s --from-promotion %s", t.App, p.AttemptID))
			}
		}
	}
	if action := e.NextAction; action != nil {
		lines = append(lines, "Next: "+action.Message)
		if action.URL != "" {
			lines = append(lines, "  "+action.URL)
		}
		if action.Kind == api.ReleaseActionFollowComparisonRepair && comparison != nil && !comparison.SavedPreview && api.ValidAppSlug(t.App) &&
			api.ValidProductionReplayComparisonID(comparison.ComparisonID) {
			lines = append(lines, "  "+comparisonProductionCommand(t.App, comparison.ComparisonID))
		}
		if action.Kind == api.ReleaseActionReviewRollback && api.ValidAppSlug(t.App) && api.ValidDeploymentResponseCheckID(action.TargetDeploymentID) && api.ValidDeploymentResponseCheckID(action.ExpectedCurrentDeploymentID) {
			if comparison != nil && !comparison.SavedPreview && api.ValidProductionReplayComparisonID(comparison.ComparisonID) {
				lines = append(lines, fmt.Sprintf("  gregale release rollback --app %s --from-comparison %s", t.App, comparison.ComparisonID))
			} else if p := e.Promotion; p != nil && api.ValidDeploymentAttemptID(p.AttemptID) && p.RollbackVerificationPath(t.DeploymentID) != "" {
				lines = append(lines, fmt.Sprintf("  gregale release rollback --app %s --from-promotion %s", t.App, p.AttemptID))
			} else {
				lines = append(lines, fmt.Sprintf("  gregale release rollback %s --to %s --expected-current %s", t.App, action.TargetDeploymentID, action.ExpectedCurrentDeploymentID))
			}
		}
		if api.ValidAppSlug(t.App) && e.Promotion != nil && api.ValidDeploymentAttemptID(e.Promotion.AttemptID) &&
			(action.Kind == api.ReleaseActionResumeVerification || action.Kind == api.ReleaseActionVerifyPredecessor) {
			line := "  gregale release traffic verify --app " + t.App + " --attempt " + e.Promotion.AttemptID
			if action.Kind == api.ReleaseActionVerifyPredecessor {
				line += " --predecessor"
			}
			lines = append(lines, line)
		}
	}
	return lines
}

func releaseEventTime(rfc3339 string) string {
	at, err := time.Parse(time.RFC3339, rfc3339)
	if err != nil {
		return rfc3339
	}
	return at.UTC().Format("2006-01-02 15:04:05")
}

func releaseRoutingImpactLines(r api.ReleaseEventRoutingImpact, baseURL string) []string {
	lines := []string{
		"Routing incident " + r.IncidentID,
		fmt.Sprintf("Incident window %s to %s", r.WindowStart.Format(time.RFC3339), r.WindowEnd.Format(time.RFC3339)),
		"Receipt coverage " + r.Coverage,
		fmt.Sprintf("%d receipts examined, %d matched, %d missed subscriber, %d extra subscriber, %d unverified",
			r.ExaminedCount, r.MatchedCount, r.MissedSubscriberCount, r.ExtraSubscriberCount, r.UnverifiedCount),
	}
	if r.ScannedFrom != nil && r.ScannedThrough != nil {
		lines = append(lines, fmt.Sprintf("Scanned %s to %s", r.ScannedFrom.Format(time.RFC3339), r.ScannedThrough.Format(time.RFC3339)))
	}
	for _, reason := range r.CoverageReasons {
		lines = append(lines, strings.ReplaceAll(reason, "_", " "))
	}
	for _, finding := range r.Findings {
		receipt := finding.Receipt
		label := terminalSafeLine(receipt.EventSource+"/"+receipt.EventID, 520)
		link := strings.TrimRight(baseURL, "/") + receipt.ReceiptURL
		lines = append(lines, strings.ReplaceAll(finding.Kind, "_", " ")+" · "+label+" · "+terminalSafeLine(link, 2048))
	}
	return lines
}
