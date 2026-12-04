package main

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/featurehints"
)

// projectApplyStatus is the CLI's interpretation of the per-workload deployment
// results returned by POST /v1/projects. The server deliberately keeps
// reconciliation and build enqueue independent, so a 200 response can still
// contain failed (or missing) build results.
type projectApplyStatus struct {
	appsReconciled int
	buildsQueued   int
	imagesQueued   int
	buildsFailed   int
	// unchanged counts selected workloads the server did not rebuild because
	// nothing in them changed (H10-88); they are neither queued nor failed.
	unchanged int
	// missingBuilds is the number of expected build rows that the server did
	// not return. It is kept separately so the text renderer can explain an
	// empty/short builds array without inventing a workload slug.
	missingBuilds int
	// waitTimedOut counts workloads still deploying when the wait ran out;
	// they are not failures (CLI audit 2026-10-31).
	waitTimedOut int
}

// summarizeProjectApply classifies an apply response for both human and JSON
// output. A successful row must carry a deployment ID; image deployments have
// no build ID. An error row or missing deployment is a failure. Apps is the authoritative
// added/changed set, so it tells us how many rows the enqueue loop should have
// returned without mistaking a matched-but-unchanged update for a build.
func summarizeProjectApply(apply api.ApplyResponse) projectApplyStatus {
	status := projectApplyStatus{
		appsReconciled: len(apply.Apps),
	}

	for _, build := range apply.Builds {
		if build.Error != "" || build.DeploymentID == "" || projectConfigurationFailure(build.Configuration) != "" {
			status.buildsFailed++
			continue
		}
		if build.BuildID == "" {
			status.imagesQueued++
		} else {
			status.buildsQueued++
		}
	}

	// Apps is the whole project membership. A server that reports Unchanged
	// names the members it did not rebuild; an older one leaves it nil and
	// the CLI keeps expecting a build per member.
	status.unchanged = len(apply.Unchanged)
	expected := len(apply.Apps) - len(apply.Unchanged)
	if missing := expected - len(apply.Builds); missing > 0 {
		status.missingBuilds = missing
		status.buildsFailed += missing
	}
	return status
}

// renderProjectApplyResult prints the complete apply receipt and returns the
// process status. Every build row is retained, including failures, while the
// summary makes partial success explicit to operators and shell callers.
func renderProjectApplyResult(w io.Writer, plan api.PlanResponse, apply api.ApplyResponse) int {
	return renderProjectApplyResultWithTimeouts(w, plan, apply, nil)
}

