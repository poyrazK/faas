package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const rollbackStatusUsage = "usage: gregale rollback status <slug> --operation UUID [--wait|--wait-for-recovery] [--timeout 10m] [--poll-interval 2s]"

// rollbackStatusNamesSwitch reports status arguments that name a database
// switch (`<slug> <switch-id>`) rather than a rollback operation
// (`--operation UUID`). One `status` reads both, so `rollback status` and
// the tree's `release rollback status` mean the same (ADR-20261026145832).
func rollbackStatusNamesSwitch(args []string) bool {
	return !rollbackStatusNamesOperation(args) && len(args) >= 2 && !strings.HasPrefix(args[0], "-") && !strings.HasPrefix(args[1], "-")
}

// rollbackStatusNamesOperation reports status arguments that carry
// --operation, which the switch form does not take.
func rollbackStatusNamesOperation(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if name, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "="); strings.HasPrefix(arg, "-") && name == "operation" {
			return true
		}
	}
	return false
}

type rollbackOperationClient interface {
	GetRollbackOperation(context.Context, string, string) (api.RollbackOperation, error)
}

// freshRollbackReceiptStatus names the states a just-created checked rollback
// can report. A target that is still live at zero traffic needs no snapshot
// prime, so the server records it ready at once (CheckedRollbackReuseLive);
// rejecting that receipt printed "Invalid rollback receipt" for a rollback
// the server had durably accepted (ChronoLake finding 23).
func freshRollbackReceiptStatus(status string) bool {
	return status == "preparing" || status == "ready"
}

func rollbackReceiptMatches(got, pin api.RollbackOperation) bool {
	if got.Progressive != pin.Progressive || got.GuardRegressions != pin.GuardRegressions || got.TrafficWindowSeconds != pin.TrafficWindowSeconds ||
		got.Progressive && (len(got.Stages) < len(pin.Stages) || len(got.Stages) > 2 || got.Status == "complete" && !got.PassedRollbackStages()) {
		return false
	}
	for i, stage := range pin.Stages {
		if i >= len(got.Stages) || stage.TrafficPercent != got.Stages[i].TrafficPercent || !stage.StartedAt.Equal(got.Stages[i].StartedAt) {
			return false
		}
		if stage.Routing != nil && (got.Stages[i].Routing == nil || stage.Routing.Generation != got.Stages[i].Routing.Generation) {
			return false
		}
	}
	if pin.Restoration != nil && (got.Restoration == nil || pin.Restoration.Generation != got.Restoration.Generation) {
		return false
	}
	if got.UndoOnLiveTrafficFailure != pin.UndoOnLiveTrafficFailure || got.UndoOnLatencyFailure != pin.UndoOnLatencyFailure || (got.LiveTraffic == nil) != (pin.LiveTraffic == nil) {
		return false
	}
	if g := pin.LiveTraffic; g != nil && (g.MonitorRevision <= 0 || g.VerifyLatency != got.LiveTraffic.VerifyLatency || g.MonitorRevision != got.LiveTraffic.MonitorRevision || g.RouteGeneration != 0 && g.RouteGeneration != got.LiveTraffic.RouteGeneration) {
		return false
	}
	if got.UndoOnHealthFailure != pin.UndoOnHealthFailure || pin.UndoOperationID != "" && got.UndoOperationID != pin.UndoOperationID {
		return false
	}
	if pin.CutoverDeadline != nil && (got.CutoverDeadline == nil || !pin.CutoverDeadline.Equal(*got.CutoverDeadline)) {
		return false
	}
	if pin.PreCutoverHealth != nil && (got.PreCutoverHealth == nil || (got.Status == "routing" || got.Status == "complete") && !got.PassedPreCutover()) {
		return false
	}
	if pin.Verification != nil && (got.Verification == nil || got.Verification.Policy != pin.Verification.Policy || !slices.Equal(got.VerificationPaths, pin.VerificationPaths)) {
		return false
	}
	if pin.Verification != nil && pin.CompletedAt != nil && (got.CompletedAt == nil || !pin.CompletedAt.Equal(*got.CompletedAt) || got.AuditID != pin.AuditID) {
		return false
	}
	return sameBindingDeployment(got.ID, pin.ID) && got.AppID == pin.AppID && got.Scope == pin.Scope && sameBindingDeployment(got.TargetDeploymentID, pin.TargetDeploymentID) && sameBindingDeployment(got.CurrentDeploymentID, pin.CurrentDeploymentID) && got.Service == pin.Service &&
		got.UndoOf == pin.UndoOf && got.PromotionAttemptID == pin.PromotionAttemptID && got.VerificationPath == pin.VerificationPath
}

