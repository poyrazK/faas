package main

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

func runActiveProductionRolloutStatus(ctx, signalCtx context.Context, client *api.Client, app api.AppResponse, wait bool, interval time.Duration) int {
	out, err := client.GetActiveProductionRollout(ctx, app.Slug)
	if signalCtx.Err() != nil {
		return 130
	}
	if err != nil {
		return printErr("Read active production rollout", err)
	}
	if out.AppID != app.ID || out.App != app.Slug || out.Scope != api.DefaultEnvScope ||
		!out.InProgress() && out.Status != api.ActiveProductionRolloutIdle {
		return printErr("Read active production rollout", fmt.Errorf("server returned a different app or scope"))
	}
	if out.InProgress() && (out.Comparison == nil || out.Comparison.Rollout == nil || out.PromotionAttemptID == "" ||
		!api.ValidDeploymentResponseCheckID(out.DeploymentID) || !api.ValidProductionReplayComparisonID(out.Comparison.ComparisonID)) {
		return printErr("Read active production rollout", fmt.Errorf("server did not identify the exact comparison rollout"))
	}
	if wait && out.InProgress() {
		out.LastOutcome = nil // the wait follows only the selected attempt
		var progress func(api.ActiveProductionRollout)
		if !jsonOutput {
			progress = printActiveProductionRolloutStatus
		}
		out, err = waitForActiveProductionRollout(ctx, client, out, interval, progress)
		if signalCtx.Err() != nil {
			return 130
		}
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(out)); code != 0 {
			return code
		}
	} else if !wait || out.Status == api.ActiveProductionRolloutIdle {
		printActiveProductionRolloutStatus(out)
	}
	if err != nil {
		return printErr("Rollout wait failed", err)
	}
	return 0
}

type activeRolloutTimelineClient interface {
	GetReleaseTimeline(context.Context, string) (api.ReleaseTimeline, error)
}

// Follow the chosen release and promotion attempt after discovery. A later
// rollout on the app cannot move this wait to its deployment.
func waitForActiveProductionRollout(ctx context.Context, client activeRolloutTimelineClient, out api.ActiveProductionRollout, interval time.Duration, progress func(api.ActiveProductionRollout)) (api.ActiveProductionRollout, error) {
	if progress != nil {
		progress(out)
	}
	for out.InProgress() || savedRolloutRestorationPending(out) {
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return out, ctx.Err()
		case <-timer.C:
		}
		timeline, err := client.GetReleaseTimeline(ctx, out.DeploymentID)
		if err != nil {
			if ctx.Err() == nil && retryableRolloutPoll(err) {
				continue
			}
			return out, err
		}
		e := timeline.Evidence
		if !sameBindingDeployment(timeline.DeploymentID, out.DeploymentID) || timeline.App != out.App || e == nil || e.AppID != out.AppID ||
			e.ComparisonRepair == nil || e.ComparisonRepair.Rollout == nil || e.ComparisonRepair.ComparisonID != out.Comparison.ComparisonID ||
			e.Promotion == nil || e.Promotion.AttemptID != out.PromotionAttemptID {
			return out, fmt.Errorf("server did not return the selected comparison release")
		}
		changed := out.Status != e.ComparisonRepair.Status || out.Comparison.Message != e.ComparisonRepair.Message
		out.Status, out.Comparison, out.CurrentTraffic = e.ComparisonRepair.Status, e.ComparisonRepair, e.CurrentTraffic
		if changed && progress != nil {
			progress(out)
		}
	}
	if out.Status == api.ReleaseGitHubCheckFailed {
		return out, fmt.Errorf("the original production GET failed on the selected release")
	}
	return out, nil
}

