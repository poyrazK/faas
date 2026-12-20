package main

// ADR-20261021101117: release diff.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// cmdDeploymentDiff prints what changed between a release and the one
// before it, or --against another release.
func cmdDeploymentDiff(args []string) int {
	fs := newFlagSet("deployment diff", flag.ContinueOnError)
	app := fs.String("app", "", "app slug, to resolve vN revisions (defaults to linked project app)")
	against := fs.String("against", "", "release to compare with (default: use first traffic history)")
	activation := fs.String("activation", "", "compare a project activation by ID, or use list to find recorded activations")
	after := fs.String("after", "", "next-page cursor for --activation list")
	limit := fs.Int("limit", api.ReleaseDiffActivationPageDefault, "page size for --activation list")
	impact := fs.Bool("rollback-impact", false, "check rollback from the expected serving release to the comparison baseline")
	restoreImpact := fs.Bool("restore-impact", false, "preview the managed database restore for the rollback pair")
	performanceImpact := fs.Bool("performance-impact", false, "compare per-route p95 latency and 5xx rates for the release pair")
	traceBreakdown := fs.String("trace-breakdown", "", "compare slow-request trace patterns for one exact route label")
	aroundCutover := fs.Bool("around-cutover", false, "compare performance before and after the recorded handoff")
	rolloutStage := fs.String("rollout-stage", "", "compare a recorded stage by step or UUID, use latest, or list available stages")
	since := fs.String("since", "", "window duration (default 1h, or 30m around cutover)")
	until := fs.String("until", "", "performance window end as RFC3339 (defaults to now)")
	baselineUntil := fs.String("baseline-until", "", "manual baseline window end as RFC3339")
	targetUntil := fs.String("target-until", "", "manual target window end as RFC3339")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale release diff <id|vN> [--against <id|vN> | --activation <id|list> [--after <cursor>] [--limit <n>]] [--app <slug>] [--rollback-impact] [--restore-impact] [--performance-impact|--around-cutover|--rollout-stage <selection>] [--trace-breakdown <route>]", "deployment")
		return 1
	}
	activationID := strings.TrimSpace(*activation)
	listActivations := activationID == "list"
	pagination := false
	fs.Visit(func(f *flag.Flag) {
		pagination = pagination || f.Name == "after" || f.Name == "limit"
	})
	if pagination && !listActivations {
		PrintUsage(os.Stderr, "--after and --limit require --activation list", "deployment")
		return 1
	}
	if listActivations && (*limit < 1 || *limit > api.ReleaseDiffActivationPageMax) {
		PrintUsage(os.Stderr, fmt.Sprintf("--limit must be between 1 and %d", api.ReleaseDiffActivationPageMax), "deployment")
		return 1
	}
	if activationID != "" && *against != "" {
		PrintUsage(os.Stderr, "Choose either --against or --activation", "deployment")
		return 1
	}
	selectedStage, validStage := parseReleaseDiffRolloutStage(*rolloutStage)
	if !validStage {
		PrintUsage(os.Stderr, "Choose a rollout stage by positive step number or UUID, or use latest or list", "deployment")
		return 1
	}
	if selectedStage != nil && (*aroundCutover || *since != "" || *until != "" || *baselineUntil != "" || *targetUntil != "") {
		PrintUsage(os.Stderr, "--rollout-stage uses the recorded stage window", "deployment")
		return 1
	}
	traceRoute := strings.TrimSpace(*traceBreakdown)
	if (*traceBreakdown != "" && traceRoute == "") || (traceRoute != "" && selectedStage != nil && selectedStage.List) {
		PrintUsage(os.Stderr, "--trace-breakdown requires one exact route label and a comparison window", "deployment")
		return 1
	}
	performance := *performanceImpact || *aroundCutover || selectedStage != nil || traceRoute != ""
	if listActivations && (performance || *impact || *restoreImpact) {
		PrintUsage(os.Stderr, "Select an activation ID to compare performance or rollback impact", "deployment")
		return 1
	}
	if !performance && (*since != "" || *until != "") {
		PrintUsage(os.Stderr, "Choose --performance-impact or --around-cutover when setting a performance window", "deployment")
		return 1
	}
	manualWindows := *baselineUntil != "" || *targetUntil != ""
	if (*aroundCutover && *until != "") || (manualWindows && (!*aroundCutover || *baselineUntil == "" || *targetUntil == "")) {
		PrintUsage(os.Stderr, "Use --until for a shared window or supply both --baseline-until and --target-until with --around-cutover", "deployment")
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
	if listActivations {
		return printReleaseDiffActivations(ctx, client, id, strings.TrimSpace(*after), *limit)
	}
	base := ""
	if *against != "" {
		if base, err = resolveDeploymentArg(ctx, client, *app, *against); err != nil {
			return printErr("Could not resolve --against", err)
		}
	}
	var diff api.ReleaseDiff
	if activationID != "" {
		diff, err = client.GetReleaseDiffForActivation(ctx, id, activationID)
	} else {
		diff, err = client.GetReleaseDiff(ctx, id, base)
	}
	if err != nil {
		return printErr("Could not compare the releases", err)
	}
	if *impact || *restoreImpact || performance {
		result := struct {
			api.ReleaseDiff
			RollbackImpact        *releaseDiffRollbackImpact `json:"rollback_impact,omitempty"`
			DatabaseRestoreImpact *releaseDiffRollbackImpact `json:"database_restore_impact,omitempty"`
			PerformanceImpact     *releaseDiffPerformance    `json:"performance_impact,omitempty"`
		}{ReleaseDiff: diff}
		if *impact {
			check := readReleaseDiffRollbackImpact(ctx, client, diff, false)
			result.RollbackImpact = &check
		}
		if *restoreImpact {
			check := readReleaseDiffRollbackImpact(ctx, client, diff, true)
			result.DatabaseRestoreImpact = &check
		}
		if performance {
			request := api.DebugCompareRequest{
				Since: *since, Until: *until, RolloutStage: selectedStage,
				Route: traceRoute, TraceBreakdown: traceRoute != "",
			}
			if *aroundCutover {
				request.BeforeAfter = &api.DebugCompareBeforeAfterRequest{BaselineUntil: *baselineUntil, TargetUntil: *targetUntil}
			}
			comparison := readReleaseDiffPerformance(ctx, client, diff, request)
			result.PerformanceImpact = &comparison
		}
		if jsonOutput {
			return jsonOut(writeJSON(result))
		}
		lines := releaseDiffLines(diff)
		if result.RollbackImpact != nil {
			lines = append(lines, releaseDiffRollbackImpactLines(diff, *result.RollbackImpact, false)...)
		}
		if result.DatabaseRestoreImpact != nil {
			lines = append(lines, releaseDiffRollbackImpactLines(diff, *result.DatabaseRestoreImpact, true)...)
		}
		if result.PerformanceImpact != nil {
			lines = append(lines, releaseDiffPerformanceLines(diff, *result.PerformanceImpact)...)
		}
		_, _ = fmt.Fprint(osStdout, strings.Join(lines, "\n")+"\n")
		return 0
	}
	if jsonOutput {
		return jsonOut(writeJSON(diff))
	}
	_, _ = fmt.Fprint(osStdout, strings.Join(releaseDiffLines(diff), "\n")+"\n")
	return 0
}