func rollbackVerificationPending(op api.RollbackOperation) bool {
	return op.PromotionAttemptID != "" && (op.ServingVerification == nil || op.ServingVerification.Status == api.PromotionServingPending)
}

type rollbackWaitOptions struct {
	wait, recovery bool
	interval       time.Duration
}

// A transient read error can delay the next poll, but never resubmit a
// request or extend the deadline shared by the two operations.
func readRollbackOperation(ctx context.Context, client rollbackOperationClient, slug, id string, wait bool, interval time.Duration) (api.RollbackOperation, error) {
	for {
		got, err := client.GetRollbackOperation(ctx, slug, id)
		if err == nil || !wait || !api.TransientReadError(err) || ctx.Err() != nil {
			return got, err
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return got, ctx.Err()
		case <-timer.C:
		}
	}
}

func pollRollbackOperation(ctx context.Context, client rollbackOperationClient, slug string, pin api.RollbackOperation, wait bool, interval time.Duration) (api.RollbackOperation, error) {
	var last api.RollbackOperation
	for {
		got, err := readRollbackOperation(ctx, client, slug, pin.ID, wait, interval)
		if err != nil {
			return last, err
		}
		if !rollbackReceiptMatches(got, pin) {
			return last, fmt.Errorf("server returned a different rollback operation or deployment pair")
		}
		switch got.Status {
		case "preparing", "ready", "blocked", "routing", "complete", "failed":
		default:
			return last, fmt.Errorf("server returned an unknown rollback state")
		}
		// Admission precedes cutover. Pin the audit and route generation as
		// soon as the worker records them, including during an undo.
		if got.CompletedAt != nil && pin.CompletedAt == nil && got.Verification != nil {
			pin.CompletedAt, pin.AuditID = got.CompletedAt, got.AuditID
		}
		if got.LiveTraffic != nil && got.LiveTraffic.RouteGeneration > 0 {
			pin.LiveTraffic = got.LiveTraffic
		}
		if wait && !jsonOutput && got.Progressive {
			before := last.ActiveRollbackStage()
			if stage := got.ActiveRollbackStage(); stage != nil && (before == nil || before.TrafficPercent != stage.TrafficPercent ||
				last.Status != got.Status || before.Routing.Confirmed() != stage.Routing.Confirmed()) {
				if got.Status == "blocked" {
					_, _ = fmt.Fprintf(osStderr, "Rollback %s stopped at %d%%. Waiting to restore the previous deployment (%s).\n", got.ID, stage.TrafficPercent, got.Code)
				} else if stage.Routing != nil && !stage.Routing.Confirmed() {
					_, _ = fmt.Fprintf(osStderr, "Rollback %s at %d%%. Waiting for gateways to install the split.\n", got.ID, stage.TrafficPercent)
				} else if got.GuardRegressions {
					_, _ = fmt.Fprintf(osStderr, "Rollback %s at %d%%. Checking health, route budgets and regressions against the previous deployment.\n", got.ID, stage.TrafficPercent)
				} else {
					_, _ = fmt.Fprintf(osStderr, "Rollback %s at %d%%. Checking health, 5xx and p95 latency.\n", got.ID, stage.TrafficPercent)
				}
			}
			if got.Restoration != nil && got.Restoration.Status == "awaiting_gateways" && last.Restoration == nil {
				_, _ = fmt.Fprintf(osStderr, "Rollback %s stopped. Waiting for gateways to restore the previous deployment.\n", got.ID)
			}
			if got.Status == "complete" && last.Status != "complete" && !got.VerifiedProduction() {
				_, _ = fmt.Fprintf(osStderr, "Rollback %s at 100%%. Checking production verification.\n", got.ID)
			}
		}
		pin.Stages, pin.Restoration = got.Stages, got.Restoration
		last = got
		if got.Status == "failed" {
			if wait && got.Restoration != nil && got.Restoration.Status == "awaiting_gateways" {
				if err := waitRollbackPoll(ctx, interval); err != nil {
					return last, err
				}
				continue
			}
			if len(got.Stages) > 0 {
				stage := got.Stages[len(got.Stages)-1]
				if stage.RestoredAt != nil {
					return last, fmt.Errorf("rollback stopped at %d%% (%s). The previous deployment was restored", stage.TrafficPercent, got.Code)
				}
				if got.Restoration != nil {
					return last, fmt.Errorf("rollback stopped at %d%% (%s). Gateway restoration status is %s", stage.TrafficPercent, got.Code, got.Restoration.Status)
				}
				return last, fmt.Errorf("rollback stopped at %d%% (%s). Check current traffic before retrying", stage.TrafficPercent, got.Code)
			}
			if got.Code == api.CodeRollbackCancelled || got.Code == api.CodeRollbackCutoverExpired {
				return last, fmt.Errorf("rollback stopped before routing (%s). Start a new checked rollback if needed", got.Code)
			}
			if got.PreCutoverHealth != nil && got.AuditID == "" {
				return last, fmt.Errorf("rollback stopped before switching traffic (%s). Run gregale rollback diagnose %s --operation %s", got.Code, slug, got.ID)
			}
			return last, rollbackFailure(got)
		}
		if got.Status == "complete" {
			if got.AuditID == "" || got.CompletedAt == nil {
				return last, fmt.Errorf("rollback completion is missing its committed receipt")
			}
			if pin.Verification != nil {
				run := got.Verification.Current
				want := pin.ID
				if pin.Verification.Current != nil {
					want = pin.Verification.Current.ID
				}
				if run == nil || !sameBindingDeployment(run.ID, want) {
					return last, fmt.Errorf("server returned a different or missing rollback verification attempt")
				}
				trafficPending := run.Status == "passed" && got.LiveTraffic != nil && got.LiveTraffic.Status == "checking"
				if run.Status != "checking" && !trafficPending && !(wait && run.Status == "failed" && got.AutoUndoStatus == "pending") {
					return last, checkedHealthResult(slug, got)
				}
			} else if !wait || !rollbackVerificationPending(got) {
				return last, nil
			}
		}
		if !wait {
			return last, nil
		}
		if err := waitRollbackPoll(ctx, interval); err != nil {
			return last, err
		}
	}
}

