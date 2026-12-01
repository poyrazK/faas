package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdRouteReleaseReview(slug, candidate string, opts api.RouteReleaseReviewOptions, failOnRegression bool) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), api.RouteCheckTimeout)
	defer cancel()
	review, err := client.GetAppRouteReleaseReview(ctx, slug, candidate, opts)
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
	if jsonOutput {
		if code := jsonOut(writeJSON(review)); code != 0 {
			return code
		}
	} else {
		renderRouteReleaseReview(slug, review)
	}
	if failOnRegression && slices.ContainsFunc(review.Routes, func(row api.RouteReleaseReviewRow) bool {
		return row.Verdict.Status == "regressed"
	}) {
		return 1
	}
	return 0
}

func renderRouteReleaseReview(slug string, review api.RouteReleaseReview) {
	_, _ = fmt.Fprintf(osStdout, "Budgeted routes on %s (%s)\n", slug, review.Scope)
	_, _ = fmt.Fprintf(osStdout, "Window    %s to %s\n", review.From.Format(time.RFC3339Nano), review.Until.Format(time.RFC3339Nano))
	_, _ = fmt.Fprintf(osStdout, "Candidate %s\n", review.CandidateDeployment)
	if review.BaselineDeployment != "" {
		_, _ = fmt.Fprintf(osStdout, "Baseline  %s\n", review.BaselineDeployment)
	}
	switch review.Reason {
	case "baseline_unavailable":
		_, _ = fmt.Fprintln(osStdout, "No previous serving release found. Select a baseline with --baseline.")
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
