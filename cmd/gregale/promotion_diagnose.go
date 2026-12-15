package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/productionregression"
)

func cmdPromotionDiagnose(args []string) int {
	fs := newFlagSet("release diagnose", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to the linked app)")
	attempt := fs.String("from-promotion", "", "original production promotion attempt ID")
	recheck := fs.String("recheck", "", "replay the recorded GET on the exact deployment with a missing check")
	replayID := fs.String("replay-id", "", "read or retry an isolated replay by UUID")
	baseline := fs.String("compare-with", "", "compare the recheck with this exact last passing release")
	comparisonID := fs.String("comparison-id", "", "read or retry an isolated comparison by UUID")
	fixture := fs.String("fixture-file", "", "JSON fixture file for the isolated runtime")
	if err := fs.Parse(args); err != nil || rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if !api.ValidDeploymentAttemptID(*attempt) {
		return printErr("Invalid production diagnosis", errors.New("pass --from-promotion with the original 32-character promotion attempt ID"))
	}
	slug, err := previewParentFilter(*app)
	if err != nil {
		return printErr("Could not resolve the production app", err)
	}
	if slug == "" {
		return printErr("No linked app", errors.New("run from a linked checkout or pass --app SLUG"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	if *baseline != "" || *comparisonID != "" {
		if *replayID != "" {
			return printErr("Invalid replay comparison", errors.New("use --comparison-id for a two-release comparison"))
		}
		return cmdProductionReplayComparison(ctx, client, slug, *attempt, *baseline, *recheck, *comparisonID, *fixture)
	}
	if *recheck != "" || *replayID != "" || *fixture != "" {
		return cmdProductionReplay(ctx, client, slug, *attempt, *recheck, *replayID, *fixture)
	}
	resolved, err := client.GetApp(ctx, slug)
	if err != nil {
		return printErr("Could not read the production app", err)
	}
	receipt, err := client.GetDeploymentPromotionReceipt(ctx, slug, *attempt)
	if err != nil {
		return printErr("Could not open the promotion failure", err)
	}
	proof, err := receipt.PromotionFailure(resolved.ID, *attempt)
	if err != nil {
		return printErr("Could not open the promotion failure", err)
	}
	evidence, err := client.GetPromotionFailureRequestEvidence(ctx, slug, proof)
	if err != nil {
		return printErr("Could not read the production request evidence", err)
	}
	historyCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	regression := productionregression.Find(historyCtx, client, slug, receipt, proof)
	cancel()
	repairCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	repair, repairErr := previewrepro.FirstFailingRepair(repairCtx, client, resolved, regression)
	cancel()
	rollbackCommand := ""
	replayCommand := ""
	comparisonCommand := ""
	if target := regression.ReplayTarget(); target != "" {
		replayCommand = fmt.Sprintf("gregale release diagnose --app %s --from-promotion %s --recheck %s", slug, *attempt, target)
	}
	if baseline, candidate := regression.ReplayComparisonTargets(); baseline != "" {
		comparisonCommand = fmt.Sprintf("gregale release diagnose --app %s --from-promotion %s --recheck %s --compare-with %s", slug, *attempt, candidate, baseline)
	}
	if target := regression.RollbackTarget(); target != nil && resolved.SupportsProductionServingVerification() &&
		resolved.Manifest.EffectiveExecutionMode() == api.ExecutionModeRequest {
		rollbackCommand = fmt.Sprintf("gregale release rollback --app %s --from-promotion %s --to-last-passing %s", slug, *attempt, target.DeploymentID)
	}
	if jsonOutput {
		out := map[string]any{"app": slug, "promotion_attempt_id": *attempt, "serving_verification": proof, "evidence": evidence, "production_regression": regression}
		if rollbackCommand != "" {
			out["rollback_review_command"] = rollbackCommand
		}
		if replayCommand != "" {
			out["replay_check_command"] = replayCommand
		}
		if comparisonCommand != "" {
			out["replay_comparison_command"] = comparisonCommand
		}
		if repair != nil {
			out["first_failing_repair"] = repair
		}
		if repairErr != nil {
			out["first_failing_repair_error"] = repairErr.Error()
		}
		return jsonOut(writeJSON(out))
	}
	_, _ = fmt.Fprintf(osStdout, "Promotion %s · request %s\n", *attempt, proof.RequestID)
	renderProductionRegression(regression)
	if replayCommand != "" {
		_, _ = fmt.Fprintf(osStdout, "  Recheck this release  %s\n", replayCommand)
	}
	if comparisonCommand != "" {
		_, _ = fmt.Fprintf(osStdout, "  Compare with last passing release  %s\n", comparisonCommand)
	}
	if rollbackCommand != "" {
		_, _ = fmt.Fprintf(osStdout, "  Review rollback  %s\n", rollbackCommand)
	}
	if repair != nil {
		_, _ = fmt.Fprintf(osStdout, "  Repair first failing release %s · %s\n    %s · %s %s · HTTP %d\n    %s\n",
			repair.DeploymentID, repair.CommitSHA, repair.SourceRoot, repair.Method, repair.Path, repair.RecordedHTTPStatus, repair.StartRepairCommand)
	}
	if repairErr != nil {
		_, _ = fmt.Fprintf(osStdout, "  First failing repair unavailable · %v\n", repairErr)
	}
	renderDebugRequestEvidence(osStdout, evidence)
	if len(evidence.Logs) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No correlated runtime logs are available.")
	} else {
		_, _ = fmt.Fprintln(osStdout, "Correlated runtime logs")
		for _, line := range evidence.Logs {
			_, _ = fmt.Fprintf(osStdout, "  %s %s %s\n", startResponseText(line.OccurredAt), startResponseText(line.Level), startResponseText(line.Message))
		}
		if evidence.LogsTruncated {
			_, _ = fmt.Fprintln(osStdout, "Runtime log lines truncated.")
		}
	}
	return 0
}

func renderProductionRegression(regression productionregression.Result) {
	_, _ = fmt.Fprintf(osStdout, "Production regression %s", regression.Outcome)
	if regression.CheckPath != "" {
		_, _ = fmt.Fprintf(osStdout, " · GET %s", regression.CheckPath)
	}
	_, _ = fmt.Fprintln(osStdout)
	if passing := regression.LastPassing; passing != nil {
		_, _ = fmt.Fprintf(osStdout, "  Last passing release %s · HTTP %d\n", passing.DeploymentID, passing.HTTPStatus)
	}
	if failing := regression.FirstFailing; failing != nil {
		_, _ = fmt.Fprintf(osStdout, "  First failing release %s · HTTP %d\n", failing.DeploymentID, failing.HTTPStatus)
		_, _ = fmt.Fprintf(osStdout, "  Release diff  %s\n", regression.ReleaseDiff.Command)
		return
	}
	failing := regression.EarliestObservedFailure
	_, _ = fmt.Fprintf(osStdout, "  Earliest observed failure %s · HTTP %d\n", failing.DeploymentID, failing.HTTPStatus)
	if gap := regression.Gap; gap != nil {
		_, _ = fmt.Fprintf(osStdout, "  Evidence gap %s", gap.Reason)
		if gap.DeploymentID != "" {
			_, _ = fmt.Fprintf(osStdout, " · release %s", gap.DeploymentID)
		}
		_, _ = fmt.Fprintln(osStdout)
	}
}