func waitRollbackPoll(ctx context.Context, interval time.Duration) error {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
func cmdCheckedRollback(slug, target, current string, request api.RollbackRequest, acknowledgeReleases bool, timeout time.Duration, opts rollbackWaitOptions) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(signalCtx, timeout)
	defer cancel()
	app, err := client.GetApp(ctx, slug)
	if err != nil {
		return checkedRollbackCLIError(signalCtx, "Read app failed", err)
	}
	if request.LastHealthy {
		target, current, err = lastHealthyPair(ctx, client, slug, app.ID, current)
		if err != nil {
			return checkedRollbackCLIError(signalCtx, "Last healthy rollback unavailable", err)
		}
	}
	targetID, err := resolveBindingDeployment(ctx, client, slug, target)
	if err != nil {
		return checkedRollbackCLIError(signalCtx, "Resolve rollback target failed", err)
	}
	currentID, err := resolveBindingDeployment(ctx, client, slug, current)
	if err != nil {
		return checkedRollbackCLIError(signalCtx, "Resolve current deployment failed", err)
	}
	if sameBindingDeployment(targetID, currentID) {
		return printErr("Invalid rollback", fmt.Errorf("target and expected current deployment must differ"))
	}
	request.TargetDeploymentID, request.ExpectedCurrentDeploymentID = &targetID, &currentID
	response, err := sendRollbackOverReleases(slug, request, acknowledgeReleases, func(req api.RollbackRequest) (api.DeploymentResponse, error) {
		return client.CheckedRollback(ctx, slug, req)
	})
	if errors.Is(err, errRollbackDeclined) {
		return 1
	}
	if err != nil {
		return checkedRollbackCLIError(signalCtx, "Rollback request failed", err)
	}
	operation := response.RollbackOperation
	if operation == nil || operation.ID == "" || operation.Scope == "" || operation.Scope != response.Scope || operation.CreatedAt.IsZero() || operation.UpdatedAt.IsZero() || operation.AppID != app.ID || !sameBindingDeployment(response.ID, targetID) || response.AppID != app.ID || !sameBindingDeployment(operation.TargetDeploymentID, targetID) || !sameBindingDeployment(operation.CurrentDeploymentID, currentID) || !freshRollbackReceiptStatus(operation.Status) {
		return printErr("Invalid rollback receipt", fmt.Errorf("server did not confirm durable intent for the exact deployment pair"))
	}
	if _, err := uuid.Parse(operation.ID); err != nil {
		return printErr("Invalid rollback receipt", err)
	}
	if request.Progressive != operation.Progressive {
		return printErr("Invalid rollback receipt", fmt.Errorf("server did not confirm progressive routing for rollback %s. Inspect its status before retrying", operation.ID))
	}
	if request.GuardRegressions != operation.GuardRegressions {
		return printErr("Invalid rollback receipt", fmt.Errorf("server did not confirm the regression guard setting for rollback %s. Inspect its status before retrying", operation.ID))
	}
	if request.TrafficWindowSeconds != operation.TrafficWindowSeconds {
		return printErr("Invalid rollback receipt", fmt.Errorf("server did not confirm the traffic window for rollback %s. Inspect its status before retrying", operation.ID))
	}
	if operation.UndoOnLatencyFailure != request.UndoOnLatencyFailure {
		return printErr("Invalid rollback receipt", fmt.Errorf("server did not confirm the latency undo setting for rollback %s. Inspect its status before retrying", operation.ID))
	}
	if request.VerifyLiveTraffic != (operation.LiveTraffic != nil) || operation.UndoOnLiveTrafficFailure != request.UndoOnLiveTrafficFailure ||
		operation.LiveTraffic != nil && (operation.LiveTraffic.Status != "pending" || operation.LiveTraffic.MonitorRevision <= 0 || operation.LiveTraffic.VerifyLatency != request.VerifyLatency) {
		return printErr("Invalid rollback receipt", fmt.Errorf("server did not confirm live traffic verification for rollback %s. Inspect its status before retrying", operation.ID))
	}
	if operation.UndoOnHealthFailure != request.UndoOnHealthFailure {
		return printErr("Invalid rollback receipt", fmt.Errorf("server did not confirm the automatic undo setting for rollback %s. Inspect its status before retrying", operation.ID))
	}
	if err := checkCutoverDeadline(*operation, request.CutoverWithinSeconds); err != nil {
		return printErr("Invalid rollback receipt", err)
	}
	return finishCheckedRollbackCLI(ctx, signalCtx, client, slug, operation, request.VerifyBeforeCutover, request.HealthPolicy, opts)
}

