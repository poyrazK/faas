package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/comparisonabort"
	"github.com/onebox-faas/faas/pkg/comparisonadvance"
	"github.com/onebox-faas/faas/pkg/safetext"
)

func printSavedPreviewRollout(result api.PreviewRouteComparison) {
	p := result.Production
	r := p.SavedRollout
	_, _ = fmt.Fprintf(osStdout, "Balanced rollout %s · %d%% traffic · stage %d · attempt %s\n",
		r.Rollout.Status, r.Rollout.TrafficPercent, r.Rollout.Step, p.Promotion.AttemptID)
	if check := r.Rollout.Check; check != nil {
		for _, observed := range []struct {
			label string
			proof *api.PromotionServingVerification
		}{{"Candidate", check.Candidate}, {"Predecessor", check.Predecessor}, {"Restoration", check.Restoration}} {
			if observed.proof != nil {
				_, _ = fmt.Fprintf(osStdout, "%s · GET %s · HTTP %d · %s\n", observed.label, r.Path,
					observed.proof.HTTPStatus, observed.proof.ObservedDeploymentID)
			}
		}
	}
	if r.Status == api.ReleaseGitHubCheckRollingOut {
		_, _ = fmt.Fprintf(osStdout, "Review the next stage: gregale rollouts recover %s --from-preview-comparison %s --action advance\n",
			safetext.ShellSingleQuote(result.Before.App), safetext.ShellSingleQuote(result.ComparisonURL))
		_, _ = fmt.Fprintf(osStdout, "Review abort: gregale rollouts recover %s --from-preview-comparison %s --action abort\n",
			safetext.ShellSingleQuote(result.Before.App), safetext.ShellSingleQuote(result.ComparisonURL))
	}
}

func runSavedPreviewRolloutControl(ctx context.Context, client *api.Client, app, link, action, reason string, step int, yes, wait bool) int {
	timeout := 30 * time.Second
	if approvalWaitEnabled && step >= 0 {
		timeout += api.AgentApprovalTTL
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	info, err := client.GetApp(ctx, app)
	if err != nil {
		return printErr("Read rollout app", err)
	}
	comparison, err := client.GetPreviewRouteComparison(ctx, link, []string{info.ID})
	if err != nil {
		return printErr("Read saved preview rollout", err)
	}
	source := comparisonabort.SavedPreview(comparison, app, info.ID)
	if source == nil {
		return printErr("Read saved preview rollout", api.ComparisonCanaryAdvanceChanged())
	}
	checkID := comparison.Production.CheckID
	read := comparisonabort.SavedPreviewReader(client, app, info.ID, link, checkID)
	reason = strings.TrimSpace(reason)
	if action == "advance" {
		out, err := comparisonadvance.ObserveRollout(source, info.ID, checkID, step)
		if err != nil {
			return printErr("Read saved advance", err)
		}
		if out != nil && (step >= 0 || source.Rollout.Status != "rolling_out") {
			if reason != "" && out.Receipt.Reason != reason {
				return printErr("Read saved advance", api.ComparisonCanaryAdvanceChanged())
			}
			return printComparisonCanaryAdvance(api.ProductionReplayDraft{}, out)
		}
		if reason == "" {
			reason = comparisonadvance.DefaultReason
		}
		review, err := comparisonadvance.SelectRollout(source, checkID, reason, step)
		if err != nil {
			return printErr("Review preview rollout stage", err)
		}
		if step < 0 {
			if jsonOutput {
				return jsonOut(writeJSON(review))
			}
			printComparisonCanaryAdvanceReview(osStdout, review)
			_, _ = fmt.Fprintf(osStdout, "Apply with gregale rollouts recover %s --from-preview-comparison %s --action advance --expected-step %d\n",
				safetext.ShellSingleQuote(app), safetext.ShellSingleQuote(link), review.Guard.Step)
			return 0
		}
		printComparisonCanaryAdvanceReview(os.Stderr, review)
		if !yes && confirmYesNo("Advance the reviewed rollout by one stage?", "--yes", "the reviewed rollout advance") != 0 {
			return 1
		}
		out, err = comparisonadvance.ApplyRollout(ctx, client, info.ID, review, read)
		if err != nil {
			return printErr("Advance preview rollout", err)
		}
		return printComparisonCanaryAdvance(api.ProductionReplayDraft{}, out)
	}
	out, err := comparisonabort.ObserveRollout(source, info.ID, checkID)
	if err != nil {
		return printErr("Read saved abort", err)
	}
	if out == nil && source.Rollout.Status == "aborted" {
		if jsonOutput {
			return jsonOut(writeJSON(comparison))
		}
		printSavedPreviewRollout(comparison)
		return 0
	}
	if out == nil {
		if reason == "" {
			reason = comparisonabort.DefaultReason
		}
		review, err := comparisonabort.SelectRollout(source, checkID, reason)
		if err != nil {
			return printErr("Review preview rollout abort", err)
		}
		_, _ = fmt.Fprintf(os.Stderr, "Restore deployment %s to 100%% and verify GET %s\n", review.Request.ExpectedPredecessorDeploymentID, review.Path)
		if !yes && confirmYesNo("Abort the reviewed rollout?", "--yes", "the reviewed rollout abort") != 0 {
			return 1
		}
		out, err = comparisonabort.ApplyRollout(ctx, client, app, info.ID, review, read)
		if err != nil {
			return printErr("Abort preview rollout", err)
		}
	}
	if wait && out.VerificationStatus == api.PromotionServingPending {
		poll := time.NewTicker(time.Second)
		defer poll.Stop()
		for out.VerificationStatus == api.PromotionServingPending && ctx.Err() == nil {
			select {
			case <-ctx.Done():
			case <-poll.C:
				view, err := read(ctx)
				if err == nil {
					fresh, err := comparisonabort.ObserveRollout(view, info.ID, checkID)
					if err == nil && fresh != nil && fresh.Receipt.AuditID == out.Receipt.AuditID {
						out = fresh
					}
				}
			}
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	_, _ = fmt.Fprintf(osStdout, "Restored %s to 100%% · route verification %s\n", out.Receipt.PredecessorDeploymentID, out.VerificationStatus)
	return 0
}