type releaseDiffRollbackImpact struct {
	Status                      string                              `json:"status"`
	ExpectedCurrentDeploymentID string                              `json:"expected_current_deployment_id"`
	TargetDeploymentID          string                              `json:"target_deployment_id,omitempty"`
	Warnings                    []api.BindingCheckFinding           `json:"warnings,omitempty"`
	Restore                     *api.RollbackDatabaseRestorePreview `json:"restore,omitempty"`
	Problem                     *api.Problem                        `json:"problem,omitempty"`
	Message                     string                              `json:"message,omitempty"`
}

func readReleaseDiffRollbackImpact(ctx context.Context, c *api.Client, diff api.ReleaseDiff, restore bool) releaseDiffRollbackImpact {
	result := releaseDiffRollbackImpact{Status: "unavailable", ExpectedCurrentDeploymentID: diff.To.DeploymentID}
	if diff.From == nil {
		result.Message = "Choose a rollback target with --against <id|vN>."
		if diff.RetainedBaseline != nil {
			result.Message = "The recorded baseline was pruned. Choose an available rollback target with --against <id|vN>."
		}
		return result
	}
	return readRollbackImpact(ctx, c, diff.App, diff.To.DeploymentID, diff.From.DeploymentID, restore)
}

// Both release diff and rollback check use the same read-only, exact-pair
// endpoints. Never acknowledge a crossed migration on a caller's behalf.
func readRollbackImpact(ctx context.Context, c *api.Client, slug, current, target string, restore bool) releaseDiffRollbackImpact {
	result := releaseDiffRollbackImpact{Status: "unavailable", ExpectedCurrentDeploymentID: current, TargetDeploymentID: target}
	var err error
	if restore {
		var preview api.RollbackDatabaseRestorePreview
		preview, err = c.PreviewRollbackDatabaseRestore(ctx, slug, current, target)
		if err == nil {
			if !sameBindingDeployment(preview.CurrentDeploymentID, current) || !sameBindingDeployment(preview.TargetDeploymentID, target) {
				result.Status, result.Message = "stale", "The database preview describes different releases. Refresh the comparison."
				return result
			}
			result.checkRestorePreview(&preview)
			return result
		}
	} else {
		result.Warnings, err = c.PreflightCheckedRollback(ctx, slug, current, target, false)
	}
	if err == nil {
		result.Status = "passed"
		return result
	}
	var apiErr *api.APIError
	if errors.As(err, &apiErr) {
		result.Problem = &apiErr.Problem
	}
	switch {
	case result.Problem == nil:
		result.Message = "Could not read the rollback check. Retry in a moment."
	case result.Problem.Code == "rollback_deployment_changed":
		result.Status = "stale"
		result.Message = "Refresh the comparison against the release that now serves traffic."
	case result.Problem.Status == http.StatusConflict || result.Problem.Code == "managed_postgres_quota_exceeded":
		result.Status = "blocked"
	}
	return result
}