func finishCheckedRollbackCLI(ctx, signalCtx context.Context, client rollbackOperationClient, slug string, operation *api.RollbackOperation, beforeCutover bool, policy *api.DatabaseSwitchHealthPolicy, opts rollbackWaitOptions) int {
	if beforeCutover && (operation.PreCutoverHealth == nil || operation.PreCutoverHealth.Status != "pending") {
		return printErr("Verification unavailable", fmt.Errorf("server did not confirm pre-cutover verification for rollback %s. Inspect its status before retrying", operation.ID))
	}
	if policy != nil && (operation.Scope != api.DefaultEnvScope || operation.Verification == nil || operation.Verification.Policy != *policy || len(operation.VerificationPaths) == 0 || api.ValidateReleaseProbePaths(operation.VerificationPaths) != nil) {
		return printErr("Verification unavailable", fmt.Errorf("server did not confirm verification for rollback %s. Inspect its status before retrying", operation.ID))
	}
	if opts.recovery {
		return waitRollbackRecovery(ctx, signalCtx, client, slug, *operation, opts.interval)
	}
	if !opts.wait {
		return outputRollbackOperation(*operation)
	}
	last, err := pollRollbackOperation(ctx, client, slug, *operation, true, opts.interval)
	if last.ID != "" {
		if code := outputRollbackOperation(last); code != 0 {
			return code
		}
	} else {
		_ = outputRollbackOperation(*operation)
	}
	return checkedRollbackCLIError(signalCtx, "Rollback wait failed", err)
}
func checkedRollbackCLIError(ctx context.Context, title string, err error) int {
	if ctx.Err() != nil {
		return 130
	}
	if err == nil {
		return 0
	}
	return printErr(title, err)
}
func writeRollbackTrafficEvidence(g *api.RollbackLiveTraffic) {
	if g.Reason != "" {
		_, _ = fmt.Fprintln(osStdout, "  Result", g.Reason)
	}
	if g.Status == "checking" && g.Deadline != nil {
		_, _ = fmt.Fprintln(osStdout, "  Deadline", g.Deadline.UTC().Format(time.RFC3339))
	}
	if g.WindowStart != nil && g.WindowEnd != nil {
		_, _ = fmt.Fprintf(osStdout, "  Windows  %s to %s\n", g.WindowStart.UTC().Format(time.RFC3339), g.WindowEnd.UTC().Format(time.RFC3339))
	}
	if g.VerifyLatency {
		if g.MaxP95MS > 0 && len(g.P95LatencyMS) == api.RouteHealthWindows && len(g.LatencyRequests) == api.RouteHealthWindows {
			_, _ = fmt.Fprintf(osStdout, "  %s %s  p95 budget %d ms  observed %g ms (%d requests) and %g ms (%d requests)\n",
				g.Method, g.Path, g.MaxP95MS, g.P95LatencyMS[0], g.LatencyRequests[0], g.P95LatencyMS[1], g.LatencyRequests[1])
		} else {
			_, _ = fmt.Fprintln(osStdout, "  p95 latency verification requested")
		}
	}
	if g.Max5xxRateBPS != nil && len(g.Requests) == 2 && len(g.ServerErrors) == 2 {
		_, _ = fmt.Fprintf(osStdout, "  %s %s  5xx budget %.2f%%  observed %d/%d and %d/%d\n", g.Method, g.Path, float64(*g.Max5xxRateBPS)/100, g.ServerErrors[0], g.Requests[0], g.ServerErrors[1], g.Requests[1])
	}
}