// renderProjectApplyResultWithTimeouts also marks the workloads whose wait
// timed out: they are still deploying, not failed.
func renderProjectApplyResultWithTimeouts(w io.Writer, plan api.PlanResponse, apply api.ApplyResponse, timeouts []projectWaitTimeout) int {
	status := summarizeProjectApply(apply)
	status.waitTimedOut = len(timeouts)
	switch {
	case status.buildsFailed > 0:
		PrintFail(w, "Project %s applied with failures", apply.ProjectID)
	case status.waitTimedOut > 0:
		PrintWarn(w, "Project %s applied; the wait timed out with %d workload(s) still deploying; the server continues processing",
			apply.ProjectID, status.waitTimedOut)
	case !projectApplyProductionEnvironment(plan.Environment):
		// A non-production environment exists only on an existing project,
		// so "Created project" was wrong (Hunt 33 H33-33).
		PrintOK(w, "Deployed project %s to environment %s with %d app(s)",
			apply.ProjectID, plan.Environment, len(apply.Apps))
	case slices.ContainsFunc(plan.Workloads, func(workload api.PlanWorkload) bool { return workload.ExistingAppID != "" }):
		PrintOK(w, "Applied project %s with %d app(s) and %d cron(s)",
			apply.ProjectID, len(apply.Apps), len(plan.Crons))
	default:
		PrintOK(w, "Created project %s with %d app(s) and %d cron(s)",
			apply.ProjectID, len(apply.Apps), len(plan.Crons))
	}

	// Preserve the existing post-apply rescue signal on the human path.
	renderApplyRescue(w, apply)

	for _, build := range apply.Builds {
		if build.Error == "" {
			build.Error = projectConfigurationFailure(build.Configuration)
		}
		timeout, waiting := projectWaitTimeoutFor(timeouts, build.DeploymentID)
		switch {
		case build.Error == "" && waiting:
			_, _ = fmt.Fprintf(w, "  ~ %s: %s (deployment=%s", build.Slug, timeout.Message, build.DeploymentID)
			if build.DeploymentStatus != "" {
				_, _ = fmt.Fprintf(w, " status=%s", build.DeploymentStatus)
			}
			_, _ = fmt.Fprintln(w, ")")
		case build.Error != "":
			if build.DeploymentStatus != "" || build.BuildStatus != "" {
				_, _ = fmt.Fprintf(w, "  ! %s: %s (status=%s build_status=%s)\n",
					build.Slug, build.Error, build.DeploymentStatus, build.BuildStatus)
			} else {
				_, _ = fmt.Fprintf(w, "  ! %s: %s\n", build.Slug, build.Error)
			}
		case build.DeploymentID == "":
			_, _ = fmt.Fprintf(w, "  ! %s: incomplete deployment result (deployment_id missing)\n", build.Slug)
		case build.BuildID == "":
			_, _ = fmt.Fprintf(w, "  ✓ %s: deployment=%s", build.Slug, build.DeploymentID)
			if build.DeploymentStatus != "" {
				_, _ = fmt.Fprintf(w, " status=%s", build.DeploymentStatus)
			}
			_, _ = fmt.Fprintln(w)
		default:
			if build.DeploymentStatus != "" || build.BuildStatus != "" {
				_, _ = fmt.Fprintf(w, "  ✓ %s: deployment=%s build=%s status=%s build_status=%s\n",
					build.Slug, build.DeploymentID, build.BuildID, build.DeploymentStatus, build.BuildStatus)
			} else {
				_, _ = fmt.Fprintf(w, "  ✓ %s: deployment=%s build=%s\n", build.Slug, build.DeploymentID, build.BuildID)
			}
		}
		if build.Configuration != nil && !build.Configuration.Complete {
			_, _ = fmt.Fprintf(w, "    crons=%s: %s\n", build.Configuration.Crons.Status, build.Configuration.Crons.Message)
			if build.Configuration.Crons.Hint != "" {
				_, _ = fmt.Fprintf(w, "    %s\n", build.Configuration.Crons.Hint)
			}
		}
	}
	configOnly := make(map[string]bool)
	for _, hint := range apply.FeatureHints {
		if hint.ID != featurehints.IDProjectConfigurationOnly {
			continue
		}
		_, _ = fmt.Fprintf(w, "  ~ %s\n", hint.Applied)
		for _, slug := range hint.Workloads {
			configOnly[slug] = true
		}
	}
	for _, slug := range apply.Unchanged {
		if !configOnly[slug] {
			_, _ = fmt.Fprintf(w, "  = %s: unchanged; its live release keeps serving\n", slug)
		}
	}
	if status.missingBuilds > 0 {
		_, _ = fmt.Fprintf(w, "  ! missing build results: %d workload(s) were expected but not returned\n", status.missingBuilds)
	}

	_, _ = fmt.Fprintf(w, "Summary: apps reconciled=%d, builds queued=%d, builds failed=%d",
		status.appsReconciled, status.buildsQueued, status.buildsFailed)
	if status.imagesQueued > 0 {
		_, _ = fmt.Fprintf(w, ", images queued=%d", status.imagesQueued)
	}
	if status.unchanged > 0 {
		if len(configOnly) > 0 {
			_, _ = fmt.Fprintf(w, ", no deployment=%d", status.unchanged)
		} else {
			_, _ = fmt.Fprintf(w, ", unchanged=%d", status.unchanged)
		}
	}
	if status.waitTimedOut > 0 {
		_, _ = fmt.Fprintf(w, ", wait timed out=%d", status.waitTimedOut)
	}
	_, _ = fmt.Fprintln(w)
	if status.buildsFailed > 0 {
		return 1
	}
	return 0
}

// reportProjectApplyWaitTimeout explains exit 3 on stderr for --json when
// the wait ran out while workloads were still deploying and none failed.
func reportProjectApplyWaitTimeout(w io.Writer, status projectApplyStatus, resumeCommand string) {
	_, _ = fmt.Fprintf(w, "project apply wait timed out: %d workload(s) still deploying; the server continues processing", status.waitTimedOut)
	if resumeCommand != "" {
		_, _ = fmt.Fprintf(w, "; resume with: %s", resumeCommand)
	}
	_, _ = fmt.Fprintln(w)
}

// reportProjectApplyFailure keeps --json stdout machine-readable while still
// explaining the non-zero exit to an operator watching stderr.
func reportProjectApplyFailure(w io.Writer, status projectApplyStatus) {
	_, _ = fmt.Fprintf(w, "project apply failed: apps reconciled=%d, builds queued=%d, builds failed=%d",
		status.appsReconciled, status.buildsQueued, status.buildsFailed)
	if status.imagesQueued > 0 {
		_, _ = fmt.Fprintf(w, ", images queued=%d", status.imagesQueued)
	}
	if status.unchanged > 0 {
		if len(configOnly) > 0 {
			_, _ = fmt.Fprintf(w, ", no deployment=%d", status.unchanged)
		} else {
			_, _ = fmt.Fprintf(w, ", unchanged=%d", status.unchanged)
		}
	}
	_, _ = fmt.Fprintln(w)
}

// projectApplyProductionEnvironment matches apid's production lane: no
// environment, default or production.
func projectApplyProductionEnvironment(environment string) bool {
	switch strings.TrimSpace(environment) {
	case "", "default", "production":
		return true
	}
	return false
}
