package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/comparisonadvance"
	"github.com/onebox-faas/faas/pkg/safetext"
)

func runComparisonCanaryAdvance(ctx context.Context, client *api.Client, app, comparison, reason string, step int, yes bool) int {
	timeout := 30 * time.Second
	if approvalWaitEnabled && step >= 0 {
		timeout += api.AgentApprovalTTL
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	appInfo, err := client.GetApp(ctx, app)
	if err != nil {
		return printErr("Read comparison app", err)
	}
	draft, err := client.GetProductionReplayDraft(ctx, app, comparison)
	if err != nil {
		return printErr("Read comparison status", err)
	}
	out, err := comparisonadvance.Observe(draft, app, appInfo.ID, comparison, step)
	if err != nil {
		return printErr("Read comparison advance", err)
	}
	explicitReason := strings.TrimSpace(reason)
	if out != nil {
		if step >= 0 && explicitReason != "" && out.Receipt.Reason != explicitReason {
			return printErr("Read comparison advance", api.ComparisonCanaryAdvanceChanged())
		}
		return printComparisonCanaryAdvance(draft, out)
	}
	reason = explicitReason
	if reason == "" {
		reason = comparisonadvance.DefaultReason
	}
	review, err := comparisonadvance.Select(draft, app, appInfo.ID, comparison, reason, step)
	if err != nil {
		return printErr("Review comparison advance", err)
	}
	if step < 0 {
		if jsonOutput {
			return jsonOut(writeJSON(review))
		}
		printComparisonCanaryAdvanceReview(osStdout, review)
		_, _ = fmt.Fprintf(osStdout, "Apply with gregale rollouts recover %s --action advance --from-comparison %s --expected-step %d",
			safetext.ShellSingleQuote(app), comparison, review.Guard.Step)
		if explicitReason != "" {
			_, _ = fmt.Fprintf(osStdout, " --reason %s", safetext.ShellSingleQuote(explicitReason))
		}
		_, _ = fmt.Fprintln(osStdout)
		return 0
	}
	printComparisonCanaryAdvanceReview(osStderr, review)
	if !yes && confirmYesNo("Advance this comparison canary by one stage?", "--yes", "the reviewed comparison canary advance") != 0 {
		return 1
	}
	out, err = comparisonadvance.Apply(ctx, client, app, appInfo.ID, review)
	if err != nil {
		if ctx.Err() == context.Canceled {
			return 130
		}
		return printErr("Advance comparison canary", err)
	}
	return printComparisonCanaryAdvance(api.ProductionReplayDraft{}, out)
}

func printComparisonCanaryAdvanceReview(w io.Writer, review comparisonadvance.Review) {
	g := review.Guard
	_, _ = fmt.Fprintf(w, "Comparison %s canary %s · step %d · %d%% → %d%%\n", g.ComparisonID, review.DeploymentID, g.Step, g.TrafficPercent, g.NextTrafficPercent)
	_, _ = fmt.Fprintf(w, "  Predecessor %s · %d%% → %d%%\n", g.PredecessorDeploymentID, 100-g.TrafficPercent, 100-g.NextTrafficPercent)
	if comparisonadvance.ChecksPassed(review.Check, review.Path, review.DeploymentID, g.PredecessorDeploymentID) {
		_, _ = fmt.Fprintf(w, "  GET %s returned HTTP %d from the canary and HTTP %d from its predecessor\n", review.Path,
			review.Check.Candidate.HTTPStatus, review.Check.Predecessor.HTTPStatus)
	}
	printComparisonCanaryHealth(w, review.Health)
}

func printComparisonCanaryAdvance(draft api.ProductionReplayDraft, out *comparisonadvance.Observation) int {
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	r := out.Receipt
	_, _ = fmt.Fprintf(osStdout, "Comparison %s advanced %s from %d%% to %d%% · audit %s\n",
		r.ComparisonID, r.DeploymentID, r.TrafficPercent, r.NextTrafficPercent, r.AuditID)
	if out.CurrentTraffic != nil {
		for _, serving := range out.CurrentTraffic.Deployments {
			_, _ = fmt.Fprintf(osStdout, "  Current traffic %s at %d%%\n", serving.DeploymentID, serving.TrafficPercent)
		}
	}
	if p := out.Verification; p != nil {
		_, _ = fmt.Fprintf(osStdout, "  Production GET %s returned HTTP %d from %s\n", p.ProductionVerificationPath(), p.HTTPStatus, p.ObservedDeploymentID)
	}
	if p := draft.Production; p != nil && p.Status == "rolling_out" && p.Rollout != nil && p.Rollout.Step > r.Step {
		_, _ = fmt.Fprintf(osStdout, "  Review step %d with --expected-step %d\n", p.Rollout.Step, p.Rollout.Step)
	}
	return 0
}