func writeRollbackRouting(label string, route *api.RollbackRouting) {
	if route != nil {
		_, _ = fmt.Fprintf(osStdout, "  %s %s · %d/%d gateways · generation %d\n",
			label, route.Status, route.AcknowledgedGateways, route.ExpectedGateways, route.Generation)
	}
}

func writeRollbackStageComparison(comparison *api.RollbackStageComparison) {
	if comparison == nil {
		return
	}
	if comparison.Reason == "" {
		_, _ = fmt.Fprintln(osStdout, "  Target vs predecessor")
	} else {
		_, _ = fmt.Fprintf(osStdout, "  Target vs predecessor · %s\n", strings.ReplaceAll(comparison.Reason, "_", " "))
	}
	for _, route := range comparison.Routes {
		_, _ = fmt.Fprintf(osStdout, "    %s %s\n", route.Method, route.Path)
		for _, window := range route.Windows {
			_, _ = fmt.Fprintf(osStdout, "      %s–%s UTC  target %s  |  predecessor %s\n",
				window.Start.UTC().Format("15:04"), window.End.UTC().Format("15:04"),
				rollbackComparisonMetricsText(window.Target), rollbackComparisonMetricsText(window.Predecessor))
		}
	}
}

func rollbackComparisonMetricsText(metrics api.RollbackComparisonMetrics) string {
	errorRate := "unavailable"
	if metrics.HTTP5xxRatePct != nil {
		errorRate = fmt.Sprintf("%.2f%%", *metrics.HTTP5xxRatePct)
	}
	latency := "unavailable"
	if metrics.P95LatencyMS != nil {
		latency = fmt.Sprintf("%.1f ms", *metrics.P95LatencyMS)
	}
	return fmt.Sprintf("5xx %s (%d/%d), p95 %s (%d eligible)", errorRate, metrics.ServerErrors, metrics.Requests, latency, metrics.LatencyRequests)
}