func releaseDiffRollbackImpactLines(diff api.ReleaseDiff, result releaseDiffRollbackImpact, restore bool) []string {
	heading := "Rollback impact"
	if restore {
		heading = "Database restore impact"
	}
	if diff.From != nil {
		heading += fmt.Sprintf(" (%s → %s)", releaseDiffRef(diff.To), releaseDiffRef(*diff.From))
	}
	return rollbackImpactLines(heading, result, restore)
}

func rollbackImpactLines(heading string, result releaseDiffRollbackImpact, restore bool) []string {
	lines := []string{heading + ": " + result.Status}
	var runs []api.RollbackCrossedRelease
	if preview := result.Restore; preview != nil {
		if preview.RestorePlanHash != "" {
			lines = append(lines, "  Restore plan hash: "+preview.RestorePlanHash)
		}
		lines = append(lines,
			fmt.Sprintf("  Source database: %s (%s)", preview.SourceDatabase.Name, preview.SourceDatabase.ID),
			"  Restored copy: "+preview.TargetName,
			"  Restore point (UTC): "+preview.RestorePoint)
		lines = append(lines, restoreEvidenceLines(preview)...)
		lines = append(lines,
			"  Writes after the restore point remain in the original database. The app would use the restored copy.",
			"  Release tasks the restore would roll back past:")
		runs = preview.UndoneReleases
	} else if result.Status == "passed" && !restore {
		lines = append(lines, "  This rollback crosses no release tasks.")
	}
	if result.Problem != nil {
		runs = result.Problem.CrossedReleases
		if len(runs) > 0 && !restore {
			lines = append(lines, "  Any database changes from these tasks remain in place during a code rollback.")
		} else {
			lines = append(lines, "  "+result.Problem.Error())
		}
		if result.Problem.Hint != "" {
			lines = append(lines, "  "+result.Problem.Hint)
		}
	}
	for _, run := range runs {
		ref := releaseDiffRef(api.ReleaseDiffSide{DeploymentID: run.DeploymentID, Revision: run.Revision})
		lines = append(lines, fmt.Sprintf("  %s · %s · started %s", ref, run.Status, run.StartedAt))
	}
	if result.Message != "" {
		lines = append(lines, "  "+result.Message)
	}
	for _, warning := range result.Warnings {
		lines = append(lines, "  "+warning.Message)
	}
	return lines
}

