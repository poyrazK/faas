package main

import (
	"context"
	"flag"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func cmdProjectReleaseActivationDiff(args []string) int {
	fs := newFlagSet("projects-environments-release-sets-diff", flag.ContinueOnError)
	activation := fs.String("activation", "list", "activation UUID or list")
	against := fs.String("against-activation", "", "earlier activation UUID to use as the baseline")
	org := fs.String("org", "", "organization slug")
	limit := fs.Int("limit", api.ProjectReleaseSetPageDefault, "history page size")
	before := fs.String("before", "", "opaque cursor for older history or intervening activations")
	impact := fs.Bool("impact", false, "review observed breaking API changes, PostgreSQL switches, and release task failures")
	impactTimeline := fs.Bool("impact-timeline", false, "review recorded impact at each activation in the selected interval")
	flagBefore := fs.String("flag-before", "", "older flag publications before this version")
	gatewayBefore := fs.String("gateway-before", "", "opaque cursor for older gateway policy edits")
	configBefore := fs.String("config-before", "", "older environment configuration publications before this version")
	sealedBefore := fs.String("sealed-before", "", "opaque cursor for older sealed variable changes")
	changeTimeline := fs.Bool("change-timeline", false, "review all recorded changes in time order")
	sinceActivation := fs.Bool("since-activation", false, "review recorded changes since the active activation")
	changeThrough := fs.String("change-through", "", "reuse the cutoff returned by a changes-since-activation review")
	changeKind := fs.String("change-kind", "", "filter to activation, config, flag, gateway, sealed, or workload_config")
	changeBefore := fs.String("change-before", "", "opaque cursor for older changes")
	flags, positional := splitArgsForFlags(args, "impact", "impact-timeline", "change-timeline", "since-activation")
	if err := fs.Parse(flags); err != nil || rejectUnexpectedFlagArgs(fs) || len(positional) != 2 ||
		!api.ValidProjectSlug(positional[0]) || !api.ValidProjectEnvironmentSlug(positional[1]) {
		PrintUsage(osStderr, "Usage: gregale environment release-sets diff <project> <environment> [--activation <UUID|list>] [--against-activation <UUID>] [--impact] [--impact-timeline] [--change-timeline | --since-activation] [--change-kind <kind>] [--change-before <cursor>] [--change-through <timestamp>] [--org <slug>] [--before <cursor>] [--flag-before <version>] [--gateway-before <cursor>] [--config-before <version>] [--sealed-before <cursor>] [--limit <N>]", "projects environments")
		return 1
	}
	selection := strings.TrimSpace(*activation)
	baselineID := strings.TrimSpace(*against)
	if *impactTimeline && (selection == "list" || baselineID == "") {
		return printErr("Choose an activation pair", fmt.Errorf("--impact-timeline requires --activation and --against-activation"))
	}
	var flagCursor int64
	if *flagBefore != "" {
		var err error
		flagCursor, err = strconv.ParseInt(*flagBefore, 10, 64)
		if err != nil || flagCursor <= 0 {
			return printErr("Invalid flag version", fmt.Errorf("--flag-before must be a positive flag version"))
		}
		if !*impactTimeline || *before != "" {
			return printErr("Invalid flag continuation", fmt.Errorf("--flag-before requires --impact-timeline and cannot be combined with --before"))
		}
	}
	gatewayCursor := strings.TrimSpace(*gatewayBefore)
	if gatewayCursor != "" && (!*impactTimeline || *before != "" || flagCursor != 0) {
		return printErr("Invalid gateway continuation", fmt.Errorf("--gateway-before requires --impact-timeline and cannot be combined with another cursor"))
	}
	var configCursor int64
	if raw := strings.TrimSpace(*configBefore); raw != "" {
		var err error
		configCursor, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || configCursor <= 0 {
			return printErr("Invalid configuration version", fmt.Errorf("--config-before must be a positive configuration version"))
		}
		if !*impactTimeline || *before != "" || flagCursor != 0 || gatewayCursor != "" {
			return printErr("Invalid configuration continuation", fmt.Errorf("--config-before requires --impact-timeline and cannot be combined with another cursor"))
		}
	}
	sealedCursor := strings.TrimSpace(*sealedBefore)
	if sealedCursor != "" && (!*impactTimeline || *before != "" || flagCursor != 0 || gatewayCursor != "" || configCursor != 0) {
		return printErr("Invalid sealed variable continuation", fmt.Errorf("--sealed-before requires --impact-timeline and cannot be combined with another cursor"))
	}
	kind := api.ProjectReleaseChangeKind(strings.TrimSpace(*changeKind))
	changeCursor := strings.TrimSpace(*changeBefore)
	var through time.Time
	if raw := strings.TrimSpace(*changeThrough); raw != "" {
		var err error
		through, err = time.Parse(time.RFC3339Nano, raw)
		if !*sinceActivation || err != nil || through.IsZero() {
			return printErr("Invalid cutoff", fmt.Errorf("--change-through requires --since-activation and an RFC3339 timestamp"))
		}
	}
	if *sinceActivation {
		if baselineID != "" || *impact || *impactTimeline || *before != "" {
			return printErr("Invalid activation window", fmt.Errorf("--since-activation uses a single activation"))
		}
		if kind == api.ProjectReleaseChangeActivation {
			return printErr("Invalid change kind", fmt.Errorf("--since-activation supports config, flag, gateway, sealed, and workload_config changes"))
		}
		if selection == "list" && (changeCursor != "" || !through.IsZero()) {
			return printErr("Choose an activation", fmt.Errorf("reuse the original --activation UUID when continuing a window"))
		}
		*changeTimeline = true
	}
	if !*sinceActivation && kind == api.ProjectReleaseChangeWorkloadConfig {
		return printErr("Invalid change kind", fmt.Errorf("workload_config requires --since-activation"))
	}
	if !*changeTimeline && (kind != "" || changeCursor != "") {
		return printErr("Choose the change timeline", fmt.Errorf("--change-kind and --change-before require --change-timeline"))
	}
	if kind != "" && !kind.Valid() {
		return printErr("Invalid change kind", fmt.Errorf("choose activation, config, flag, gateway, sealed, or workload_config"))
	}
	if *changeTimeline && !*sinceActivation && (selection == "list" || baselineID == "" || *before != "" ||
		flagCursor != 0 || configCursor != 0 || gatewayCursor != "" || sealedCursor != "") {
		return printErr("Invalid change timeline", fmt.Errorf("--change-timeline requires an activation pair and cannot be combined with a source cursor"))
	}
	if *impact && selection == "list" {
		return printErr("Choose a target activation", fmt.Errorf("--impact requires --activation <UUID>"))
	}
	if baselineID != "" {
		if selection == "list" {
			return printErr("Choose a target activation", fmt.Errorf("--against-activation requires --activation <UUID>"))
		}
		baseline, err := uuid.Parse(baselineID)
		if err != nil {
			return printErr("Invalid baseline activation", fmt.Errorf("--against-activation must be a UUID"))
		}
		baselineID = baseline.String()
	}
	if selection != "list" {
		id, err := uuid.Parse(selection)
		if err != nil {
			return printErr("Invalid activation", fmt.Errorf("choose an activation UUID or list"))
		}
		listOptions := false
		fs.Visit(func(f *flag.Flag) {
			listOptions = listOptions || f.Name == "limit" || f.Name == "before" && baselineID == ""
		})
		if listOptions {
			return printErr("Invalid activation selection", fmt.Errorf("--limit applies to history and --before pages history or an activation pair"))
		}
		selection = id.String()
		if selection == baselineID {
			return printErr("Choose different activations", fmt.Errorf("the baseline and target activation IDs must differ"))
		}
	}
	if *limit < 1 || *limit > api.ProjectReleaseSetPageMax {
		return printErr("Invalid page size", fmt.Errorf("limit must be between 1 and %d", api.ProjectReleaseSetPageMax))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	project, environment := positional[0], positional[1]
	if *sinceActivation && selection == "list" {
		var page api.ProjectReleaseActivationPage
		if *org == "" {
			page, err = client.ListProjectReleaseActivations(ctx, project, environment, "", 1)
		} else {
			page, err = client.ListOrgProjectReleaseActivations(ctx, *org, project, environment, "", 1)
		}
		if err != nil {
			return printErr("Could not list project activations", err)
		}
		if len(page.Items) == 0 {
			return printErr("No recorded activations", fmt.Errorf("activate a release to review its subsequent changes"))
		}
		selection = page.Items[0].ID
	}
	if selection == "list" {
		var page api.ProjectReleaseActivationPage
		if *org == "" {
			page, err = client.ListProjectReleaseActivations(ctx, project, environment, *before, *limit)
		} else {
			page, err = client.ListOrgProjectReleaseActivations(ctx, *org, project, environment, *before, *limit)
		}
		if err != nil {
			return printErr("Could not list project activations", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(page))
		}
		if len(page.Items) == 0 {
			_, _ = fmt.Fprintln(osStdout, "No recorded activations on this page.")
			return 0
		}
		_, _ = fmt.Fprintf(osStdout, "Release activations for %s/%s\n", project, environment)
		for _, event := range page.Items {
			_, _ = fmt.Fprintln(osStdout, projectActivationLine(event))
		}
		if page.NextBefore != "" {
			_, _ = fmt.Fprintln(osStdout, "Next page --before "+page.NextBefore)
		}
		return 0
	}
	options := api.ProjectReleaseActivationDiffOptions{
		AgainstActivation: baselineID, InterveningBefore: *before, Impact: *impact, ImpactTimeline: *impactTimeline, FlagBefore: flagCursor, GatewayBefore: gatewayCursor, ConfigBefore: configCursor, SealedBefore: sealedCursor,
		ChangeTimeline: *changeTimeline, ChangeKind: kind, ChangeBefore: changeCursor, SinceActivation: *sinceActivation, ChangeThrough: through,
	}
	var diff api.ProjectReleaseActivationDiff
	if *org == "" {
		diff, err = client.GetProjectReleaseActivationDiffWithOptions(ctx, project, environment, selection, options)
	} else {
		diff, err = client.GetOrgProjectReleaseActivationDiffWithOptions(ctx, *org, project, environment, selection, options)
	}
	if err != nil {
		return printErr("Could not compare project activation", err)
	}
	if baselineID != "" && (diff.Activation.ID != selection || diff.AgainstActivation == nil || diff.AgainstActivation.ID != baselineID) {
		return printErr("Could not verify activation pair", fmt.Errorf("the response does not match the selected activations"))
	}
	if *impact && (diff.Impact == nil || diff.Activation.ID != selection || diff.Project != project || diff.Environment != environment ||
		baselineID == "" && diff.AgainstActivation != nil) {
		return printErr("Could not verify impact review", fmt.Errorf("the response has no review evidence for the selected activations"))
	}
	if *impactTimeline && !*changeTimeline && (diff.ImpactTimeline == nil || diff.Project != project || diff.Environment != environment) {
		return printErr("Could not verify activation timeline review", fmt.Errorf("the response has no timeline review for the selected activations"))
	}
	if flagCursor > 0 && diff.ImpactTimeline.FlagPublications == nil {
		return printErr("Could not verify flag history", fmt.Errorf("the response has no flag publications for the selected activations"))
	}
	if gatewayCursor != "" && diff.ImpactTimeline.GatewayEdits == nil {
		return printErr("Could not verify gateway history", fmt.Errorf("the response has no gateway edits for the selected activations"))
	}
	if configCursor > 0 && diff.ImpactTimeline.ConfigPublications == nil {
		return printErr("Could not verify environment configuration history", fmt.Errorf("the response has no configuration publications for the selected activations"))
	}
	if sealedCursor != "" && diff.ImpactTimeline.SealedVariableChanges == nil {
		return printErr("Could not verify sealed variable history", fmt.Errorf("the response has no sealed variable changes for the selected activations"))
	}
	if *changeTimeline && (diff.ChangeTimeline == nil || diff.Project != project || diff.Environment != environment) {
		return printErr("Could not verify change timeline", fmt.Errorf("the response has no unified timeline for the selected activations"))
	}
	if *sinceActivation && (diff.Activation.ID != selection || diff.AgainstActivation != nil || diff.ChangeTimeline.Through == nil ||
		!through.IsZero() && !diff.ChangeTimeline.Through.Equal(through)) {
		return printErr("Could not verify the change window", fmt.Errorf("the response does not match the selected activation and cutoff"))
	}
	if jsonOutput {
		return jsonOut(writeJSON(diff))
	}
	if *changeTimeline {
		printProjectReleaseChangeTimeline(diff.ChangeTimeline, diff.Activation.ID, kind)
		return 0
	}
	if flagCursor > 0 {
		printProjectReleaseFlagPublications(diff.ImpactTimeline.FlagPublications)
		return 0
	}
	if gatewayCursor != "" {
		printProjectReleaseGatewayEdits(diff.ImpactTimeline.GatewayEdits)
		return 0
	}
	if configCursor > 0 {
		printProjectReleaseConfigPublications(diff.ImpactTimeline.ConfigPublications)
		return 0
	}
	if sealedCursor != "" {
		printProjectReleaseSealedVariableChanges(diff.ImpactTimeline.SealedVariableChanges)
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "%s/%s · %s\n", diff.Project, diff.Environment, projectActivationLine(diff.Activation))
	if diff.AgainstActivation != nil {
		_, _ = fmt.Fprintln(osStdout, "Baseline · "+projectActivationLine(*diff.AgainstActivation))
	} else if diff.Activation.PreviousReleaseID != "" {
		_, _ = fmt.Fprintln(osStdout, "Previous graph "+diff.Activation.PreviousReleaseID)
	}
	if diff.Membership == api.ProjectActivationMembershipPartial {
		if diff.AgainstActivation != nil {
			_, _ = fmt.Fprintln(osStdout, "Membership coverage is partial. Showing workloads with evidence at both activations.")
		} else {
			_, _ = fmt.Fprintln(osStdout, "Membership coverage is partial. Showing recorded workload switches.")
		}
	}
	if len(diff.Workloads) == 0 {
		if diff.AgainstActivation != nil {
			_, _ = fmt.Fprintln(osStdout, "No verified net workload changes.")
		} else {
			_, _ = fmt.Fprintln(osStdout, "No verified workload changes.")
		}
	}
	printProjectActivationWorkloadChanges(diff.Workloads, diff.Activation.ID, diff.AgainstActivation != nil)
	if diff.Impact != nil {
		_, _ = fmt.Fprintln(osStdout, "Changes to review")
		printProjectReleaseImpact(diff.Impact, diff.Workloads)
	}
	for _, line := range releaseDiffFeatureFlagLines(diff.FeatureFlags) {
		_, _ = fmt.Fprintln(osStdout, line)
	}
	if config := diff.EnvironmentConfig; config != nil {
		_, _ = fmt.Fprintf(osStdout, "Published environment configuration · Evidence %s\n", projectImpactEvidenceLabel(config.Coverage))
		if config.Baseline != nil && config.Target != nil {
			_, _ = fmt.Fprintf(osStdout, "  Version %d → %d\n", config.Baseline.Version, config.Target.Version)
		}
		printProjectReleaseConfigChanges(config.Changes, config.Coverage)
	}
	if diff.UnchangedCount != nil {
		label := "unchanged"
		if diff.AgainstActivation != nil {
			label = "unchanged at the endpoints"
		}
		_, _ = fmt.Fprintf(osStdout, "%d %s\n", *diff.UnchangedCount, label)
	}
	for _, row := range diff.RestoredWorkloads {
		name := row.AppSlug
		if name == "" {
			name = row.AppID
		}
		_, _ = fmt.Fprintf(osStdout, "%s · Back at baseline · %s\n", name, projectActivationRevision(&row.Release))
	}
	if diff.ImpactTimeline != nil {
		printProjectReleaseImpactTimeline(diff.ImpactTimeline)
	} else if page := diff.Intervening; page != nil {
		_, _ = fmt.Fprintln(osStdout, "Intervening activations")
		if len(page.Items) == 0 {
			_, _ = fmt.Fprintln(osStdout, "No intervening activations on this page.")
		}
		for _, event := range page.Items {
			_, _ = fmt.Fprintln(osStdout, "  "+projectActivationLine(event))
		}
		if page.NextBefore != "" {
			_, _ = fmt.Fprintln(osStdout, "Older intervening activations --before "+page.NextBefore)
		}
	}
	return 0
}

func printProjectActivationWorkloadChanges(rows []api.ProjectReleaseActivationChange, activationID string, explicitPair bool) {
	for _, row := range rows {
		name := row.AppSlug
		if name == "" {
			name = row.AppID
		}
		_, _ = fmt.Fprintf(osStdout, "%s · %s · %s → %s\n", name, row.Change, projectActivationRevision(row.From), projectActivationRevision(row.To))
		if row.DiffAvailable && row.To != nil {
			if explicitPair && row.From != nil {
				_, _ = fmt.Fprintf(osStdout, "  gregale release diff %s --against %s\n", row.To.DeploymentID, row.From.DeploymentID)
			} else {
				_, _ = fmt.Fprintf(osStdout, "  gregale release diff %s --activation %s\n", row.To.DeploymentID, activationID)
			}
		} else if explicitPair && row.From != nil && row.To != nil {
			_, _ = fmt.Fprintln(osStdout, "  Deployment diff unavailable")
		}
	}
}

func projectActivationLine(event api.ProjectReleaseActivation) string {
	kind := "Activation"
	if event.RollbackSourceReleaseID != "" {
		kind = "Rollback"
	}
	return fmt.Sprintf("%s · %s · %s · graph %s", event.RecordedAt.Format(time.RFC3339Nano), kind, event.ID, event.ReleaseID)
}

func projectActivationRevision(side *api.ReleaseDiffActivationSide) string {
	if side == nil {
		return "—"
	}
	if side.Revision > 0 {
		return fmt.Sprintf("v%d", side.Revision)
	}
	return side.DeploymentID
}