func outputRollbackOperation(r api.RollbackOperation) int {
	if jsonOutput {
		return jsonOut(writeJSON(r))
	}
	_, _ = fmt.Fprintf(osStdout, "Rollback %s: %s\n  target: %s\n  expected current: %s\n", r.ID, r.Status, r.TargetDeploymentID, r.CurrentDeploymentID)
	if r.CutoverDeadline != nil {
		_, _ = fmt.Fprintln(osStdout, "  Cutover deadline", r.CutoverDeadline.UTC().Format(time.RFC3339))
	}
	if r.StoppedAt != nil {
		if len(r.Stages) > 0 {
			_, _ = fmt.Fprintln(osStdout, "  Stopped", r.Code, r.StoppedAt.UTC().Format(time.RFC3339))
		} else if r.Code == api.CodeRollbackCancelled {
			_, _ = fmt.Fprintf(osStdout, "  Cancelled by %s at %s before routing\n", r.CancelledBy, r.StoppedAt.UTC().Format(time.RFC3339))
		} else {
			_, _ = fmt.Fprintln(osStdout, "  Cutover deadline expired before routing at", r.StoppedAt.UTC().Format(time.RFC3339))
		}
	} else if r.Code != "" {
		_, _ = fmt.Fprintf(osStdout, "  blocked: %s\n", r.Code)
	}
	for _, b := range r.Blockers {
		_, _ = fmt.Fprintf(osStdout, "    %s: %s\n", b.Code, b.Message)
	}
	if r.UndoOf != "" {
		_, _ = fmt.Fprintln(osStdout, "  Undo of", r.UndoOf)
	}
	if r.UndoOnHealthFailure || r.UndoOnLiveTrafficFailure || r.UndoOnLatencyFailure {
		status := r.AutoUndoStatus
		if status == "" {
			status = "requested for a confirmed production 5xx"
			if r.UndoOnLiveTrafficFailure {
				status = "requested for a confirmed route 5xx budget breach"
				if r.UndoOnHealthFailure {
					status = "requested for a confirmed probe or route 5xx failure"
				}
			}
			if r.UndoOnLatencyFailure {
				if r.UndoOnHealthFailure || r.UndoOnLiveTrafficFailure {
					status += " or a confirmed p95 budget breach"
				} else {
					status = "requested for a confirmed p95 budget breach"
				}
			}
		}
		if r.AutoUndoCode != "" {
			status += " (" + r.AutoUndoCode + ")"
		}
		_, _ = fmt.Fprintln(osStdout, "  Automatic undo", status)
		if r.AutoUndoStatus == "pending" && r.AutoUndoNextCheckAt != nil {
			_, _ = fmt.Fprintln(osStdout, "  Next confirmation check", r.AutoUndoNextCheckAt.UTC().Format(time.RFC3339))
		}
		if r.AutoUndoDeadline != nil {
			_, _ = fmt.Fprintln(osStdout, "  Automatic undo deadline", r.AutoUndoDeadline.UTC().Format(time.RFC3339))
		}
	}
	if r.UndoOperationID != "" {
		_, _ = fmt.Fprintln(osStdout, "  Undo operation", r.UndoOperationID)
	} else if r.UndoUntil != nil && r.Status == "complete" {
		_, _ = fmt.Fprintln(osStdout, "  Undo deadline", r.UndoUntil.UTC().Format(time.RFC3339))
	}
	if r.AuditID != "" {
		_, _ = fmt.Fprintf(osStdout, "  routing audit: %s\n", r.AuditID)
	}
	if h := r.PreCutoverHealth; h != nil {
		_, _ = fmt.Fprintf(osStdout, "Pre-cutover health  %s\n", h.Status)
		for _, p := range h.Probes {
			writeRollbackProbe(osStdout, "Prepared", p)
		}
	}
	if r.Progressive {
		_, _ = fmt.Fprintln(osStdout, "Progressive rollback  10% → 50% → 100%")
		if r.TrafficWindowSeconds != 0 {
			_, _ = fmt.Fprintln(osStdout, "  Fallback traffic window", time.Duration(r.TrafficWindowSeconds)*time.Second)
		}
		if r.GuardRegressions && len(r.Stages) == 0 {
			status := "scheduled"
			if r.Status == "failed" {
				status = "skipped"
			}
			_, _ = fmt.Fprintf(osStdout, "  Regression guard  %s\n", status)
		}
		for _, stage := range r.Stages {
			_, _ = fmt.Fprintf(osStdout, "Stage %d%%  traffic %s  (%d healthy rounds)\n", stage.TrafficPercent, stage.Traffic.Status, stage.Successes)
			writeRollbackRouting("Routing", stage.Routing)
			if stage.Traffic.Deadline != nil && stage.Traffic.Status != "checking" {
				_, _ = fmt.Fprintln(osStdout, "  Stage deadline", stage.Traffic.Deadline.UTC().Format(time.RFC3339))
			}
			if window := stage.TrafficWindowDuration(); window > 0 {
				_, _ = fmt.Fprintln(osStdout, "  Observed traffic window", window)
			}
			writeRollbackTrafficEvidence(&stage.Traffic)
			if g := stage.RegressionGuard; g != nil {
				decision := []string{g.Status}
				if g.Reason != "" {
					decision = append(decision, strings.ReplaceAll(g.Reason, "_", " "))
				}
				if g.Metric != "" {
					decision = append(decision, strings.Join([]string{g.Metric, g.Method, g.Path}, " "))
				}
				_, _ = fmt.Fprintln(osStdout, "  Regression guard  "+strings.Join(decision, " · "))
			}
			writeRollbackStageComparison(stage.Comparison)
			if stage.RestoredAt != nil {
				_, _ = fmt.Fprintln(osStdout, "  Previous deployment restored at", stage.RestoredAt.UTC().Format(time.RFC3339))
			}
		}
		writeRollbackRouting("100% routing", r.Routing)
		writeRollbackRouting("Restoration", r.Restoration)
	}
	if g := r.LiveTraffic; g != nil {
		_, _ = fmt.Fprintf(osStdout, "Live traffic  %s  (monitor revision %d)\n", g.Status, g.MonitorRevision)
		writeRollbackTrafficEvidence(g)
	}
	if r.Verification != nil {
		writeRollbackVerification(osStdout, r.Verification, r.TargetDeploymentID)
		if r.VerifiedProduction() {
			finished := r.Verification.Current.FinishedAt
			if r.LiveTraffic != nil {
				finished = r.LiveTraffic.CheckedAt
			}
			_, _ = fmt.Fprintf(osStdout, "Production health verified after %s\n", finished.Sub(r.Verification.Current.StartedAt).Round(time.Millisecond))
		}
	}
	if proof := r.ServingVerification; proof != nil {
		_, _ = fmt.Fprintf(osStdout, "  production GET %s: %s", r.VerificationPath, proof.Status)
		if proof.HTTPStatus > 0 {
			_, _ = fmt.Fprintf(osStdout, " · HTTP %d from %s", proof.HTTPStatus, proof.ObservedDeploymentID)
		}
		_, _ = fmt.Fprintln(osStdout)
	}
	return 0
}
func cmdRollbackStatus(args []string) int {
	if hasHelpFlag(args) {
		PrintUsage(osStdout, rollbackStatusUsage+"\n       "+strings.TrimPrefix(rollbackSwitchUsage, "usage: "), "rollback")
		return 0
	}
	if rollbackStatusNamesSwitch(args) {
		return cmdRollbackSwitch(args)
	}
	fs := newFlagSet("rollback status", flag.ContinueOnError)
	id := fs.String("operation", "", "rollback operation UUID")
	wait := fs.Bool("wait", false, "wait for completion")
	recovery := fs.Bool("wait-for-recovery", false, "follow automatic undo through production traffic verification")
	timeout := fs.Duration("timeout", 10*time.Minute, "wait deadline")
	interval := fs.Duration("poll-interval", 2*time.Second, "poll interval")
	slug := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		slug, args = args[0], args[1:]
	}
	if fs.Parse(args) != nil {
		return 1
	}
	if slug == "" && fs.NArg() == 1 {
		slug = fs.Arg(0)
	} else if fs.NArg() != 0 {
		return 1
	}
	if *recovery && !flagSetAny(fs, "timeout") {
		*timeout = rollbackRecoveryTimeout
	}
	operationID, err := uuid.Parse(*id)
	if err != nil || slug == "" || *timeout <= 0 || *interval <= 0 {
		PrintUsage(os.Stderr, rollbackStatusUsage, "rollback")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(signalCtx, *timeout)
	defer cancel()
	app, err := client.GetApp(ctx, slug)
	if err != nil {
		return checkedRollbackCLIError(signalCtx, "Read app failed", err)
	}
	pin, err := readRollbackOperation(ctx, client, slug, operationID.String(), *recovery, *interval)
	if err != nil {
		return checkedRollbackCLIError(signalCtx, "Read rollback failed", err)
	}
	if !sameBindingDeployment(pin.ID, operationID.String()) || pin.AppID != app.ID || pin.TargetDeploymentID == "" || pin.CurrentDeploymentID == "" || pin.Scope == "" {
		return printErr("Invalid rollback receipt", errors.New("server returned a different rollback operation or app"))
	}
	if *recovery {
		return waitRollbackRecovery(ctx, signalCtx, client, slug, pin, *interval)
	}
	last, err := pollRollbackOperation(ctx, client, slug, pin, *wait, *interval)
	if last.ID != "" {
		if code := outputRollbackOperation(last); code != 0 {
			return code
		}
	}
	return checkedRollbackCLIError(signalCtx, "Rollback status failed", err)
}