// releaseDiffLines renders a diff for a terminal, one fact per line.
func releaseDiffLines(d api.ReleaseDiff) []string {
	database := append(releaseDiffDatabaseLines(d), releaseDiffBindingLines(d)...)
	name := func(s api.ReleaseDiffSide) string {
		if s.Revision > 0 {
			return fmt.Sprintf("v%d (%s)", s.Revision, s.DeploymentID)
		}
		return s.DeploymentID
	}
	from := d.From
	if d.RetainedBaseline != nil {
		from = &d.RetainedBaseline.Release
	}
	if from == nil {
		if d.Baseline.Recorded() {
			lines := []string{fmt.Sprintf("%s: %s · %s", d.App, name(d.To), d.Summary)}
			if activation := d.Baseline.ProjectActivation; activation != nil {
				lines = append(lines, fmt.Sprintf("Recorded at project activation · %s · %s", activation.Environment, activation.ReleaseID))
			}
			if len(d.Baseline.ServingBefore) > 1 {
				for _, release := range d.Baseline.ServingBefore {
					if release.DeploymentID == d.To.DeploymentID {
						continue
					}
					lines = append(lines, fmt.Sprintf("  %s · %s · %d%%", name(api.ReleaseDiffSide{
						DeploymentID: release.DeploymentID, Revision: release.Revision,
					}), release.Scope, release.TrafficPercent))
				}
				lines = append(lines, "Choose a release with --against <deployment-id>.")
			}
			return append(lines, database...)
		}
		return append([]string{fmt.Sprintf("%s: %s is the app's first release.", d.App, name(d.To))}, database...)
	}
	lines := []string{fmt.Sprintf("%s: %s → %s", d.App, name(*from), name(d.To)), "Summary: " + d.Summary}
	if retained := d.RetainedBaseline; retained != nil {
		lines = append(lines, "The baseline deployment was pruned. Showing retained evidence.",
			"Verified runtime fields · "+strings.Join(retained.RuntimeFields, ", "))
		labels := make([]string, 0, len(retained.UnavailableSections))
		for _, section := range retained.UnavailableSections {
			labels = append(labels, retainedEvidenceLabel(section))
		}
		if len(labels) != 0 {
			lines = append(lines, "Evidence unavailable for "+strings.Join(labels, ", ")+".")
		}
	}
	if d.Baseline != nil {
		switch d.Baseline.Source {
		case api.ReleaseDiffRecordedAtFirstTraffic:
			lines = append(lines, "Baseline recorded at first traffic")
		case api.ReleaseDiffRecordedAtProjectActivation:
			lines = append(lines, "Baseline recorded at project activation")
			if activation := d.Baseline.ProjectActivation; activation != nil {
				lines = append(lines, fmt.Sprintf("Project release %s · %s · %s", activation.ReleaseID, activation.Environment, d.Baseline.RecordedAt))
			}
		case api.ReleaseDiffInferredFromHistory:
			lines = append(lines, "Baseline inferred from history")
		case api.ReleaseDiffExplicitPair:
			lines = append(lines, "Baseline selected by you")
		}
	}
	if d.Code.Changed {
		line := fmt.Sprintf("Code: %s → %s", orDash(shortCommit(d.Code.FromCommit)), orDash(shortCommit(d.Code.ToCommit)))
		if d.Code.ImageChanged {
			line += " (new image)"
		}
		lines = append(lines, line)
		if d.Code.CompareURL != "" {
			lines = append(lines, "  "+d.Code.CompareURL)
		}
	}
	lines = append(lines, releaseDiffContractLines(d.APIContract)...)
	lines = append(lines, releaseDiffRoutePolicyLines(d.RoutePolicy)...)
	lines = append(lines, releaseDiffFeatureFlagLines(d.FeatureFlags)...)
	if !d.Config.Known {
		lines = append(lines, "Config: unknown ("+d.Config.Note+")")
	}
	if d.Config.FromEvidence != nil && d.Config.ToEvidence != nil {
		lines = append(lines, fmt.Sprintf("Config evidence: baseline %s · target %s",
			releaseConfigEvidenceLabel(d.Config.FromEvidence.Source), releaseConfigEvidenceLabel(d.Config.ToEvidence.Source)))
	}
	lines = append(lines, releaseDiffKeyLines(d.Config)...)
	if !d.Dependencies.Known {
		lines = append(lines, "Packages: unknown ("+d.Dependencies.Note+")")
	}
	lines = append(lines, releaseDiffPackageLines(d.Dependencies)...)
	if d.Dependencies.Truncated {
		lines = append(lines, fmt.Sprintf("Packages: lists cut at %d; use --json for what was returned", api.ReleaseDiffPackagesMax))
	}
	for _, f := range d.Runtime {
		lines = append(lines, fmt.Sprintf("Setting %s: %s → %s", f.Field, orDash(f.From), orDash(f.To)))
	}
	return append(lines, database...)
}

