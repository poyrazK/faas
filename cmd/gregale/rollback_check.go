package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const rollbackCheckUsage = "usage: gregale rollback check [<slug>|--app <slug>] (--to <deployment_id|vN> | --last-healthy) [--expected-current <deployment_id|vN>] [--restore-databases | --progressive [--guard-regressions [--traffic-window 3m]]] [--json]"

// A selection failure applies to both paths. Once a pair is selected, the
// status follows the requested path, except when either read invalidates it.
type rollbackCheckReport struct {
	App      string                     `json:"app"`
	Scope    string                     `json:"scope,omitempty"`
	Mode     string                     `json:"mode"`
	Status   string                     `json:"status"`
	Current  string                     `json:"current,omitempty"`
	Target   string                     `json:"target"`
	Code     *releaseDiffRollbackImpact `json:"code,omitempty"`
	Database *releaseDiffRollbackImpact `json:"database,omitempty"`
	Traffic  *rollbackTrafficPreview    `json:"progressive_traffic,omitempty"`
	Problem  *api.Problem               `json:"problem,omitempty"`
}

func cmdRollbackCheck(args []string) int {
	fs := newFlagSet("rollback check", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (default is the linked app)")
	to := fs.String("to", "", "release to check")
	lastHealthy := fs.Bool("last-healthy", false, "check the last verified production revision")
	expected := fs.String("expected-current", "", "require this serving release")
	restore := fs.Bool("restore-databases", false, "use database restore readiness for the exit code")
	progressive := fs.Bool("progressive", false, "estimate samples at each partial traffic split")
	guard := fs.Bool("guard-regressions", false, "include sample requirements for the predecessor (requires --progressive)")
	var trafficWindowSeconds int32
	fs.Func("traffic-window", "estimate samples for 3m fallback windows on a guarded rollback", func(value string) error {
		seconds, err := parseRollbackTrafficWindow(value)
		trafficWindowSeconds = seconds
		return err
	})
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if *guard && !*progressive {
		return printErr("Invalid rollback check", errors.New("--guard-regressions requires --progressive"))
	}
	if !api.ValidRollbackTrafficWindow(trafficWindowSeconds, *progressive, *guard) {
		return printErr("Invalid rollback check", errors.New("--traffic-window requires --progressive and --guard-regressions"))
	}
	if *progressive && *restore {
		return printErr("Invalid rollback check", errors.New("--progressive requires a code rollback check"))
	}
	var expectedSet, toSet bool
	fs.Visit(func(f *flag.Flag) {
		expectedSet = expectedSet || f.Name == "expected-current"
		toSet = toSet || f.Name == "to"
	})
	positional, err := mergeAppFlag(fs.Args(), *app, 1)
	if err != nil || len(positional) > 1 || (!*lastHealthy && !validDeploymentRef(*to)) || (*lastHealthy && (toSet || *restore)) || (expectedSet && !validDeploymentRef(*expected)) {
		PrintUsage(osStderr, rollbackCheckUsage, "rollback")
		return 1
	}
	var slug string
	if len(positional) == 1 {
		slug = positional[0]
	}
	slug, err = resolveRequiredAppSlug(slug)
	if err != nil || !validCLISlug(slug) {
		return printErr("Invalid app", errors.New("pass the app slug or use --app <slug>"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if *lastHealthy {
		*to, *expected, err = lastHealthyPair(ctx, client, slug, "", *expected)
		if err != nil {
			return printErr("Last healthy rollback unavailable", err)
		}
	}
	deployments, err := client.ListAppDeploymentsAll(ctx, slug)
	if err != nil {
		return printErr("Could not list releases", err)
	}
	report := checkRollbackReadiness(ctx, client, slug, deployments, *to, *expected, *restore, *progressive, *guard, trafficWindowSeconds)
	if jsonOutput {
		if err := writeJSON(report); err != nil {
			return jsonOut(err)
		}
	} else {
		_, _ = fmt.Fprintln(osStdout, report.text())
	}
	if report.Status != "passed" {
		return 1
	}
	return 0
}

func matchesRollbackRef(dep api.DeploymentResponse, ref string) bool {
	if revision, ok := parseRevisionRef(ref); ok {
		return dep.Revision == revision
	}
	return sameBindingDeployment(dep.ID, ref)
}

func checkRollbackReadiness(ctx context.Context, client *api.Client, slug string, deployments []api.DeploymentResponse, to, expected string, restore, progressive, guard bool, trafficWindowSeconds int32) rollbackCheckReport {
	report := rollbackCheckReport{App: slug, Mode: "code", Status: "blocked", Target: to}
	if restore {
		report.Mode = "database"
	}
	var target *api.DeploymentResponse
	for i := range deployments {
		if matchesRollbackRef(deployments[i], to) {
			target = &deployments[i]
			break
		}
	}
	if target == nil || target.ID == "" {
		report.Problem = api.ErrRollbackTargetNotFound("Choose an available release from gregale release list --app " + slug)
		return report
	}
	report.Target, report.Scope = deploymentLabel(*target), scopeOrDefault(target.Scope)
	var current *api.DeploymentResponse
	for i := range deployments {
		d := &deployments[i]
		if d.AppID != target.AppID || scopeOrDefault(d.Scope) != report.Scope || d.Status != "live" || d.TrafficPercent == 0 {
			continue
		}
		if current != nil || d.TrafficPercent != 100 || d.ID == "" {
			current = nil
			break
		}
		current = d
	}
	if current == nil || current.RolloutState == "rolling_out" || current.RolloutState == "aborted" || current.CanaryStep < current.CanaryTotalSteps {
		report.Problem = api.ErrRollbackTargetIneligible("Wait for one completed release to serve all traffic in this scope.")
		return report
	}
	report.Current = deploymentLabel(*current)
	if expected != "" && !matchesRollbackRef(*current, expected) {
		report.Status = "stale"
		report.Problem = api.NewProblem(http.StatusConflict, "rollback_deployment_changed", "Serving release changed",
			fmt.Sprintf("Expected %s to serve all traffic. Review %s before retrying.", expected, report.Current))
		return report
	}
	if sameBindingDeployment(current.ID, target.ID) {
		report.Problem = api.ErrRollbackTargetAlreadyLive("Choose a different target. This release already serves all traffic.")
		return report
	}
	code := readRollbackImpact(ctx, client, slug, current.ID, target.ID, false)
	if code.Status == "stale" {
		return report.stale()
	}
	var traffic *rollbackTrafficPreview
	if progressive {
		preview := readRollbackTrafficPreview(ctx, client, slug, report.Scope, *current, guard, trafficWindowSeconds)
		traffic = &preview
	}
	database := readRollbackImpact(ctx, client, slug, current.ID, target.ID, true)
	if database.Status == "stale" {
		return report.stale()
	}
	if code.Problem != nil && code.Problem.Code == api.CodeRollbackCrossesRelease {
		code.Status = "needs_acknowledgement"
		code.Message = "Review schema compatibility before using --acknowledge-releases. Further checks are pending."
	}
	report.Code, report.Database, report.Traffic = &code, &database, traffic
	report.Status = code.Status
	if restore {
		report.Status = database.Status
	}
	return report
}

func readRollbackTrafficPreview(ctx context.Context, client *api.Client, slug, scope string, current api.DeploymentResponse, guard bool, seconds int32) rollbackTrafficPreview {
	result := rollbackTrafficPreview{Status: "unavailable", GuardRegressions: guard, WindowSeconds: seconds}
	if scope != api.DefaultEnvScope {
		result.Reason = "requires_default_production_scope"
		return result
	}
	ctx, cancel := context.WithTimeout(ctx, api.RouteCheckTimeout)
	defer cancel()
	report, err := client.GetRouteMonitorReport(ctx, slug)
	if err != nil {
		result.Reason = "monitor_report_unavailable"
		return result
	}
	if !sameBindingDeployment(report.AppID, current.AppID) ||
		report.DeploymentID != "" && !sameBindingDeployment(report.DeploymentID, current.ID) {
		result.Reason = "monitor_report_does_not_match_serving_release"
		return result
	}
	return buildRollbackTrafficPreview(report, guard, seconds, time.Now())
}

// Keep the evidence visible for diagnosis, but never publish an actionable
// hash when an older server or a partial observation cannot verify the plan.
func (result *releaseDiffRollbackImpact) checkRestorePreview(p *api.RollbackDatabaseRestorePreview) {
	point, err := time.Parse(time.RFC3339Nano, p.RestorePoint)
	if err != nil || p.SourceDatabase.ID == "" || p.SourceDatabase.Name == "" || p.TargetName == "" ||
		len(p.UndoneReleases) == 0 || !api.ValidRollbackPlanHash(p.RestorePlanHash) {
		result.Status = "unavailable"
		result.Message = "The server did not return a complete, verifiable database restore plan."
		return
	}
	result.Restore = p
	if (p.CapacityMode == "" || p.CapacityMode == "reuse") && p.ReusedDatabaseID != "" && !sameBindingDeployment(p.ReusedDatabaseID, p.SourceDatabase.ID) && strings.TrimSpace(p.ReusedDatabaseID) != "" {
		result.Status = "passed"
		return
	}
	r := p.RestoreReadiness
	switch {
	case p.ReusedDatabaseID != "":
		result.Message = "The server did not identify a distinct restore copy."
	case r == nil || (r.Status != "available" && r.Status != "limited") || r.Range == nil:
		result.Message = "Gregale could not verify provider history for this restore point. Retry the check before switching."
	case !validRollbackCapacity(p):
		result.Message = "Gregale could not verify capacity for a permanent database copy."
	default:
		first, firstErr := time.Parse(time.RFC3339Nano, r.Range.Earliest)
		last, lastErr := time.Parse(time.RFC3339Nano, r.Range.Latest)
		if firstErr == nil && lastErr == nil && !point.Before(first) && point.Before(last) {
			result.Status = "passed"
			return
		}
		result.Message = "The reported recovery range does not cover the restore point."
	}
	result.Status, p.RestorePlanHash = "unavailable", ""
}

func validRollbackCapacity(p *api.RollbackDatabaseRestorePreview) bool {
	if p.DatabasesUsed == nil || *p.DatabasesUsed < 0 || p.DatabaseLimit < 1 {
		return false
	}
	switch p.CapacityMode {
	case "", "plan":
		return *p.DatabasesUsed < int64(p.DatabaseLimit)
	case "replacement":
		return *p.DatabasesUsed == int64(p.DatabaseLimit) && p.SourceGraceSeconds > 0 && p.SourceGraceSeconds <= 30*86400
	}
	return false
}

func restoreEvidenceLines(p *api.RollbackDatabaseRestorePreview) []string {
	var lines []string
	if p.ReusedDatabaseID != "" {
		lines = append(lines, "  Reuse existing database "+p.ReusedDatabaseID+". Check for changes since restoration.")
	}
	if p.DatabasesUsed != nil {
		lines = append(lines, fmt.Sprintf("  Database capacity: %d of %d used", *p.DatabasesUsed, p.DatabaseLimit))
	}
	if p.CapacityMode == "replacement" && validRollbackCapacity(p) {
		lines = append(lines, fmt.Sprintf("  Approval reserves one additional billable database. The original has a %s grace period after cutover.", time.Duration(p.SourceGraceSeconds)*time.Second))
	} else if p.CapacityMode == "plan" {
		lines = append(lines, "  Approval reserves a permanent database slot from the plan.")
	}
	if r := p.RestoreReadiness; r != nil {
		lines = append(lines, "  Provider history: "+r.Status+". "+r.Detail)
		if r.Range != nil {
			lines = append(lines, fmt.Sprintf("  Recovery range: %s to %s (exclusive)", r.Range.Earliest, r.Range.Latest))
		}
		when, err := time.Parse(time.RFC3339Nano, r.ObservedAt)
		point, pointErr := time.Parse(time.RFC3339Nano, p.RestorePoint)
		if err == nil && pointErr == nil && when.After(point) {
			lines = append(lines, fmt.Sprintf("  Time since restore point: %s at check, increasing until cutover.", when.Sub(point).Round(time.Second)))
		}
	}
	if p.LatestDrillStatus != "" {
		lines = append(lines, "  Latest restore drill: "+p.LatestDrillStatus)
	}
	success := p.LastSuccessfulDrillAt
	if success == "" {
		success = "no evidence available"
	}
	return append(lines, "  Last successful restore drill: "+success)
}

// If traffic moved between reads, never present or export the first result
// (including a restore hash) as actionable for the old pair.
func (r rollbackCheckReport) stale() rollbackCheckReport {
	r.Status = "stale"
	r.Problem = api.NewProblem(http.StatusConflict, "rollback_deployment_changed", "Rollback selection changed",
		"The serving release or rollout changed during the check. Refresh the release history and retry.")
	return r
}

func (r rollbackCheckReport) text() string {
	lines := []string{fmt.Sprintf("Rollback readiness for %s (%s): %s", r.App, r.Mode, r.Status)}
	if r.Current != "" {
		lines = append(lines, fmt.Sprintf("  %s → %s in scope %s", r.Current, r.Target, r.Scope))
	} else {
		lines = append(lines, "  Target "+r.Target)
	}
	if r.Problem != nil {
		lines = append(lines, "  "+r.Problem.Error())
		if r.Problem.Hint != "" {
			lines = append(lines, "  "+r.Problem.Hint)
		}
	} else {
		lines = append(lines, rollbackImpactLines("Code rollback", *r.Code, false)...)
		if r.Traffic != nil {
			lines = append(lines, r.Traffic.lines()...)
		}
		lines = append(lines, rollbackImpactLines("Database restore", *r.Database, true)...)
		if r.Database.Restore != nil {
			lines = append(lines, "  Switching pauses the app and requires separate confirmation.")
		}
	}
	return strings.Join(lines, "\n")
}
