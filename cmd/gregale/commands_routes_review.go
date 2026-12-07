package main

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type routeReleaseChecks struct {
	failOnRegression bool
	failOnIncomplete bool
	requireCurrent   bool
}

func (checks routeReleaseChecks) enabled() bool {
	return checks.failOnRegression || checks.failOnIncomplete
}

func (checks routeReleaseChecks) revalidateSave() bool {
	return checks.requireCurrent || checks.enabled()
}

func (checks routeReleaseChecks) validateWindow(since, until string, actualFrom, actualUntil time.Time) error {
	if !checks.enabled() {
		return nil
	}
	from, fromErr := time.Parse(time.RFC3339Nano, since)
	end, endErr := time.Parse(time.RFC3339Nano, until)
	if fromErr != nil && endErr == nil {
		lookback, err := parsePositiveLogsDuration(since)
		if err != nil {
			return errors.New("choose a positive lookback or exact RFC3339 start to apply the gate")
		}
		requestedStart := end.Add(-lookback)
		from = requestedStart.Truncate(time.Minute)
		if from.Before(requestedStart) {
			from = from.Add(time.Minute)
		}
		fromErr = nil
	}
	if (fromErr == nil && !from.Equal(actualFrom)) || (endErr == nil && !end.Equal(actualUntil)) {
		return fmt.Errorf("the comparison covers %s through %s. Choose exact whole UTC minute bounds to apply the gate",
			actualFrom.Format(time.RFC3339Nano), actualUntil.Format(time.RFC3339Nano))
	}
	return nil
}

func cmdRouteReleaseReview(slug, candidate string, opts api.RouteReleaseReviewOptions, checks routeReleaseChecks, explicitSince, saveReview bool, evidenceDigest string) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	if evidenceDigest != "" {
		saveCtx, cancelSave := context.WithTimeout(ctx, api.RouteCheckTimeout)
		defer cancelSave()
		return savePinnedRouteReleaseReview(saveCtx, client, slug, candidate, opts, checks, evidenceDigest)
	}
	readCtx, cancelRead := context.WithTimeout(ctx, api.RouteCheckTimeout)
	review, err := client.GetAppRouteReleaseReview(readCtx, slug, candidate, opts)
	cancelRead()
	if err != nil {
		return printErr("Could not review release routes", err)
	}
	scope := opts.Scope
	if opts.Environment != "" {
		scope = opts.Environment
	}
	if review.AppID == "" || review.Scope != scope || review.CandidateDeployment != candidate ||
		(review.EnvironmentID != "") != (opts.Environment != "") || review.From.IsZero() || !review.Until.After(review.From) ||
		(opts.BaselineDeployment != "" && review.BaselineDeployment != opts.BaselineDeployment) ||
		(review.BaselineDeployment != "" && (!canonicalRouteHealthID(review.BaselineDeployment) || review.BaselineDeployment == candidate)) ||
		(len(review.Routes) > 0 && review.BaselineDeployment == "") {
		return printErr("Invalid route release review", errors.New("response did not match the requested scope and releases"))
	}
	requestedEnd := opts.Until
	if requestedEnd == "" && explicitSince {
		requestedEnd = review.Until.Format(time.RFC3339Nano)
	}
	if err := checks.validateWindow(opts.Since, requestedEnd, review.From, review.Until); err != nil {
		return printErr("Route review window changed", err)
	}
	if saveReview {
		if review.EvidenceSHA256 == "" || len(review.Routes) == 0 || review.BaselineDeployment == "" {
			return printErr("Could not save route review", errors.New("the selected window has no savable review"))
		}
		opts.Since, opts.Until = review.From.UTC().Format(time.RFC3339Nano), review.Until.UTC().Format(time.RFC3339Nano)
		opts.BaselineDeployment = review.BaselineDeployment
		saveCtx, cancelSave := context.WithTimeout(ctx, api.RouteCheckTimeout)
		saved, err := client.SaveAppRouteReleaseReview(saveCtx, slug, candidate, opts, api.SaveRouteReleaseReviewRequest{
			EvidenceSHA256: review.EvidenceSHA256, RequireCurrent: checks.revalidateSave(),
		})
		cancelSave()
		if err != nil {
			return printErr("Could not save route review", err)
		}
		if saved.EvidenceSHA256 != review.EvidenceSHA256 || saved.SavedAt.IsZero() || !reflect.DeepEqual(saved.Evidence, review.Evidence()) {
			return printErr("Invalid saved route review", errors.New("the artifact did not match the selected review"))
		}
		return finishRouteReleaseReview(slug, review, &saved, checks)
	}
	return finishRouteReleaseReview(slug, review, nil, checks)
}