func retainedEvidenceLabel(section string) string {
	switch section {
	case "dependencies":
		return "packages"
	case "api_contract":
		return "API contract"
	case "route_policy":
		return "gateway policy"
	case "database":
		return "release command comparison"
	case "bindings":
		return "PostgreSQL bindings"
	case "config":
		return "configuration"
	default:
		return strings.ReplaceAll(section, "_", " ")
	}
}

func releaseDiffContractLines(contract *api.ReleaseDiffAPIContract) []string {
	if contract == nil {
		return nil
	}
	if contract.Status == api.ReleaseDiffContractUnavailable {
		return []string{"API contract: comparison unavailable"}
	}
	if contract.Status == api.ReleaseDiffContractComplete && contract.BreakingCount+contract.AdditionCount == 0 {
		return []string{"API contract: no changes found"}
	}
	lines := []string{fmt.Sprintf("API contract: %d breaking, %d compatible additions, %d unclassified", contract.BreakingCount, contract.AdditionCount, contract.UnknownCount)}
	if contract.Status == api.ReleaseDiffContractPartial {
		lines = append(lines, "  Comparison incomplete")
	}
	if contract.Truncated {
		shown := len(contract.Breaking) + len(contract.Additions) + len(contract.Unknowns)
		total := contract.BreakingCount + contract.AdditionCount + contract.UnknownCount
		lines = append(lines, fmt.Sprintf("  Showing %d of %d findings", shown, total))
	}
	for _, group := range []struct {
		label    string
		findings []api.ReleaseDiffContractFinding
	}{
		{label: "Breaking", findings: contract.Breaking},
		{label: "Compatible addition", findings: contract.Additions},
		{label: "Unclassified", findings: contract.Unknowns},
	} {
		for _, change := range group.findings {
			line := "  " + group.label
			if operation := strings.TrimSpace(change.Method + " " + change.Path); operation != "" {
				line += " " + operation
			}
			line += " · " + strings.ReplaceAll(change.Kind, "_", " ")
			if change.ResponseStatus != "" {
				line += " · HTTP " + change.ResponseStatus
			}
			if change.MediaType != "" {
				line += " · " + change.MediaType
			}
			if change.Location != "" && change.Location != change.MediaType {
				line += " · " + change.Location
			}
			if change.Side != "" {
				line += " · " + change.Side
			}
			if change.Before != nil && change.After != nil {
				line += fmt.Sprintf(" · %v → %v", change.Before, change.After)
			}
			lines = append(lines, line)
		}
	}
	return lines
}

func releaseDiffRoutePolicyLines(policy *api.ReleaseDiffRoutePolicy) []string {
	if policy == nil {
		return nil
	}
	switch policy.Status {
	case api.ReleaseDiffRoutePolicyUnavailable:
		return []string{"Gateway policy: historical policy unavailable"}
	case api.ReleaseDiffRoutePolicyComplete:
		if policy.ChangeCount == 0 {
			return []string{"Gateway policy: no policy changes"}
		}
	}
	lines := []string{fmt.Sprintf("Gateway policy: %d changed rule%s", policy.ChangeCount, pluralOne(policy.ChangeCount))}
	if policy.UnknownCount > 0 {
		lines = append(lines, fmt.Sprintf("  Comparison incomplete for %d rules", policy.UnknownCount))
	}
	for _, change := range policy.Changes {
		rule := change.After
		if rule == nil {
			rule = change.Before
		}
		if rule == nil {
			continue
		}
		methods, path := strings.Join(rule.MatchMethods, ", "), rule.MatchPath
		if path == "" {
			path = "all paths"
		}
		line := fmt.Sprintf("  %s %s · %s", change.Change, rule.Kind, strings.TrimSpace(methods+" "+path))
		if len(change.ChangedFields) > 0 {
			line += " · " + strings.ReplaceAll(strings.Join(change.ChangedFields, ", "), "_", " ")
		}
		if a, b := change.Before, change.After; a != nil && b != nil {
			if a.Enabled != b.Enabled {
				if b.Enabled {
					line += " · enabled"
				} else {
					line += " · disabled"
				}
			}
			if a.Priority != b.Priority {
				line += fmt.Sprintf(" · priority %d → %d", a.Priority, b.Priority)
			}
			if a.RequestsPerSecond != nil && b.RequestsPerSecond != nil && *a.RequestsPerSecond != *b.RequestsPerSecond {
				line += fmt.Sprintf(" · %g → %g requests/sec", *a.RequestsPerSecond, *b.RequestsPerSecond)
			}
		}
		lines = append(lines, line)
	}
	if policy.Truncated {
		lines = append(lines, fmt.Sprintf("  Showing the first %d changes", api.ReleaseDiffRoutePolicyChangesMax))
	}
	return lines
}

