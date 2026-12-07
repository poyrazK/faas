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
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale release timeline <id|vN> [--app <slug>]", "deployment")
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
	if a := t.Approval; a != nil {
		lines = append(lines, fmt.Sprintf("Approvals: %s, %d of %d", strings.ReplaceAll(a.State, "_", " "), a.Approvals, a.RequiredApprovals))
	}
	lines = append(lines, releaseEvidenceLines(t)...)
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
		if e.Repeats > 0 {
			line += fmt.Sprintf(" (%d times)", e.Repeats+1)
		}
		if e.Actor != "" {
			line += " · " + e.Actor
		}
		lines = append(lines, line)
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