func savePinnedRouteReleaseReview(ctx context.Context, client *api.Client, slug, candidate string, opts api.RouteReleaseReviewOptions, checks routeReleaseChecks, digest string) int {
	from, fromErr := time.Parse(time.RFC3339Nano, opts.Since)
	until, untilErr := time.Parse(time.RFC3339Nano, opts.Until)
	if fromErr != nil || untilErr != nil || !until.After(from) || opts.BaselineDeployment == "" {
		return printErr("Could not save route review", errors.New("--evidence-sha256 requires --baseline and exact RFC3339 --since and --until bounds"))
	}
	saved, err := client.SaveAppRouteReleaseReview(ctx, slug, candidate, opts, api.SaveRouteReleaseReviewRequest{
		EvidenceSHA256: digest, RequireCurrent: checks.revalidateSave(),
	})
	if err != nil {
		return printErr("Could not save route review", err)
	}
	evidence := saved.Evidence
	scope := opts.Scope
	if opts.Environment != "" {
		scope = opts.Environment
	}
	if saved.EvidenceSHA256 != digest || saved.SavedAt.IsZero() || evidence.Version != 1 || evidence.AppID == "" ||
		evidence.Scope != scope || (evidence.EnvironmentID != "") != (opts.Environment != "") ||
		evidence.BaselineDeployment != opts.BaselineDeployment || evidence.CandidateDeployment != candidate ||
		!evidence.From.Equal(from) || !evidence.Until.Equal(until) || len(evidence.Routes) == 0 {
		return printErr("Invalid saved route review", errors.New("the artifact did not match the selected review"))
	}
	return finishRouteReleaseReview(slug, api.RouteReleaseReview{}, &saved, checks)
}

func finishRouteReleaseReview(slug string, review api.RouteReleaseReview, saved *api.RouteReleaseReviewSnapshot, checks routeReleaseChecks) int {
	var output any = review
	evidence := review.Evidence()
	if saved != nil {
		output, evidence = saved, saved.Evidence
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(output)); code != 0 {
			return code
		}
	} else {
		renderRouteReleaseReview(slug, evidence, review.Reason)
		if saved != nil {
			_, _ = fmt.Fprintf(osStdout, "\nSaved review  %s\n", saved.EvidenceSHA256)
		}
	}
	if checks.failOnIncomplete && (evidence.BaselineDeployment == "" || review.Reason != "" || len(evidence.Routes) == 0 ||
		slices.ContainsFunc(evidence.Routes, func(row api.RouteReleaseReviewRow) bool {
			return !routeReleaseEvidenceComplete(&row.Verdict)
		})) {
		return 1
	}
	if checks.failOnRegression && slices.ContainsFunc(evidence.Routes, func(row api.RouteReleaseReviewRow) bool {
		return row.Verdict.Status == "regressed"
	}) {
		return 1
	}
	return 0
}

func routeReleaseEvidenceComplete(verdict *api.RouteReleaseVerdict) bool {
	if verdict == nil || !routeReleaseMeasurementAvailable(verdict.Status, verdict.Reason) ||
		len(verdict.TelemetryGaps) > 0 || len(verdict.Signals) == 0 {
		return false
	}
	minimumMinutes := verdict.MinimumSharedMinutes
	if minimumMinutes == 0 {
		minimumMinutes = api.RouteHealthWindows
	}
	if minimumMinutes < 0 || verdict.SharedMinutes < minimumMinutes {
		return false
	}
	for _, signal := range verdict.Signals {
		if !routeReleaseMeasurementAvailable(signal.Status, signal.Reason) ||
			signal.Baseline == nil || signal.Candidate == nil || signal.MinimumRequests <= 0 {
			return false
		}
		switch signal.Metric {
		case "server_error_rate_pct":
			if verdict.BaselineRequests == nil || verdict.CandidateRequests == nil ||
				min(*verdict.BaselineRequests, *verdict.CandidateRequests) < signal.MinimumRequests {
				return false
			}
		case "p95_ms":
			// The API emits measured percentiles only after validating both
			// releases' independent latency coverage and weighted support.
		default:
			return false
		}
	}
	return true
}

func routeReleaseMeasurementAvailable(status, reason string) bool {
	// A flat or improving candidate can exceed a budget with complete measurements.
	return status == "regressed" || status == "within_policy" ||
		(status == "unknown" && reason == "candidate_exceeds_budget_without_regression")
}

func renderRouteReleaseReview(slug string, review api.RouteReleaseReviewEvidence, reason string) {
	_, _ = fmt.Fprintf(osStdout, "Budgeted routes on %s (%s)\n", slug, review.Scope)
	_, _ = fmt.Fprintf(osStdout, "Window    %s to %s\n", review.From.Format(time.RFC3339Nano), review.Until.Format(time.RFC3339Nano))
	_, _ = fmt.Fprintf(osStdout, "Candidate %s\n", review.CandidateDeployment)
	if review.BaselineDeployment != "" {
		_, _ = fmt.Fprintf(osStdout, "Baseline  %s\n", review.BaselineDeployment)
	}
	switch reason {
	case "baseline_unavailable":
		_, _ = fmt.Fprintln(osStdout, "No single serving release shared the comparison window. Select a baseline with --baseline.")
	case "budgets_unconfigured":
		_, _ = fmt.Fprintln(osStdout, "No enabled route budgets in this scope.")
	}
	for _, row := range review.Routes {
		_, _ = fmt.Fprintf(osStdout, "\n%s %s\n", previewReportText(row.Method), previewReportText(row.Path))
		_, _ = fmt.Fprintf(osStdout, "5xx change %s, p95 change %s\n",
			comparisonMetric(true, row.ErrorRateDeltaPP, "%+.2f pp"), comparisonMetric(true, row.P95DeltaMS, "%+.2f ms"))
		renderRouteReleaseVerdict(osStdout, &row.Verdict)
	}
}