func releaseDiffFeatureFlagLines(diff *api.ReleaseDiffFeatureFlags) []string {
	if diff == nil {
		return nil
	}
	evidence := func(side api.ReleaseDiffFeatureFlagEvidence) string {
		if side.Version == nil {
			return "unavailable"
		}
		return fmt.Sprintf("bundle %d at %s", *side.Version, side.CapturedAt)
	}
	lines := []string{"Feature flags: baseline " + evidence(diff.Baseline) + " · target " + evidence(diff.Target)}
	if diff.Status == api.ReleaseDiffFeatureFlagsUnavailable {
		return append(lines, "  Historical flag configuration unavailable")
	}
	if diff.ChangeCount == 0 && !diff.EnvironmentSettingsChanged {
		return append(lines, "  No flag changes")
	}
	if diff.EnvironmentSettingsChanged {
		lines = append(lines, "  Environment flag settings changed")
	}
	for _, change := range diff.Changes {
		line := "  " + change.Key + " · " + change.Change
		if len(change.ChangedFields) > 0 {
			line += " · " + strings.Join(change.ChangedFields, ", ")
		}
		if old, next := change.Before, change.After; old != nil && next != nil && old.BooleanDefault != nil &&
			next.BooleanDefault != nil && *old.BooleanDefault != *next.BooleanDefault {
			line += fmt.Sprintf(" · default %t → %t", *old.BooleanDefault, *next.BooleanDefault)
		}
		lines = append(lines, line)
		for _, rollout := range change.Rollouts {
			rule := fmt.Sprintf("rule %d", rollout.TargetRule)
			if rollout.BaselineRule != rollout.TargetRule {
				rule = fmt.Sprintf("rule %d → %d", rollout.BaselineRule, rollout.TargetRule)
			}
			lines = append(lines, fmt.Sprintf("    %s rollout %g%% → %g%%", rule,
				float64(rollout.BaselineBasisPoints)/100, float64(rollout.TargetBasisPoints)/100))
		}
	}
	if diff.Truncated {
		lines = append(lines, fmt.Sprintf("  Showing %d of %d flag changes", len(diff.Changes), diff.ChangeCount))
	}
	return lines
}

func releaseDiffBindingLines(d api.ReleaseDiff) []string {
	if d.Bindings == nil {
		return nil
	}
	var lines []string
	for _, group := range []struct {
		label string
		diff  api.ReleaseDiffPostgresBindings
	}{
		{"Runtime PostgreSQL bindings", d.Bindings.Runtime},
		{"Migration PostgreSQL bindings", d.Bindings.Migration},
	} {
		lines = append(lines, group.label)
		if d.From != nil && !group.diff.FromKnown {
			lines = append(lines, "  Baseline binding unknown")
		}
		if !group.diff.ToKnown {
			lines = append(lines, "  Target binding unknown")
		}
		if group.diff.ToKnown && len(group.diff.Items) == 0 {
			lines = append(lines, "  No recorded target bindings")
		}
		for _, item := range group.diff.Items {
			from, to := postgresBindingLabel(item.From), postgresBindingLabel(item.To)
			line := "  " + item.Key + " "
			switch item.Change {
			case "unchanged":
				line += to + " (unchanged)"
			case "unknown":
				line += from + " → " + to
			default:
				line += from + " → " + to + " (" + item.Change + ")"
			}
			switch item.CredentialChange {
			case "rotated":
				line += " · credentials rotated"
			case "replaced":
				line += " · credentials replaced"
			}
			lines = append(lines, line)
		}
	}
	return lines
}

func postgresBindingLabel(ref *api.ReleaseDiffPostgresRef) string {
	if ref == nil {
		return "—"
	}
	name := ref.DatabaseName
	if name == "" {
		name = ref.DatabaseID
	}
	return name + " (" + strings.ReplaceAll(ref.Access, "_", " ") + ")"
}