func savedRolloutRestorationPending(out api.ActiveProductionRollout) bool {
	c := out.Comparison
	if out.Status != api.ReleaseGitHubCheckAborted || c == nil || !c.SavedPreview || c.Rollout == nil ||
		c.Rollout.Check == nil || c.Rollout.Check.Restoration != nil || out.CurrentTraffic == nil {
		return false
	}
	traffic := out.CurrentTraffic.Deployments
	return len(traffic) == 1 && traffic[0].TrafficPercent == 100 &&
		sameBindingDeployment(traffic[0].DeploymentID, c.Rollout.PredecessorDeploymentID)
}

func printActiveProductionRolloutStatus(out api.ActiveProductionRollout) {
	if out.Status == api.ActiveProductionRolloutIdle {
		_, _ = fmt.Fprintf(osStdout, "No active production comparison rollout for %s.\n", out.App)
	} else {
		_, _ = fmt.Fprintf(osStdout, "Deployment %s · %s\n  Promotion attempt %s\n  %s\n  Release timeline %s\n",
			out.DeploymentID, out.Status, out.PromotionAttemptID, out.Comparison.Message, out.ReleasePath)
		if hold := out.Comparison.Rollout.Health; hold != nil && hold.HoldRule != "" {
			_, _ = fmt.Fprintf(osStdout, "  Hold reason %s\n", hold.HoldRule)
		}
		if link := out.Comparison.PreviewComparisonURL; link != "" {
			_, _ = fmt.Fprintf(osStdout, "  Review rollout controls with gregale preview route compare %s\n", safetext.ShellSingleQuote(link))
		}
	}
	if last := out.LastOutcome; last != nil {
		_, _ = fmt.Fprintf(osStdout, "Last production rollout %s · deployment %s\n", last.Status, last.DeploymentID)
		printProductionRolloutOutcomeEvidence(out.App, *last)
		_, _ = fmt.Fprintf(osStdout, "  Open this attempt with gregale rollouts history %s --attempt %s\n",
			safetext.ShellSingleQuote(out.App), safetext.ShellSingleQuote(last.PromotionAttemptID))
	}
	printCurrentProductionTraffic(out.CurrentTraffic)
}

func printProductionRolloutOutcomeEvidence(app string, outcome api.ProductionRolloutOutcome) {
	if failed := outcome.CandidateFailure; failed != nil {
		_, _ = fmt.Fprintf(osStdout, "  Candidate GET %s returned HTTP %d from %s\n", outcome.Path, failed.HTTPStatus, failed.ObservedDeploymentID)
	}
	if proof := outcome.Verification; proof != nil {
		label := "GET"
		if outcome.Status == api.ReleaseGitHubCheckAborted {
			label = "Restored predecessor GET"
		}
		_, _ = fmt.Fprintf(osStdout, "  %s %s returned HTTP %d from %s\n", label, outcome.Path, proof.HTTPStatus, proof.ObservedDeploymentID)
	} else {
		_, _ = fmt.Fprintf(osStdout, "  Restoration evidence is unavailable for GET %s\n", outcome.Path)
	}
	_, _ = fmt.Fprintf(osStdout, "  Release timeline %s\n", outcome.ReleasePath)
	if outcome.PreviewComparisonURL != "" {
		_, _ = fmt.Fprintf(osStdout, "  Saved preview comparison %s\n", outcome.PreviewComparisonURL)
	}
	if outcome.RollbackAvailable {
		flag, id := "--from-comparison", outcome.ComparisonID
		if outcome.SavedPreview {
			flag, id = "--from-promotion", outcome.PromotionAttemptID
		}
		_, _ = fmt.Fprintf(osStdout, "  Review rollback with gregale release rollback --app %s %s %s\n",
			safetext.ShellSingleQuote(app), flag, safetext.ShellSingleQuote(id))
	}
}

func printCurrentProductionTraffic(traffic *api.ReleaseTrafficSnapshot) {
	if traffic != nil {
		for _, d := range traffic.Deployments {
			_, _ = fmt.Fprintf(osStdout, "  %d%% production traffic to %s\n", d.TrafficPercent, d.DeploymentID)
		}
	}
}