func releaseDiffDatabaseLines(d api.ReleaseDiff) []string {
	db := d.Database
	if db.FromReleaseCommand == "" && db.ToReleaseCommand == "" {
		return nil
	}
	var lines []string
	switch {
	case d.From == nil:
		lines = append(lines, "Release command: "+db.ToReleaseCommand)
	case db.Changed:
		lines = append(lines, fmt.Sprintf("Release command: %s → %s", orDash(db.FromReleaseCommand), orDash(db.ToReleaseCommand)))
	case db.FromRun != nil || db.ToRun != nil:
		line := "Command unchanged"
		if db.ToRun != nil && (db.ToRun.Status == api.ReleaseDiffRunFailed || db.ToRun.Status == api.ReleaseDiffRunTimedOut) {
			line += " · " + releaseDiffRef(d.To) + " release task " + releaseDiffRunLabel(db.ToRun.Status)
		}
		lines = append(lines, line)
	}
	if d.From != nil && db.FromRun != nil {
		lines = append(lines, releaseDiffRunLine("Baseline "+releaseDiffRef(*d.From), *db.FromRun))
	}
	if db.ToRun != nil {
		lines = append(lines, releaseDiffRunLine("Target "+releaseDiffRef(d.To), *db.ToRun))
	}
	return lines
}

func releaseDiffRef(side api.ReleaseDiffSide) string {
	if side.Revision > 0 {
		return fmt.Sprintf("v%d", side.Revision)
	}
	return side.DeploymentID
}

func releaseDiffRunLine(side string, run api.ReleaseDiffDatabaseRun) string {
	line := side + " · " + releaseDiffRunLabel(run.Status)
	if run.StartedAt != "" {
		line += " · started " + run.StartedAt
	}
	if run.FinishedAt != "" {
		line += " · finished " + run.FinishedAt
	}
	return line
}

func releaseDiffRunLabel(status api.ReleaseDiffDatabaseRunStatus) string {
	switch status {
	case api.ReleaseDiffRunNotConfigured:
		return "no release command"
	case api.ReleaseDiffRunNotRun:
		return "did not run"
	case api.ReleaseDiffRunPending:
		return "waiting to run"
	case api.ReleaseDiffRunUnavailable:
		return "run evidence unavailable"
	case api.ReleaseDiffRunRestoring:
		return "starting"
	case api.ReleaseDiffRunTimedOut:
		return "timed out"
	default:
		return string(status)
	}
}

func releaseConfigEvidenceLabel(source api.ReleaseDiffConfigEvidenceSource) string {
	switch source {
	case api.ReleaseDiffConfigRecorded:
		return "recorded at startup"
	case api.ReleaseDiffConfigInferred:
		return "inferred from app config history"
	default:
		return "unavailable"
	}
}

func releaseConfigKeyText(key api.ReleaseDiffKey) string {
	origin := func(source api.ReleaseDiffConfigOrigin) string {
		switch source {
		case api.ReleaseDiffAppConfig:
			return "app"
		case api.ReleaseDiffProjectEnvironmentConfig:
			return "project environment"
		default:
			return ""
		}
	}
	from, to := origin(key.FromOrigin), origin(key.ToOrigin)
	label := to
	if to == "" {
		label = from
	} else if from != "" && from != to {
		label = from + " → " + to
	}
	line := key.Key + " " + key.Change
	if label != "" {
		line += " (" + label + ")"
	}
	return line
}

func releaseDiffKeyLines(config api.ReleaseDiffConfig) []string {
	var lines []string
	for _, k := range config.Variables {
		lines = append(lines, "Variable "+releaseConfigKeyText(k))
	}
	for _, k := range config.Secrets {
		lines = append(lines, "Secret "+releaseConfigKeyText(k))
	}
	return lines
}

func releaseDiffPackageLines(dependencies api.ReleaseDiffDependencies) []string {
	var lines []string
	for _, p := range dependencies.Changed {
		lines = append(lines, fmt.Sprintf("Package %s %s → %s", p.Name, p.From, p.To))
	}
	for _, p := range dependencies.Added {
		lines = append(lines, fmt.Sprintf("Package %s added (%s)", p.Name, p.To))
	}
	for _, p := range dependencies.Removed {
		lines = append(lines, fmt.Sprintf("Package %s removed (was %s)", p.Name, p.From))
	}
	return lines
}

func shortCommit(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}
