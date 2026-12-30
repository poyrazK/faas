package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdProjects(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale projects <list|info|update|environments|rm|rollback|preview-secrets|import|export|move|add-app>", "projects")
		return 1
	}
	switch args[0] {
	case "list", "ls":
		return cmdProjectsList(args[1:])
	case "info":
		return cmdProjectsInfo(args[1:])
	case "update":
		return cmdProjectsUpdate(args[1:])
	case "environments", "envs":
		return cmdProjectsEnvironments(args[1:])
	case "rm", "delete":
		return cmdProjectsRemove(args[1:])
	case "rollback":
		return cmdProjectsRollback(args[1:])
	case "destroy":
		return cmdProjectsDestroy(args[1:])
	case "preview-secrets":
		return cmdProjectsPreviewSecrets(args[1:])
	case "import":
		return cmdProjectsImport(args[1:])
	case "export":
		return cmdProjectsExport(args[1:])
	case "move":
		return cmdProjectsMove(args[1:])
	case "add-app":
		return cmdProjectsAddApp(args[1:])
	case subHealth, "wake", subRestart:
		// `project health|wake|restart <project>` is `app <verb> --project`.
		if len(args) < 2 || strings.HasPrefix(args[1], "-") {
			PrintUsage(os.Stderr, "usage: gregale project "+args[0]+" <project> [flags]", "projects")
			return 1
		}
		return cmdAppProject(append([]string{args[0], "--project", args[1]}, args[2:]...))
	default:
		// The command is `project`; `project create` also named the old
		// plural and gave no way to create one (prod 2026-11-19).
		printCommandValidation(os.Stderr, "unknown project subcommand %q\n", args[0])
		if args[0] == "create" || args[0] == "new" {
			_, _ = fmt.Fprintln(os.Stderr, "A project is created by its first deploy: run `gregale deploy --project` in the project's directory.")
		}
		return unknownSubcommandChoices(os.Stderr, "projects", nestedCliCommand("projects"), args[0])
	}
}

func cmdProjectsEnvironments(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale projects environments <list|create|delete|protect|unprotect|change|backup-policy|backup-check|backup-alerts|backup-coverage|backup-refresh|inspect|release-sets|releases|qualify|preflight|history|config|secrets|routes|policies|queues|diff|preview|writer-evidence|promote|status|resume|rollback|abort|recover|recover-migration>", "projects environments")
		return 1
	}
	// FAAS_ENVIRONMENT_BRANCHES_ENABLED=0 hides branches (envbranch.go); hidden, the verb is unknown.
	if args[0] == "branch" && environmentBranchCLI() {
		return cmdProjectsEnvironmentBranch(args[1:])
	}
	switch args[0] {
	case "list", "ls":
		return cmdProjectsEnvironmentsList(args[1:])
	case "create":
		return cmdProjectsEnvironmentCreate(args[1:])
	case "delete", "rm":
		return cmdProjectsEnvironmentDelete(args[1:])
	case "protect":
		return cmdProjectsEnvironmentProtection(args[1:], true)
	case "unprotect":
		return cmdProjectsEnvironmentProtection(args[1:], false)
	case "backup-policy":
		return cmdProjectsEnvironmentBackupPolicy(args[1:])
	case "backup-check":
		return cmdProjectsEnvironmentBackupCheck(args[1:])
	case "backup-alerts":
		return cmdProjectsEnvironmentBackupAlerts(args[1:])
	case "backup-coverage":
		return cmdProjectsEnvironmentBackupCoverage(args[1:])
	case "backup-refresh":
		return cmdProjectsEnvironmentBackupBatch(args[1:])
	case "change", "changes":
		return cmdProjectsEnvironmentChanges(args[1:])
	case "inspect":
		return cmdProjectsEnvironmentInspect(args[1:])
	case "release-sets":
		return cmdProjectsEnvironmentReleaseSets(args[1:])
	case "releases", "release":
		return cmdProjectsEnvironmentReleases(args[1:])
	case "qualify":
		return cmdProjectsEnvironmentQualify(args[1:])
	case "preflight":
		return cmdProjectsEnvironmentPreflight(args[1:])
	case "history":
		return cmdProjectsEnvironmentHistory(args[1:])
	case "config":
		return cmdProjectsEnvironmentConfig(args[1:])
	case "secrets":
		return cmdProjectsEnvironmentSecrets(args[1:])
	case "env":
		return cmdEnvironmentEnv(args[1:])
	case "routes":
		return cmdProjectsEnvironmentRoutes(args[1:])
	case "policies":
		return cmdProjectsEnvironmentPolicies(args[1:])
	case "queues":
		return cmdProjectsEnvironmentQueues(args[1:])
	case "gitops":
		return cmdProjectsEnvironmentGitOps(args[1:])
	case "diff":
		return cmdProjectsEnvironmentConfigDiff(args[1:])
	case "preview", "promotion-preview":
		return cmdProjectsEnvironmentPromotionPreview(args[1:])
	case "writer-evidence":
		return cmdProjectsEnvironmentWriterEvidence(args[1:])
	case "promote":
		return cmdProjectsEnvironmentPromote(args[1:])
	case "status":
		return cmdProjectsEnvironmentPromotionStatus(args[1:])
	case "abort", "recover":
		return cmdProjectsEnvironmentControl(args[0], args[1:])
	case "recover-migration":
		return cmdProjectsEnvironmentRecoverMigration(args[1:])
	case "resume":
		return cmdProjectsEnvironmentPromotionResume(args[1:])
	case "rollback":
		return cmdProjectsEnvironmentPromotionRollback(args[1:])
	default:
		return printUnknownSubcommand(os.Stderr, "projects environments", nestedCliCommand("projects", "environments"), args[0])
	}
}

func cmdProjectsEnvironmentQualify(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("projects-environments-qualify", flag.ContinueOnError)
	profile := fs.String("profile", "", "YAML probe profile for every workload in the active release set")
	if err := fs.Parse(flags); err != nil || len(positional) != 2 || !api.ValidProjectSlug(positional[0]) ||
		!api.ValidProjectEnvironmentSlug(positional[1]) || strings.TrimSpace(*profile) == "" {
		PrintUsage(os.Stderr, "usage: gregale environment qualify <project-slug> <environment-slug> --profile <FILE>", "projects environments")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	qualification, err := qualifyProjectEnvironmentWithProfile(context.Background(), client, positional[0], positional[1], strings.TrimSpace(*profile))
	if err != nil {
		return printErr("Could not record environment qualification", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(qualification))
	}
	_, _ = fmt.Fprintf(osStdout, "Qualification %s for %s/%s %s (release set %s; config v%d %s; expires %s)\n",
		qualification.ID, positional[0], positional[1], qualification.Status,
		qualification.ReleaseSetID, qualification.ConfigurationVersion, qualification.ConfigurationHash,
		qualification.ExpiresAt.UTC().Format(time.RFC3339))
	for _, check := range qualification.Checks {
		for _, result := range check.Results {
			outcome := result.Status
			if result.HTTPStatus != nil {
				outcome += fmt.Sprintf(" HTTP %d", *result.HTTPStatus)
			} else if result.ErrorCode != "" {
				outcome += " (" + result.ErrorCode + ")"
			}
			_, _ = fmt.Fprintf(osStdout, "  %-6s %-24s %s\n", check.Name, result.WorkloadSlug, outcome)
		}
	}
	if qualification.Status != "passed" {
		return 1
	}
	return 0
}

func cmdProjectsEnvironmentReleases(args []string) int {
	if len(args) != 2 || !api.ValidProjectSlug(args[0]) || !api.ValidProjectEnvironmentSlug(args[1]) {
		PrintUsage(os.Stderr, "usage: gregale environment releases <project-slug> <environment-slug>", "projects environments")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	releases, err := client.GetProjectEnvironmentReleases(context.Background(), args[0], args[1])
	if err != nil {
		return printErr("Could not load environment releases", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(releases))
	}
	_, _ = fmt.Fprintf(osStdout, "Environment releases %s/%s\n%-24s %-14s %-36s %-18s %-18s %s\n", releases.ProjectSlug, releases.Environment, "WORKLOAD", "STATUS", "DEPLOYMENT", "BUILD", "COMMIT", "URL")
	for _, workload := range releases.Workloads {
		_, _ = fmt.Fprintf(osStdout, "%-24s %-14s %-36s %-18s %-18s %s\n", workload.WorkloadSlug, workload.Status, workload.DeploymentID, workload.BuildID, workload.CommitSHA, workload.URL)
	}
	return 0
}

func cmdProjectsEnvironmentHistory(args []string) int {
	flags, positional := splitArgsForFlags(args, "all", "postgres")
	fs := newFlagSet("projects-environments-history", flag.ContinueOnError)
	from := fs.String("from", "", "source environment filter")
	status := fs.String("status", "", "promotion status filter: running|succeeded|failed")
	before := fs.String("before", "", "opaque cursor from a previous page")
	fs.StringVar(before, "cursor", "", "alias for --before")
	all := fs.Bool("all", false, "walk every page using --limit and --cursor")
	withPostgres := fs.Bool("postgres", false, "include PostgreSQL captures, saved timelines, and regression notifications")
	limit := fs.Int("limit", 50, "page size (1-100)")
	if err := fs.Parse(flags); err != nil || len(positional) != 2 || rejectUnexpectedFlagArgs(fs) || !api.ValidProjectSlug(positional[0]) || !api.ValidProjectEnvironmentSlug(positional[1]) {
		PrintUsage(os.Stderr, "usage: gregale environment history <project-slug> <environment-slug> [--from <environment>] [--status running|succeeded|failed] [--cursor <CURSOR>] [--all] [--limit <N>] [--postgres]", "projects environments")
		return 1
	}
	if *from != "" && !api.ValidProjectEnvironmentSlug(*from) {
		return printErr("Invalid source environment", fmt.Errorf("--from must be a lowercase project environment slug"))
	}
	if *status != "" && *status != "running" && *status != "succeeded" && *status != "failed" {
		return printErr("Invalid promotion status", fmt.Errorf("--status must be running, succeeded, or failed"))
	}
	if *limit < 1 || *limit > 100 {
		return printErr("Invalid history limit", fmt.Errorf("--limit must be between 1 and 100"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var history api.ProjectEnvironmentPromotionListResponse
	items, next, err := collectListPages(context.Background(), *before, *all, func(ctx context.Context, cursor string) ([]api.ProjectEnvironmentPromotionSummaryResponse, string, error) {
		current, err := client.ListProjectEnvironmentPromotionsWithOptions(ctx, positional[0], positional[1], api.ProjectEnvironmentPromotionHistoryOptions{
			Before: cursor, Limit: *limit, SourceEnvironment: *from, Status: *status, IncludePostgres: *withPostgres,
		})
		if err == nil && *withPostgres {
			for _, item := range current.Items {
				if item.PostgresCapture == nil {
					return nil, "", api.ErrCapacity("this API did not return PostgreSQL promotion capture history")
				}
			}
		}
		return current.Items, current.NextBefore, err
	})
	history.Items, history.NextBefore = items, next
	if err != nil {
		return printErr("Could not load promotion history", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			api.ProjectEnvironmentPromotionListResponse
			NextCursor string `json:"next_cursor,omitempty"`
		}{history, next}))
	}
	if *withPostgres {
		renderPostgresEnvironmentHistory(positional[0], positional[1], client.ProjectOrganization(), history.Items)
	} else {
		_, _ = fmt.Fprintf(osStdout, "Promotion history %s/%s\n%-36s %-12s %-16s %-16s %-10s %s\n", positional[0], positional[1], "PROMOTION", "STATUS", "FROM", "TO", "CONFIG", "CREATED")
		for _, promotion := range history.Items {
			configSync := "target"
			if promotion.SyncConfig {
				configSync = "synced"
			}
			_, _ = fmt.Fprintf(osStdout, "%-36s %-12s %-16s %-16s %-10s %s\n", promotion.PromotionID, promotion.Status, promotion.FromEnvironment, promotion.ToEnvironment, configSync, promotion.CreatedAt)
		}
	}
	if history.NextBefore != "" {
		_, _ = fmt.Fprintf(osStdout, "next page: gregale environment history %s %s --cursor '%s' --limit %d", positional[0], positional[1], strings.ReplaceAll(history.NextBefore, "'", "'\"'\"'"), *limit)
		if *from != "" {
			_, _ = fmt.Fprintf(osStdout, " --from %s", *from)
		}
		if *status != "" {
			_, _ = fmt.Fprintf(osStdout, " --status %s", *status)
		}
		if *withPostgres {
			_, _ = fmt.Fprint(osStdout, " --postgres")
		}
		_, _ = fmt.Fprintln(osStdout)
	}
	return 0
}

func renderPostgresEnvironmentHistory(project, environment, org string, items []api.ProjectEnvironmentPromotionSummaryResponse) {
	_, _ = fmt.Fprintf(osStdout, "PostgreSQL promotion history %s/%s\n", project, environment)
	table := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "PROMOTION\tSTATUS\tCAPTURE\tCOMPARISON\tREASON\tNOTIFICATION\tTIMELINE\tCREATED")
	for _, promotion := range items {
		capture := promotion.PostgresCapture
		comparison := capture.ComparisonOutcome
		if comparison == "" {
			comparison = "—"
		}
		notification := "—"
		if capture.RegressionNotification != nil {
			notification = capture.RegressionNotification.Status
		}
		timeline := "—"
		if capture.SavedTimeline != nil {
			timeline = capture.SavedTimeline.Snapshot.Status
		}
		_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			promotion.PromotionID, promotion.Status, capture.Status, comparison, capture.Code, notification, timeline, promotion.CreatedAt)
	}
	_ = table.Flush()
	for _, promotion := range items {
		timeline := promotion.PostgresCapture.SavedTimeline
		if timeline == nil || timeline.FollowUp == nil {
			continue
		}
		target := timeline.FollowUp.Arguments
		var args []string
		if org != "" {
			args = append(args, "--org", org)
		}
		args = append(args, "postgres", "promotion-capture", "timeline", target.PromotionID,
			"--project", target.Project, "--scope", target.Environment, "--saved")
		if target.ByBinding {
			args = append(args, "--by-binding")
		}
		_, _ = fmt.Fprint(osStdout, "\nSaved timeline ", promotion.PromotionID)
		if timeline.Snapshot.SavedAt != nil {
			_, _ = fmt.Fprint(osStdout, "  saved ", timeline.Snapshot.SavedAt.Format(time.RFC3339))
		}
		if timeline.Snapshot.ExpiresAt != nil {
			_, _ = fmt.Fprint(osStdout, "  expires ", timeline.Snapshot.ExpiresAt.Format(time.RFC3339))
		}
		_, _ = fmt.Fprintf(osStdout, "\n  %s %s\n", recoveryCLI(), devSetupShellCommand(args))
	}
}

func cmdProjectsEnvironmentConfig(args []string) int {
	if len(args) > 0 && (args[0] == "set" || args[0] == "apply") {
		return cmdProjectsEnvironmentConfigSet(args[1:])
	}
	if len(args) != 2 || !api.ValidProjectSlug(args[0]) || !api.ValidProjectEnvironmentSlug(args[1]) {
		PrintUsage(os.Stderr, "usage: gregale environment config <project-slug> <environment-slug> | config set <project-slug> <environment-slug> (--file PATH|--stdin) [--dry-run] [--if-hash HASH] [--yes]", "projects environments")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	config, err := client.GetProjectEnvironmentConfig(context.Background(), args[0], args[1])
	if err != nil {
		return printErr("Could not load environment config", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(config))
	}
	_, _ = fmt.Fprintf(osStdout, "Environment config %s/%s\n  version: %d\n  hash: %s\n  updated: %s\n  values: %s\n", config.ProjectSlug, config.Environment, config.Version, config.ConfigHash, config.UpdatedAt, config.Values)
	return 0
}

type projectEnvironmentConfigChangePreview struct {
	Key    string          `json:"key"`
	Kind   string          `json:"kind"`
	Before json.RawMessage `json:"before,omitempty"`
	After  json.RawMessage `json:"after,omitempty"`
}

type projectEnvironmentConfigApplyPreview struct {
	ProjectSlug    string                                  `json:"project_slug"`
	Environment    string                                  `json:"environment"`
	CurrentVersion int64                                   `json:"current_version"`
	CurrentHash    string                                  `json:"current_hash"`
	NextHash       string                                  `json:"next_hash"`
	Changes        []projectEnvironmentConfigChangePreview `json:"changes"`
}

func cmdProjectsEnvironmentConfigSet(args []string) int {
	flags, positional := splitArgsForFlags(args, "stdin", "dry-run", "yes")
	fs := newFlagSet("projects-environments-config-set", flag.ContinueOnError)
	file := fs.String("file", "", "JSON configuration file")
	fromStdin := fs.Bool("stdin", false, "read JSON configuration from stdin")
	dryRun := fs.Bool("dry-run", false, "preview the change without writing it")
	expectedHash := fs.String("if-hash", "", "only apply if the current config hash matches HASH")
	yes := fs.Bool("yes", false, "confirm the configuration update")
	if err := fs.Parse(flags); err != nil || len(positional) != 2 || !api.ValidProjectSlug(positional[0]) || !api.ValidProjectEnvironmentSlug(positional[1]) {
		PrintUsage(os.Stderr, "usage: gregale environment config set <project-slug> <environment-slug> (--file PATH|--stdin) [--dry-run] [--if-hash HASH] [--yes]", "projects environments")
		return 1
	}
	if (*file == "") == !*fromStdin {
		return printErr("Invalid config source", errors.New("exactly one of --file or --stdin is required"))
	}
	raw, err := readProjectEnvironmentConfigInput(*file, *fromStdin)
	if err != nil {
		return printErr("Could not read environment config", err)
	}
	canonical, nextHash, err := api.NormalizeProjectEnvironmentConfig(raw)
	if err != nil {
		return printErr("Invalid environment config", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	projectSlug, environmentSlug := positional[0], positional[1]
	current, err := client.GetProjectEnvironmentConfig(context.Background(), projectSlug, environmentSlug)
	if err != nil {
		return printErr("Could not load environment config", err)
	}
	currentHash := current.ConfigHash
	if currentHash == "" {
		currentHash = api.EmptyProjectEnvironmentConfigHash()
	}
	if want := strings.TrimSpace(*expectedHash); want != "" && want != currentHash {
		return printErr("Environment config changed", fmt.Errorf("current hash is %s, expected %s; review the diff and retry", currentHash, want))
	}
	changes, err := projectEnvironmentConfigChanges(current.Values, canonical)
	if err != nil {
		return printErr("Could not compare environment config", err)
	}
	preview := projectEnvironmentConfigApplyPreview{
		ProjectSlug: projectSlug, Environment: environmentSlug,
		CurrentVersion: current.Version, CurrentHash: currentHash,
		NextHash: nextHash, Changes: changes,
	}
	if *dryRun {
		return renderProjectEnvironmentConfigPreview(preview)
	}
	if len(changes) == 0 {
		if jsonOutput {
			return jsonOut(writeJSON(current))
		}
		_, _ = fmt.Fprintf(osStdout, "Environment config %s/%s is already at hash %s\n", projectSlug, environmentSlug, currentHash)
		return 0
	}
	if !*yes {
		if jsonOutput {
			if code := jsonOut(writeJSON(preview)); code != 0 {
				return code
			}
			return printErr("Confirmation required", errors.New("environment config update requires --yes in JSON mode"))
		}
		if !stdoutIsTTY() || !stdinIsTTY() {
			return printErr("Confirmation required", errors.New("environment config update requires --yes when stdin or stdout is not a TTY"))
		}
		_, _ = fmt.Fprintf(osStdout, "Apply %d config change(s) to %s/%s? [y/N] ", len(changes), projectSlug, environmentSlug)
		line, readErr := readConfirmationLine(osStdin)
		if readErr != nil || (strings.ToLower(strings.TrimSpace(line)) != "y" && strings.ToLower(strings.TrimSpace(line)) != "yes") {
			return printErr("Aborted by user", errors.New("environment config update was not confirmed"))
		}
	}
	updated, err := client.UpdateProjectEnvironmentConfig(context.Background(), projectSlug, environmentSlug, api.UpdateProjectEnvironmentConfigRequest{Values: canonical})
	if err != nil {
		return printErr("Could not update environment config", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(updated))
	}
	_, _ = fmt.Fprintf(osStdout, "Updated environment config %s/%s to version %d (%s)\n", updated.ProjectSlug, updated.Environment, updated.Version, updated.ConfigHash)
	return 0
}

func readProjectEnvironmentConfigInput(path string, fromStdin bool) ([]byte, error) {
	limit := int64(api.MaxProjectEnvironmentConfigBytes) + 1
	if fromStdin {
		return io.ReadAll(io.LimitReader(osStdin, limit))
	}
	f, err := openCustomerFile(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, limit))
}

func projectEnvironmentConfigChanges(beforeRaw, afterRaw []byte) ([]projectEnvironmentConfigChangePreview, error) {
	decode := func(raw []byte) (map[string]json.RawMessage, error) {
		values := map[string]json.RawMessage{}
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "" || trimmed == "null" {
			return values, nil
		}
		if err := json.Unmarshal(raw, &values); err != nil {
			return nil, err
		}
		return values, nil
	}
	before, err := decode(beforeRaw)
	if err != nil {
		return nil, err
	}
	after, err := decode(afterRaw)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(before))
	seen := make(map[string]struct{}, len(before))
	for key := range before {
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	for key := range after {
		if _, ok := seen[key]; !ok {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	changes := make([]projectEnvironmentConfigChangePreview, 0, len(keys))
	for _, key := range keys {
		beforeValue, beforeOK := before[key]
		afterValue, afterOK := after[key]
		if beforeOK && afterOK && bytes.Equal(bytes.TrimSpace(beforeValue), bytes.TrimSpace(afterValue)) {
			continue
		}
		change := projectEnvironmentConfigChangePreview{Key: key, Before: beforeValue, After: afterValue}
		switch {
		case !beforeOK:
			change.Kind = "added"
		case !afterOK:
			change.Kind = "removed"
		default:
			change.Kind = "changed"
		}
		changes = append(changes, change)
	}
	return changes, nil
}

func renderProjectEnvironmentConfigPreview(preview projectEnvironmentConfigApplyPreview) int {
	if jsonOutput {
		return jsonOut(writeJSON(preview))
	}
	_, _ = fmt.Fprintf(osStdout, "Environment config preview %s/%s\n  current: v%d %s\n  next:    %s\n", preview.ProjectSlug, preview.Environment, preview.CurrentVersion, preview.CurrentHash, preview.NextHash)
	if len(preview.Changes) == 0 {
		_, _ = fmt.Fprintln(osStdout, "  no changes")
		return 0
	}
	for _, change := range preview.Changes {
		_, _ = fmt.Fprintf(osStdout, "  %-24s %-8s before=%s after=%s\n", change.Key, change.Kind, change.Before, change.After)
	}
	return 0
}

// cmdProjectsEnvironmentConfigDiff compares two environments of a project:
// `<project> --from F --to T`, or `<from> <to> [--project P]` as the
// earlier `gregale diff` takes them (ADR-20261026145832).
func cmdProjectsEnvironmentConfigDiff(args []string) int {
	flags, positional := splitArgsForFlags(args)
	if len(positional) == 2 {
		return environmentDiff(args)
	}
	fs := newFlagSet("projects-environments-diff", flag.ContinueOnError)
	from := fs.String("from", "", "source environment")
	to := fs.String("to", "", "target environment")
	if err := fs.Parse(flags); err != nil || len(positional) != 1 || !api.ValidProjectSlug(positional[0]) || !api.ValidProjectEnvironmentSlug(*from) || !api.ValidProjectEnvironmentSlug(*to) {
		PrintUsage(os.Stderr, "usage: gregale environment diff <project-slug> --from <environment> --to <environment>", "projects environments")
		return 1
	}
	if *from == *to {
		return printErr("Invalid environments", fmt.Errorf("--from and --to must be different"))
	}
	return runProjectEnvironmentDiff(positional[0], *from, *to)
}

func runProjectEnvironmentDiff(project, from, to string) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	diff, err := client.GetProjectEnvironmentDiff(context.Background(), project, to, from)
	if err != nil {
		return printErr("Could not load environment diff", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(diff))
	}
	renderProjectEnvironmentDiff(diff)
	return 0
}

func renderProjectEnvironmentDiff(diff api.ProjectEnvironmentDiffResponse) {
	_, _ = fmt.Fprintf(osStdout, "Environment diff %s: %s -> %s\n\nCONFIGURATION\n  versions: %d -> %d\n  hashes: %s -> %s\n", diff.ProjectSlug, diff.FromEnvironment, diff.ToEnvironment, diff.Configuration.FromVersion, diff.Configuration.ToVersion, diff.Configuration.FromHash, diff.Configuration.ToHash)
	if len(diff.Configuration.Changes) == 0 {
		_, _ = fmt.Fprintln(osStdout, "  no changes")
	}
	for _, change := range diff.Configuration.Changes {
		_, _ = fmt.Fprintf(osStdout, "  %-24s %-8s before=%s after=%s\n", change.Key, change.Kind, change.Before, change.After)
	}
	for _, workload := range diff.Workloads {
		_, _ = fmt.Fprintf(osStdout, "\nAPPLICATION %s\n  release: %-9s %s -> %s\n", workload.WorkloadSlug, workload.Release.Kind, releaseSummary(workload.Release.Before), releaseSummary(workload.Release.After))
		for _, change := range workload.Variables {
			_, _ = fmt.Fprintf(osStdout, "  variable %-20s %-8s %s -> %s\n", change.Key, change.Kind, optionalString(change.Before), optionalString(change.After))
		}
		for _, change := range workload.Secrets {
			_, _ = fmt.Fprintf(osStdout, "  secret   %-20s %-8s %s -> %s\n", change.Key, change.Kind, secretCellSummary(change.Before), secretCellSummary(change.After))
		}
		for _, change := range workload.Bindings {
			_, _ = fmt.Fprintf(osStdout, "  binding  %-20s %-8s %s\n", change.BindingID, change.Change, change.Kind)
		}
		if workload.Domains.Kind != "unchanged" {
			_, _ = fmt.Fprintf(osStdout, "  domains  %-20s %s -> %s\n", workload.Domains.Kind,
				environmentDomainSummary(workload.Domains.Before), environmentDomainSummary(workload.Domains.After))
		}
		if workload.Routes.Kind != "unchanged" {
			_, _ = fmt.Fprintf(osStdout, "  routes   %-20s %s -> %s\n", workload.Routes.Kind,
				routePolicySummary(workload.Routes.Before), routePolicySummary(workload.Routes.After))
		}
		if workload.Policies.Kind != "unchanged" {
			_, _ = fmt.Fprintf(osStdout, "  policies %-20s %s -> %s\n", workload.Policies.Kind,
				edgePolicySummary(workload.Policies.Before), edgePolicySummary(workload.Policies.After))
		}
	}
	_, _ = fmt.Fprintln(osStdout, "\nSHARED (not environment-scoped)")
	for _, resource := range diff.SharedResources {
		_, _ = fmt.Fprintf(osStdout, "  %s\n", resource.Kind)
	}
}

func environmentDomainSummary(domains []api.ProjectEnvironmentDomainResponse) string {
	if len(domains) == 0 {
		return "<none>"
	}
	values := make([]string, 0, len(domains))
	for _, domain := range domains {
		status := "pending"
		if domain.Verified {
			status = "verified"
		}
		values = append(values, domain.Domain+" ("+status+")")
	}
	return strings.Join(values, ", ")
}

func edgePolicySummary(policy api.ProjectEnvironmentEdgePolicyResponse) string {
	if len(policy.Rules) == 0 {
		return fmt.Sprintf("%s (0 rules)", policy.Ownership)
	}
	kinds := make([]string, 0, len(policy.Rules))
	for _, rule := range policy.Rules {
		kinds = append(kinds, rule.Kind+":"+rule.MatchPath)
	}
	encoded, _ := json.Marshal(policy.Rules)
	digest := sha256.Sum256(encoded)
	return fmt.Sprintf("%s (%d rules: %s; sha256:%x)", policy.Ownership,
		len(policy.Rules), strings.Join(kinds, ", "), digest[:4])
}

func routePolicySummary(policy api.ProjectEnvironmentRoutePolicyResponse) string {
	return fmt.Sprintf("%s (enforced=%t, declarations=%d)", policy.Ownership,
		policy.OnlyAllowDeclaredRoutes, len(policy.DeclaredRoutes))
}

func releaseSummary(release api.ProjectEnvironmentReleaseWorkloadResponse) string {
	for _, identity := range []string{release.ImageDigest, release.SourceSHA256, release.CommitSHA, release.BuildID, release.DeploymentID} {
		if identity != "" {
			return identity
		}
	}
	return "<not deployed>"
}

func optionalString(value *string) string {
	if value == nil {
		return "<missing>"
	}
	return *value
}

func secretCellSummary(cell api.ProjectEnvironmentSecretCellResponse) string {
	if !cell.Present {
		return "<missing>"
	}
	if cell.CredentialGeneration > 0 {
		return fmt.Sprintf("generation %d", cell.CredentialGeneration)
	}
	if cell.Version > 0 {
		if cell.ValueHash != "" {
			return fmt.Sprintf("version %d (fingerprint %s)", cell.Version, cell.ValueHash)
		}
		return fmt.Sprintf("version %d", cell.Version)
	}
	if cell.ValueHash == "" {
		return "present (version and fingerprint unknown)"
	}
	return "version unknown (fingerprint " + cell.ValueHash + ")"
}

func cmdProjectsEnvironmentPromote(args []string) int {
	flags, positional := splitArgsForFlags(args, "yes", "wait", "progress", "sync-config", "verify", "migrate", "workers", "interactive", "skip-release-command")
	fs := newFlagSet("projects-environments-promote", flag.ContinueOnError)
	interactive := fs.Bool("interactive", false, "choose environments and review a promotion before confirming")
	from := fs.String("from", "", "source environment")
	to := fs.String("to", "", "target environment")
	yes := fs.Bool("yes", false, "confirm the promotion")
	idempotencyKey := fs.String("idempotency-key", "", "stable key for retrying this promotion")
	wait := fs.Bool("wait", false, "wait for the promotion to reach a terminal status")
	progress := fs.Bool("progress", false, "print promotion transitions while waiting (human output only)")
	syncConfig := fs.Bool("sync-config", false, "copy source non-secret environment configuration to the target")
	verify := fs.Bool("verify", false, "require destination HTTP health before cutover and success (requires --sync-config)")
	workers := fs.Bool("workers", false, "promote HTTP services and production push workers together (requires --sync-config --verify)")
	migrate := fs.Bool("migrate", false, "run one backward-compatible release command at destination (requires --sync-config --verify)")
	schemaBaselinesArg := fs.String("postgres-schema-baselines", "", "reviewed destination PostgreSQL schema manifest")
	writerEvidenceArg := fs.String("postgres-writer-evidence", "", "require reviewed PostgreSQL writer evidence at promotion admission and queued dispatch")
	releaseSecrets := fs.String("release-secrets-file", "", "complete production secret snapshots by workload (requires --sync-config --verify --yes)")
	secretRequestID := fs.String("release-secrets-request-id", "", "replay the printed encrypted staging request")
	skipReleaseCommand := fs.Bool("skip-release-command", false, "promote although the target does not run the services' release commands")
	overrideFreeze := fs.String("override-freeze", "", "promote into production during a deploy freeze; the reason is audited (ADR-20261019071733)")
	timeoutSeconds := secondsOrDurationFlag(fs, "timeout", defaultDeployWaitTimeoutSeconds, "maximum wait (seconds or a duration such as 10m) for promotion completion")
	reviewSeconds := secondsOrDurationFlag(fs, "approval-timeout", int(promotionReviewWaitDefault.Seconds()), "with --wait-for-approval, how long a person has to approve (seconds or a duration such as 4h)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if len(positional) != 1 || !api.ValidProjectSlug(positional[0]) {
		PrintUsage(osStderr, "usage: gregale environment promote <project-slug> [--interactive | --from ENV --to ENV]", "projects environments")
		return 1
	}
	if *interactive {
		invalid := false
		fs.Visit(func(f *flag.Flag) {
			if f.Name != "interactive" && f.Name != "timeout" {
				invalid = true
			}
		})
		if invalid {
			return printErr("Invalid interactive promotion flags", errors.New("--interactive accepts only --timeout; choose environments and settings in the flow"))
		}
		if *timeoutSeconds <= 0 || *timeoutSeconds > 86400 {
			return printErr("Invalid wait timeout", errors.New("--timeout must be between 1 and 86400 seconds"))
		}
		if jsonOutput || nonInteractive || !stdinIsTTY() || !stdoutIsTTY() {
			return printErr("Interactive terminal required", errors.New("use explicit --from and --to flags for scripts or JSON"))
		}
		return cmdProjectPromotionInteractive(positional[0], *timeoutSeconds)
	}
	if !api.ValidProjectEnvironmentSlug(*from) || !api.ValidProjectEnvironmentSlug(*to) {
		PrintUsage(osStderr, "usage: gregale environment promote <project-slug> --from ENV --to ENV", "projects environments")
		return 1
	}
	if *progress && !*wait {
		return printErr("Invalid wait options", errors.New("--progress requires --wait"))
	}
	if *timeoutSeconds <= 0 || *timeoutSeconds > 24*60*60 {
		return printErr("Invalid wait timeout", errors.New("--timeout must be between 1 and 86400 seconds"))
	}
	reviewWait := time.Duration(*reviewSeconds) * time.Second
	if reviewWait < api.PromotionReviewTTLMin || reviewWait > api.PromotionReviewTTLMax {
		return printErr("Invalid approval timeout", fmt.Errorf("--approval-timeout must be between %s and %s", api.PromotionReviewTTLMin, api.PromotionReviewTTLMax))
	}
	if *from == *to {
		return printErr("Invalid environments", fmt.Errorf("--from and --to must be different"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if *migrate && (!*syncConfig || !*verify) {
		return printErr("Invalid migration options", errors.New("--migrate requires --sync-config --verify"))
	}
	if *workers && (!*syncConfig || !*verify || *to != "production") {
		return printErr("Invalid worker promotion options", errors.New("--workers requires --sync-config --verify to production"))
	}
	if *releaseSecrets != "" && (!*syncConfig || !*verify || !*yes || *to != "production" || *workers || *migrate) || *secretRequestID != "" && *releaseSecrets == "" {
		return printErr("Invalid secret promotion options", errors.New("--release-secrets-file requires --sync-config --verify --yes to production without workers or migrations; request IDs require a secret file"))
	}
	opts := api.ProjectEnvironmentPromotionPreviewOptions{SyncConfig: *syncConfig, Verify: *verify, Migrate: *migrate, Workers: *workers}
	if flagWasSet(fs, "postgres-schema-baselines") {
		opts.PostgresSchemaBaselines, err = readPromotionPostgresSchemaManifest(*schemaBaselinesArg)
		if err != nil {
			return printErr("Invalid --postgres-schema-baselines", err)
		}
	}
	if flagWasSet(fs, "postgres-writer-evidence") {
		opts.PostgresWriterEvidence, err = readPromotionPostgresWriterManifest(*writerEvidenceArg)
		if err != nil {
			return printErr("Invalid --postgres-writer-evidence", err)
		}
	}
	preview, err := previewProjectPromotionWithSecrets(context.Background(), client, positional[0], *from, *to, opts, *releaseSecrets, *secretRequestID)
	if err != nil {
		return printErr("Promotion preview failed", err)
	}
	manifest, gate := opts.PostgresSchemaBaselines, preview.PostgresSchema
	if manifest != nil && gate != nil && gate.Status == "match" &&
		(gate.ManifestSHA256 != manifest.Fingerprint() || (preview.CanPromote && preview.PromotionToken == "" && gate.Matches(*manifest))) {
		preview.PostgresSchema = &api.ProjectPromotionPostgresSchemaGate{
			Status: "unknown", Code: "postgres_schema_admission_unavailable",
			NextStep:  "Use a server that binds the reviewed schema manifest to promotion admission.",
			Databases: []api.ProjectPromotionPostgresSchemaRow{},
		}
	}
	schemaPassed := applyRequestedPromotionSchemaGate(&preview, manifest)
	writerPassed := applyRequestedPromotionWriterGate(&preview, opts.PostgresWriterEvidence)
	if opts.PostgresWriterEvidence != nil && writerPassed && preview.CanPromote &&
		(!preview.PostgresWriter.EnforcedAtPromotion || preview.PromotionToken == "") {
		preview.PostgresWriter = &api.ProjectPromotionPostgresWriterGate{
			Evidence: *opts.PostgresWriterEvidence, Status: "insufficient_evidence", Code: "postgres_writer_admission_unavailable",
			NextStep: "Use a server that enforces the reviewed writer evidence at promotion admission and queued dispatch.",
		}
		writerPassed = applyRequestedPromotionWriterGate(&preview, opts.PostgresWriterEvidence)
	}
	if !schemaPassed || !writerPassed {
		if jsonOutput {
			if code := jsonOut(writeJSON(preview)); code != 0 {
				return code
			}
		} else {
			renderPromotionPostgresSchema(preview.PostgresSchema)
			renderPromotionPostgresWriter(preview.PostgresWriter)
			if !writerPassed {
				_, _ = fmt.Fprintln(osStdout, preview.PostgresWriter.NextStep)
			}
		}
		return 1
	}
	if *workers && preview.CanPromote && (preview.Health == nil || len(api.ProjectPromotionWorkers(preview.Health)) == 0) {
		return printErr("Worker promotion unavailable", errors.New("server omitted the requested worker contract; no promotion was submitted"))
	}
	if *migrate && (preview.Health == nil || preview.Health.Migration == nil) {
		return printErr("Migration promotion unavailable", errors.New("server did not return the requested migration contract; no promotion was submitted"))
	}
	if !jsonOutput && preview.Health != nil && preview.Health.Migration != nil {
		renderPromotionMigrationPolicy(preview.Health.Migration)
	}
	if !jsonOutput && preview.SyncConfig {
		renderPromotionConfigChanges(preview.ConfigDiff.Changes, preview.DestinationConfigHash != "")
	}
	if !preview.CanPromote {
		if jsonOutput {
			_ = writeJSON(preview)
			return 1
		}
		return printErr("Promotion is blocked", errors.New(strings.Join(preview.BlockingReasons, "; ")))
	}
	if len(preview.SkippedReleaseCommands) > 0 && !*skipReleaseCommand {
		return printErr("Release command would not run", skippedReleaseCommandError(preview))
	}
	if !jsonOutput {
		renderPromotionSecretChanges(preview.Changes)
		if opts.PostgresWriterEvidence != nil {
			renderPromotionPostgresWriter(preview.PostgresWriter)
		}
	}
	if !*yes {
		if jsonOutput {
			if code := jsonOut(writeJSON(preview)); code != 0 {
				return code
			}
			return printErr("Confirmation required", errors.New("project environment promotion requires --yes in JSON mode"))
		}
		if stdoutIsTTY() && stdinIsTTY() {
			prompt := fmt.Sprintf("Promote %s: %s -> %s (%d workload changes)", preview.ProjectSlug, preview.FromEnvironment, preview.ToEnvironment, promotionChangeCount(preview))
			if preview.SyncConfig {
				prompt += fmt.Sprintf(" and sync %d non-secret config changes", len(preview.ConfigDiff.Changes))
			}
			_, _ = fmt.Fprintf(osStdout, "%s? [y/N] ", prompt)
			line, readErr := readConfirmationLine(osStdin)
			if readErr != nil || (strings.ToLower(strings.TrimSpace(line)) != "y" && strings.ToLower(strings.TrimSpace(line)) != "yes") {
				return printErr("Aborted by user", errors.New("promotion was not confirmed"))
			}
		} else {
			return printErr("Confirmation required", errors.New("project environment promotion requires --yes when stdin or stdout is not a TTY"))
		}
	}
	return executeProjectPromotion(api.ContextWithOverrideFreeze(context.Background(), *overrideFreeze), client, positional[0], preview, *idempotencyKey, *wait, *progress, *skipReleaseCommand, *timeoutSeconds, reviewWait)
}

// skippedReleaseCommandError names the services whose release command the
// promotion would leave out, and the flag that accepts it.
func skippedReleaseCommandError(preview api.ProjectEnvironmentPromotionPreviewResponse) error {
	return fmt.Errorf("this promotion puts %s live in %s without running its release command there; run it (for example a database migration) in %s first, then repeat with --skip-release-command",
		strings.Join(preview.SkippedReleaseCommands, ", "), preview.ToEnvironment, preview.ToEnvironment)
}

func executeProjectPromotion(ctx context.Context, client *Client, project string, preview api.ProjectEnvironmentPromotionPreviewResponse, idempotencyKey string, wait, progress, skipReleaseCommand bool, timeoutSeconds int, reviewWait time.Duration) int {
	approvalToken := ""
	key := strings.TrimSpace(idempotencyKey)
	if key == "" {
		digest := sha256.Sum256([]byte("project-environment-promotion\x00" + preview.PromotionToken))
		key = "project-promotion-" + hex.EncodeToString(digest[:])
	}
	if preview.ApprovalRequired {
		var approvalErr error
		if approvalToken, approvalErr = approveProjectPromotion(ctx, client, project, preview, key, reviewWait); approvalErr != nil {
			return printErr("Protected environment approval failed", approvalErr)
		}
	}
	executeCtx := api.ContextWithIdempotencyKey(ctx, key)
	promoted, err := client.PromoteProjectEnvironment(executeCtx, project, preview.ToEnvironment, api.PromoteProjectEnvironmentRequest{
		FromEnvironment: preview.FromEnvironment, PromotionToken: preview.PromotionToken, ApprovalToken: approvalToken,
		OverrideFreeze: api.OverrideFreezeFromContext(ctx), SkipReleaseCommand: skipReleaseCommand,
	})
	if err != nil {
		return printErr("Promotion failed", err)
	}
	if wait {
		initial := api.ProjectEnvironmentPromotionStatusResponse{
			PromotionID: promoted.PromotionID, ProjectSlug: promoted.ProjectSlug,
			FromEnvironment: promoted.FromEnvironment, ToEnvironment: promoted.ToEnvironment,
			SyncConfig: promoted.SyncConfig, PromotionHash: promoted.PromotionHash, Status: "running",
		}
		if !jsonOutput {
			PrintProgress(osStdout, "Waiting for promotion %s to finish...", promoted.PromotionID)
		}
		var lastProgress string
		var onProgress func(api.ProjectEnvironmentPromotionStatusResponse)
		if progress && !jsonOutput {
			onProgress = func(status api.ProjectEnvironmentPromotionStatusResponse) {
				key := projectEnvironmentPromotionProgressKey(status)
				if key == lastProgress {
					return
				}
				lastProgress = key
				renderProjectEnvironmentPromotionProgress(status)
			}
		}
		status, timedOut, waitErr := waitForProjectEnvironmentPromotion(
			ctx, client, promoted.ProjectSlug, promoted.ToEnvironment, promoted.PromotionID,
			time.Duration(timeoutSeconds)*time.Second, initial, onProgress,
		)
		if waitErr != nil {
			return printErr("Promotion status failed", waitErr)
		}
		return renderProjectEnvironmentPromotionWait(status, timedOut, time.Duration(timeoutSeconds)*time.Second)
	}
	return renderExecutedPromotion(promoted)
}

// renderExecutedPromotion prints a promotion's own answer, without waiting.
func renderExecutedPromotion(promoted api.ProjectEnvironmentPromotionResponse) int {
	if jsonOutput {
		if code := jsonOut(writeJSON(promoted)); code != 0 {
			return code
		}
		if promoted.Status == "failed" {
			return 1
		}
		return 0
	}
	if promoted.Status == "failed" {
		return printErr("Promotion failed", fmt.Errorf("inspect it with `gregale environment status %s %s --to %s`; finish it with `environment resume` or go back with `environment rollback`",
			promoted.ProjectSlug, promoted.PromotionID, promoted.ToEnvironment))
	}
	if promoted.Status == "running" {
		_, _ = fmt.Fprintf(osStdout, "Promotion %s accepted: %s -> %s; destination health is pending\n", promoted.PromotionID, promoted.FromEnvironment, promoted.ToEnvironment)
		PrintProgress(osStdout, "Inspect with: gregale environment status %s %s --to %s", promoted.ProjectSlug, promoted.PromotionID, promoted.ToEnvironment)
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "Promoted %s: %s -> %s\n", promoted.ProjectSlug, promoted.FromEnvironment, promoted.ToEnvironment)
	for _, workload := range promoted.Workloads {
		_, _ = fmt.Fprintf(osStdout, "  %-20s %s\n", workload.WorkloadSlug, workload.Status)
	}
	if promoted.SyncConfig {
		_, _ = fmt.Fprintln(osStdout, "  non-secret configuration: synced")
	}
	return 0
}

func cmdProjectsEnvironmentPromotionStatus(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("projects-environments-status", flag.ContinueOnError)
	to := fs.String("to", "", "target environment")
	if err := fs.Parse(flags); err != nil || len(positional) != 2 || !api.ValidProjectSlug(positional[0]) || strings.TrimSpace(positional[1]) == "" || !api.ValidProjectEnvironmentSlug(*to) {
		PrintUsage(os.Stderr, "usage: gregale environment status <project-slug> <promotion-id> --to <environment>", "projects environments")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	status, err := client.GetProjectEnvironmentPromotionStatus(context.Background(), positional[0], *to, positional[1])
	if err != nil {
		return printErr("Promotion status failed", err)
	}
	postgres := promotionPostgresFollowUp(status)
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			api.ProjectEnvironmentPromotionStatusResponse
			projectEnvironmentPromotionPostgres
		}{status, postgres}))
	}
	renderProjectEnvironmentPromotionStatus(status, postgres)
	renderPromotionGateFollowUp(osStdout, postgres.next())
	return 0
}

func cmdProjectsEnvironmentPromotionRollback(args []string) int {
	flags, positional := splitArgsForFlags(args, "yes")
	fs := newFlagSet("projects-environments-rollback", flag.ContinueOnError)
	to := fs.String("to", "", "target environment")
	yes := fs.Bool("yes", false, "confirm the rollback")
	idempotencyKey := fs.String("idempotency-key", "", "stable key for retrying this rollback")
	if err := fs.Parse(flags); err != nil || len(positional) != 2 || !api.ValidProjectSlug(positional[0]) || strings.TrimSpace(positional[1]) == "" || !api.ValidProjectEnvironmentSlug(*to) {
		PrintUsage(os.Stderr, "usage: gregale environment rollback <project-slug> <promotion-id> --to <environment> [--yes] [--idempotency-key <KEY>]", "projects environments")
		return 1
	}
	if !*yes {
		return printErr("Confirmation required", errors.New("project environment rollback requires --yes"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	key := strings.TrimSpace(*idempotencyKey)
	if key == "" {
		digest := sha256.Sum256([]byte("project-environment-promotion-rollback\x00" + positional[0] + "\x00" + *to + "\x00" + positional[1]))
		key = "project-rollback-" + hex.EncodeToString(digest[:])
	}
	rollbackCtx := api.ContextWithIdempotencyKey(context.Background(), key)
	status, err := client.RollbackProjectEnvironmentPromotion(rollbackCtx, positional[0], *to, positional[1])
	if err != nil {
		return printErr("Promotion rollback failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(status))
	}
	_, _ = fmt.Fprintf(osStdout, "Rolled back promotion %s: %s -> %s (%s)\n", status.PromotionID, status.FromEnvironment, status.ToEnvironment, status.RollbackStatus)
	for _, workload := range status.Workloads {
		line := fmt.Sprintf("  %-20s %s", workload.WorkloadSlug, workload.RollbackStatus)
		if workload.RollbackError != "" {
			line += " — " + workload.RollbackError
		}
		_, _ = fmt.Fprintln(osStdout, line)
	}
	return 0
}

func promotionChangeCount(preview api.ProjectEnvironmentPromotionPreviewResponse) int {
	count := 0
	for _, change := range preview.Changes {
		if change.Kind != "unchanged" {
			count++
		}
	}
	return count
}

func cmdProjectsEnvironmentPromotionPreview(args []string) int {
	flags, positional := splitArgsForFlags(args, "sync-config", "verify", "migrate", "workers")
	fs := newFlagSet("projects-environments-preview", flag.ContinueOnError)
	from := fs.String("from", "", "source environment")
	to := fs.String("to", "", "target environment")
	syncConfig := fs.Bool("sync-config", false, "preview copying source non-secret configuration to the target")
	verify := fs.Bool("verify", false, "preview destination HTTP health gates (requires --sync-config)")
	workers := fs.Bool("workers", false, "preview coordinated HTTP and push-worker promotion (requires --sync-config --verify)")
	migrate := fs.Bool("migrate", false, "preview one backward-compatible destination migration (requires --sync-config --verify)")
	backupMaxAgeArg := fs.String("backup-max-age", "", "maximum capture age for the destination portable backup advisory")
	schemaBaselinesArg := fs.String("postgres-schema-baselines", "", "reviewed destination PostgreSQL schema manifest")
	writerEvidenceArg := fs.String("postgres-writer-evidence", "", "manifest selecting retained PostgreSQL writer evidence")
	if err := fs.Parse(flags); err != nil || len(positional) != 1 || !api.ValidProjectSlug(positional[0]) || !api.ValidProjectEnvironmentSlug(*from) || !api.ValidProjectEnvironmentSlug(*to) {
		PrintUsage(os.Stderr, "usage: gregale environment preview <project-slug> --from <environment> --to <environment> [--sync-config] [--backup-max-age DURATION]", "projects environments")
		return 1
	}
	if *from == *to {
		return printErr("Invalid environments", fmt.Errorf("--from and --to must be different"))
	}
	var backupMaxAge time.Duration
	var backupAgeErr error
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "backup-max-age" {
			backupMaxAge, backupAgeErr = api.ParseManagedPostgresRestoreDrillMaxAge(*backupMaxAgeArg)
		}
	})
	if backupAgeErr != nil {
		return printErr("Invalid --backup-max-age", backupAgeErr)
	}
	var schemaBaselines *api.ProjectPromotionPostgresSchemaManifest
	if flagWasSet(fs, "postgres-schema-baselines") {
		var err error
		schemaBaselines, err = readPromotionPostgresSchemaManifest(*schemaBaselinesArg)
		if err != nil {
			return printErr("Invalid --postgres-schema-baselines", err)
		}
	}
	var writerEvidence *api.ProjectPromotionPostgresWriterEvidence
	if flagWasSet(fs, "postgres-writer-evidence") {
		var err error
		writerEvidence, err = readPromotionPostgresWriterManifest(*writerEvidenceArg)
		if err != nil {
			return printErr("Invalid --postgres-writer-evidence", err)
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if *migrate && (!*syncConfig || !*verify) {
		return printErr("Invalid migration options", errors.New("--migrate requires --sync-config --verify"))
	}
	if *workers && (!*syncConfig || !*verify || *to != "production") {
		return printErr("Invalid worker promotion options", errors.New("--workers requires --sync-config --verify to production"))
	}
	preview, err := client.GetProjectEnvironmentPromotionPreviewWithOptions(context.Background(), positional[0], *to, *from, api.ProjectEnvironmentPromotionPreviewOptions{
		SyncConfig: *syncConfig, Verify: *verify, Migrate: *migrate, Workers: *workers, BackupMaxAge: backupMaxAge,
		PostgresSchemaBaselines: schemaBaselines, PostgresWriterEvidence: writerEvidence,
	})
	if err != nil {
		return printErr("Promotion preview failed", err)
	}
	if *workers && preview.CanPromote && (preview.Health == nil || len(api.ProjectPromotionWorkers(preview.Health)) == 0) {
		return printErr("Worker promotion unavailable", errors.New("server omitted the requested worker contract"))
	}
	if *migrate && preview.CanPromote && (preview.Health == nil || preview.Health.Migration == nil) {
		return printErr("Migration promotion unavailable", errors.New("server did not return the requested migration contract"))
	}
	schemaPassed := applyRequestedPromotionSchemaGate(&preview, schemaBaselines)
	writerPassed := applyRequestedPromotionWriterGate(&preview, writerEvidence)
	if jsonOutput {
		if code := jsonOut(writeJSON(preview)); code != 0 {
			return code
		}
	} else {
		renderProjectPromotionPreview(preview, backupMaxAge)
		if backupMaxAge > 0 && (preview.PostgresRecovery == nil || preview.PostgresRecovery.BackupMaxAgeSeconds == 0) {
			_, _ = fmt.Fprintln(osStdout, "Portable backup advisory unavailable for this preview.")
		}
	}
	if !schemaPassed || !writerPassed {
		return 1
	}
	return 0
}

func renderProjectPromotionPreview(preview api.ProjectEnvironmentPromotionPreviewResponse, backupMaxAge time.Duration) {
	if preview.DestinationConfigHash != "" {
		_, _ = fmt.Fprintf(osStdout, "Resolved destination configuration: %s\n", preview.DestinationConfigHash)
	}
	if preview.Health != nil {
		_, _ = fmt.Fprintf(osStdout, "Destination health required: %d critical HTTP probes before and after cutover\n", len(preview.Health.Probes))
		for _, worker := range api.ProjectPromotionWorkers(preview.Health) {
			renderPromotionWorker(worker, nil)
		}
		if preview.Health.Migration != nil {
			renderPromotionMigrationPolicy(preview.Health.Migration)
		}
	}
	_, _ = fmt.Fprintf(osStdout, "Promotion preview %s: %s -> %s\n  can promote: %t\n  approval required: %t\n  config changes: %d\n  sync config: %t\n  promotion hash: %s\n",
		preview.ProjectSlug, preview.FromEnvironment, preview.ToEnvironment, preview.CanPromote,
		preview.ApprovalRequired, len(preview.ConfigDiff.Changes), preview.SyncConfig, preview.PromotionHash)
	for _, reason := range preview.BlockingReasons {
		_, _ = fmt.Fprintf(osStdout, "  blocked: %s\n", reason)
	}
	if policy := preview.PromotionBackupPolicy; policy != nil && policy.MaxAgeSeconds > 0 {
		_, _ = fmt.Fprintf(osStdout, "Required destination backup freshness: %s (policy revision %d)\n",
			time.Duration(policy.MaxAgeSeconds)*time.Second, policy.Revision)
	}
	if backupMaxAge == 0 && preview.PostgresRecovery != nil && preview.PromotionBackupPolicy != nil {
		backupMaxAge = time.Duration(preview.PromotionBackupPolicy.MaxAgeSeconds) * time.Second
	}
	renderPromotionPostgresRecovery(preview.PostgresRecovery, backupMaxAge)
	renderPromotionPostgresSchema(preview.PostgresSchema)
	renderPromotionPostgresWriter(preview.PostgresWriter)
	printPromotionReleaseSet("source", preview.FromReleaseSet)
	printPromotionReleaseSet("target", preview.ToReleaseSet)
	for _, change := range preview.Changes {
		_, _ = fmt.Fprintf(osStdout, "  %-16s %-10s %s\n", change.WorkloadSlug, change.Kind, change.SourceRevision)
		if change.ReleaseConfigurationHash != "" {
			_, _ = fmt.Fprintln(osStdout, "    pinned variables; destination secrets and bindings retained")
			for _, variable := range change.EnvironmentChanges {
				_, _ = fmt.Fprintf(osStdout, "    variable %-24s %s\n", variable.Key, variable.Kind)
			}
		}
	}
	if preview.SyncConfig {
		renderPromotionConfigChanges(preview.ConfigDiff.Changes)
	}
}

func renderPromotionPostgresRecovery(report *api.ProjectPromotionPostgresRecovery, backupMaxAge time.Duration) {
	if report == nil {
		return
	}
	_, _ = fmt.Fprintf(osStdout, "PostgreSQL recovery advisory (%s): %s [%s]\n", report.Environment, report.Status, report.Code)
	for _, db := range report.Databases {
		_, _ = fmt.Fprintf(osStdout, "  %s  %s  %s\n", db.Name, db.Status, db.Code)
		if check := db.BackupCheck; check != nil {
			_, _ = fmt.Fprintf(osStdout, "    Portable backup %s [%s]\n      %s\n", check.Status, check.Code, check.Detail)
			renderPostgresBackupCheckEvidence("      ", backupMaxAge, *check)
		}
		if db.LastPassingAt != nil {
			_, _ = fmt.Fprintf(osStdout, "    Last passing check %s\n", db.LastPassingAt.UTC().Format(time.RFC3339))
		}
		if db.LatestRunID != "" {
			_, _ = fmt.Fprintf(osStdout, "    Latest drill %s\n", db.LatestRunID)
		}
		for _, binding := range db.Bindings {
			_, _ = fmt.Fprintf(osStdout, "    %s / %s (%s)\n", binding.WorkloadSlug, binding.EnvironmentKey, binding.State)
		}
		if db.Action != nil {
			_, _ = fmt.Fprintf(osStdout, "    Next  %s\n", strings.Join(db.Action.CommandArgs, " "))
		}
	}
}

func renderPromotionConfigChanges(changes []api.ProjectEnvironmentConfigChange, resolved ...bool) {
	label := "Non-secret configuration to copy:"
	if len(resolved) > 0 && resolved[0] {
		label = "Source configuration differences (service bindings resolve at destination):"
	}
	_, _ = fmt.Fprintln(osStdout, label)
	if len(changes) == 0 {
		_, _ = fmt.Fprintln(osStdout, "  no changes")
		return
	}
	for _, change := range changes {
		before, after := string(change.Before), string(change.After)
		if before == "" {
			before = "<missing>"
		}
		if after == "" {
			after = "<missing>"
		}
		_, _ = fmt.Fprintf(osStdout, "  %-24s %-8s before=%s after=%s\n", change.Key, change.Kind, before, after)
	}
}

func printPromotionReleaseSet(label string, release *api.ProjectReleaseSetResponse) {
	if release == nil {
		return
	}
	_, _ = fmt.Fprintf(osStdout, "  %s release set: %s (%d workloads)\n", label, release.ID, len(release.Members))
	for _, member := range release.Members {
		_, _ = fmt.Fprintf(osStdout, "    %s -> %s\n", member.AppID, member.DeploymentID)
	}
}

func cmdProjectsEnvironmentsList(args []string) int {
	if len(args) != 1 || !api.ValidProjectSlug(args[0]) {
		PrintUsage(os.Stderr, "usage: gregale environment list <project-slug>", "projects environments")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	environments, err := client.ListProjectEnvironments(context.Background(), args[0])
	if isNotFound(err) {
		// `environment list basic-hello` (an app) answered only "no such
		// project resource" (prod hunt r73).
		return printErr("Project not found", fmt.Errorf("no project %q in this account; environments belong to projects: gregale project list names them", args[0]))
	}
	if err != nil {
		return printErr("Could not list project environments", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(environments))
	}
	_, _ = fmt.Fprintf(osStdout, "%-24s %-12s %s\n", "SLUG", "PROTECTED", "UPDATED")
	for _, environment := range environments {
		_, _ = fmt.Fprintf(osStdout, "%-24s %-12t %s\n", environment.Slug, environment.Protected, environment.UpdatedAt)
	}
	return 0
}

func cmdProjectsEnvironmentCreate(args []string) int {
	flags, positional := splitArgsForFlags(args, "protected", "share-resources")
	fs := newFlagSet("projects-environments-create", flag.ContinueOnError)
	protected := fs.Bool("protected", false, "protect the environment from promotion")
	from := fs.String("from", "", "source environment to clone")
	shareResources := fs.Bool("share-resources", false, "explicitly share managed database and object-storage data")
	if err := fs.Parse(flags); err != nil || len(positional) != 2 {
		PrintUsage(os.Stderr, "usage: gregale environment create <project-slug> <environment-slug> [--from <environment>] [--protected] [--share-resources]", "projects environments")
		return 1
	}
	if !api.ValidProjectSlug(positional[0]) || !api.ValidProjectEnvironmentSlug(positional[1]) {
		return printErr("Invalid environment", fmt.Errorf("project and environment slugs must use lowercase letters, numbers, and internal hyphens"))
	}
	if *from != "" && (!api.ValidProjectEnvironmentSlug(*from) || *from == positional[1]) {
		return printErr("Invalid source environment", fmt.Errorf("--from must name a different project environment"))
	}
	if *shareResources && *from == "" {
		return printErr("Invalid resource sharing option", fmt.Errorf("--share-resources requires --from"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	environment, err := client.CreateProjectEnvironment(context.Background(), positional[0], api.CreateProjectEnvironmentRequest{
		Slug: positional[1], Protected: protected, FromEnvironment: *from, ShareResources: *shareResources,
	})
	if err != nil {
		return printErr("Could not create environment", err)
	}
	return renderProjectEnvironment(environment)
}

// cmdProjectsEnvironmentDelete removes a non-production environment (Hunt 32
// H32-36: the API existed but the CLI had no command, so a stage environment
// could not be removed). apid refuses protected and production environments
// and ones with in-progress work. Prod hunt r89: --yes also stops and removes
// the environment's deployments, as `app delete` does; without --yes the
// command lists what would go and deletes nothing.
func cmdProjectsEnvironmentDelete(args []string) int {
	flags, positional := splitArgsForFlags(args, "yes")
	fs := newFlagSet("projects-environments-delete", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "confirm environment deletion")
	if err := fs.Parse(flags); err != nil || len(positional) != 2 {
		PrintUsage(os.Stderr, "usage: gregale environment delete <project-slug> <environment-slug> --yes", "projects environments")
		return 1
	}
	if !api.ValidProjectSlug(positional[0]) || !api.ValidProjectEnvironmentSlug(positional[1]) {
		return printErr("Invalid environment", fmt.Errorf("project and environment slugs must use lowercase letters, numbers, and internal hyphens"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if !*yes {
		return previewProjectEnvironmentDelete(client, positional[0], positional[1])
	}
	if err := client.DeleteProjectEnvironmentRetiringDeployments(context.Background(), positional[0], positional[1]); err != nil {
		return printErr("Could not delete environment", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"project": positional[0], "environment": positional[1], "deleted": true}))
	}
	_, _ = fmt.Fprintf(osStdout, "Deleted environment %s of project %s\n", positional[1], positional[0])
	return 0
}

func cmdProjectsEnvironmentProtection(args []string, protected bool) int {
	verb, usage := "unprotect", "usage: gregale environment unprotect <project-slug> <environment-slug>"
	if protected {
		verb, usage = "protect", "usage: gregale environment protect <project-slug> <environment-slug> [--expires-in D] [--notify CHANNEL,...]"
	}
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("projects-environments-"+verb, flag.ContinueOnError)
	req := api.UpdateProjectEnvironmentRequest{Protected: &protected}
	if protected {
		fs.Func("expires-in", "how long a held change waits for a decision, 1h to 336h; default restores 72h", func(v string) error {
			minutes, err := parseChangeExpiry(v)
			req.ChangeExpiryMinutes = &minutes
			return err
		})
		fs.Func("notify", "Slack or email channels told when a change is held, decided or expires; \"\" tells none", func(v string) error {
			channels := splitCommaList(v)
			req.NotifyChannels = &channels
			return nil
		})
	}
	if err := fs.Parse(flags); err != nil || len(positional) != 2 || !api.ValidProjectSlug(positional[0]) || !api.ValidProjectEnvironmentSlug(positional[1]) {
		PrintUsage(os.Stderr, usage, "projects environments")
		return 1
	}
	if err := req.ValidateChangePolicy(); err != nil {
		return printErr("Invalid flags", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	environment, err := client.UpdateProjectEnvironment(context.Background(), positional[0], positional[1], req)
	if err != nil {
		return printErr("Could not update environment protection", err)
	}
	return renderProjectEnvironment(environment)
}

// parseChangeExpiry reads --expires-in as whole minutes; "default" is 0.
func parseChangeExpiry(v string) (int, error) {
	if strings.TrimSpace(v) == "default" {
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d%time.Minute != 0 {
		return 0, fmt.Errorf("--expires-in takes a duration in whole minutes, such as 6h or 90m, or \"default\"")
	}
	return int(d / time.Minute), nil
}

// splitCommaList splits a comma list, dropping blanks.
func splitCommaList(v string) []string {
	out := []string{}
	for _, part := range strings.Split(v, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func renderProjectEnvironment(environment api.ProjectEnvironmentResponse) int {
	if jsonOutput {
		return jsonOut(writeJSON(environment))
	}
	_, _ = fmt.Fprintf(osStdout, "%s\n  protected: %t\n  updated: %s\n", environment.Slug, environment.Protected, environment.UpdatedAt)
	if environment.ChangeExpiryMinutes > 0 {
		_, _ = fmt.Fprintf(osStdout, "  held changes expire after: %s\n", time.Duration(environment.ChangeExpiryMinutes)*time.Minute)
	}
	if len(environment.NotifyChannels) > 0 {
		_, _ = fmt.Fprintf(osStdout, "  notify: %s\n", strings.Join(environment.NotifyChannels, ", "))
	}
	if environment.Clone != nil {
		_, _ = fmt.Fprintf(osStdout, "  cloned from: %s\n  copied: config=%t variables=%d secrets=%d secret references=%d workloads=%d bindings=%d routes=%d policies=%d\n  shared: %s\n",
			environment.ClonedFrom, environment.Clone.ConfigurationCopied, environment.Clone.VariablesCopied,
			environment.Clone.SecretsCopied, environment.Clone.SecretReferencesCopied, environment.Clone.WorkloadsCopied, environment.Clone.BindingsCopied, environment.Clone.RoutesCopied, environment.Clone.PoliciesCopied,
			strings.Join(environment.Clone.SharedResources, ", "))
		if strings.Contains(strings.Join(environment.Clone.SharedResources, ","), "managed_postgres_data") ||
			strings.Contains(strings.Join(environment.Clone.SharedResources, ","), "object_storage_bucket_data") {
			_, _ = fmt.Fprintln(osStdout, "  warning: managed data is shared with the source; credentials are new and environment-scoped")
		}
		if len(environment.Clone.NotCopied) > 0 {
			_, _ = fmt.Fprintf(osStdout, "  not copied: %s; create the ones this environment needs\n",
				strings.ReplaceAll(strings.Join(environment.Clone.NotCopied, ", "), "_", " "))
		}
	}
	return 0
}

func cmdProjectsList(args []string) int {
	if len(args) != 0 {
		PrintUsage(os.Stderr, "usage: gregale project list", "projects")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	projects, err := client.ListProjects(context.Background())
	if err != nil {
		return printErr("Could not list projects", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(projects))
	}
	_, _ = fmt.Fprintf(osStdout, "%-24s %-28s %-18s %s\n", "SLUG", "REPOSITORY", "BRANCH", "WORKLOADS")
	for _, project := range projects {
		_, _ = fmt.Fprintf(osStdout, "%-24s %-28s %-18s %d\n", project.Slug, project.RepoFullName, project.ProductionBranch, project.WorkloadCount)
	}
	return 0
}

func cmdProjectsInfo(args []string) int {
	if len(args) != 1 || !api.ValidProjectSlug(args[0]) {
		PrintUsage(os.Stderr, "usage: gregale project get <slug>", "projects")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	project, err := client.GetProject(ctx, args[0])
	if err != nil {
		return printErr("Could not read project", err)
	}
	if jsonOutput {
		return renderProject(project)
	}
	code := renderProjectParked(project, parkedProjectApps(ctx, client, project.Workloads))
	printProjectRedisCaches(osStdout, projectRedisCaches(ctx, client, projectWorkloadApps(project.Workloads), ""))
	return code
}

// parkedProjectApps loads the parked workloads' apps so project info can say
// why each is parked. The project response carries only the app status, and
// printed the parked app's release as plain "live" (2026-11-12 agent
// feedback). Best effort: an app that fails to load renders as "parked".
func parkedProjectApps(ctx context.Context, client *Client, workloads []api.ProjectWorkloadResponse) map[string]api.AppResponse {
	out := make(map[string]api.AppResponse)
	for _, workload := range workloads {
		if workload.Status != appStatusParked {
			continue
		}
		if app, err := client.GetApp(ctx, workload.Slug); err == nil {
			out[workload.Slug] = app
		}
	}
	return out
}

func cmdProjectsUpdate(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("projects-update", flag.ContinueOnError)
	repo := fs.String("repo", "", "GitHub repository owner/name; empty unbinds")
	branch := fs.String("branch", "", "production branch")
	if err := fs.Parse(flags); err != nil || len(positional) != 1 {
		PrintUsage(os.Stderr, "usage: gregale project update <slug> [--repo owner/name] [--branch main]", "projects")
		return 1
	}
	if !api.ValidProjectSlug(positional[0]) {
		return printErr("Invalid project slug", fmt.Errorf("%q does not match the project slug contract", positional[0]))
	}
	seen := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { seen[f.Name] = true })
	if !seen["repo"] && !seen["branch"] {
		PrintUsage(os.Stderr, "projects update requires --repo or --branch", "projects")
		return 1
	}
	req := api.UpdateProjectRequest{}
	if seen["repo"] {
		req.RepoFullName = repo
	}
	if seen["branch"] {
		req.ProductionBranch = branch
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	project, err := client.UpdateProject(context.Background(), positional[0], req)
	if err != nil {
		return printErr("Could not update project", err)
	}
	return renderProject(project)
}

func cmdProjectsRemove(args []string) int {
	flags, positional := splitArgsForFlags(args, "dry-run", "yes", "detach-services")
	fs := newFlagSet("projects-rm", flag.ContinueOnError)
	dryRun := fs.Bool("dry-run", false, "preview affected state")
	yes := fs.Bool("yes", false, "confirm project deletion")
	detach := fs.Bool("detach-services", false, "delete even though its services call each other by name")
	if err := fs.Parse(flags); err != nil || len(positional) != 1 || (*dryRun == *yes) {
		PrintUsage(os.Stderr, "usage: gregale projects rm <slug> (--dry-run | --yes [--detach-services])", "projects")
		return 1
	}
	if !api.ValidProjectSlug(positional[0]) {
		return printErr("Invalid project slug", fmt.Errorf("%q does not match the project slug contract", positional[0]))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	preview, err := client.PreviewDeleteProject(context.Background(), positional[0])
	if err != nil {
		return printErr("Preview failed", err)
	}
	calls := projectServiceCalls(preview.Workloads)
	if *dryRun {
		if jsonOutput {
			return jsonOut(writeJSON(preview))
		}
		_, _ = fmt.Fprintf(osStdout, "Project %s: %d workloads will be detached; %d domains, %d env values, and %d crons remain on those apps.\n",
			preview.Project.Slug, len(preview.Workloads), preview.DomainCount, preview.EnvCount, preview.CronCount)
		if len(calls) > 0 {
			_, _ = fmt.Fprintf(osStdout, "Detached apps cannot call each other by service name; these calls stop working: %s.\n", strings.Join(calls, ", "))
		}
		return 0
	}
	// Detached apps lose service-name resolution at once, so deleting a
	// project whose services call each other is an outage unless they no
	// longer call each other by name (ADR-20261104221217).
	if len(calls) > 0 && !*detach {
		return printErr("Project services call each other", fmt.Errorf(
			"deleting %s detaches its services, and these calls stop working: %s. Delete the services instead (gregale app delete), or add --detach-services if they no longer call each other by name",
			positional[0], strings.Join(calls, ", ")))
	}
	deleteProject := client.DeleteProject
	if *detach {
		deleteProject = client.DeleteProjectDetachingServices
	}
	if err := deleteProject(context.Background(), positional[0]); err != nil {
		return printErr("Could not delete project", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"slug": positional[0], "deleted": true, "workloads_detached": len(preview.Workloads)}))
	}
	PrintOK(osStdout, "Deleted project %s; detached %d workloads", positional[0], len(preview.Workloads))
	return 0
}

// projectServiceCalls lists each "caller -> service" call the project's
// services declare; each stops resolving once they are detached.
func projectServiceCalls(workloads []api.ProjectWorkloadResponse) []string {
	var calls []string
	for _, workload := range workloads {
		for _, service := range workload.DependsOn {
			calls = append(calls, orDash(workload.WorkloadName)+" -> "+service)
		}
	}
	sort.Strings(calls)
	return calls
}

func renderProject(project api.ProjectResponse) int {
	return renderProjectParked(project, nil)
}

// renderProjectParked renders a project; parked maps a parked workload's slug
// to its app, for the parked reason.
func renderProjectParked(project api.ProjectResponse, parked map[string]api.AppResponse) int {
	if jsonOutput {
		return jsonOut(writeJSON(project))
	}
	_, _ = fmt.Fprintf(osStdout, "%s\n  repository: %s\n  production branch: %s\n  scan source: %s\n  workloads: %d\n  exclusions: %s\n  last deploy: %s\n  last build: %s\n",
		project.Slug, orDash(project.RepoFullName), orDash(project.ProductionBranch), orDash(project.ScanSource),
		len(project.Workloads), orDash(strings.Join(project.Exclusions, ", ")), orDash(project.LastReconciliationStatus), orDash(project.LastBuildStatus))
	printProjectServices(osStdout, project.Workloads, parked)
	for _, workload := range project.Workloads {
		if app, ok := parked[workload.Slug]; ok {
			writeParkedNotice(osStdout, app)
		}
	}
	return 0
}

// printProjectServices lists each service with its app, its latest
// deployment and the services it declares it calls (ADR-20261026193018).
// projectWorkloadDeploymentStatus is the DEPLOYMENT cell: the latest
// release's status, plus the parked state when the app is parked, so a
// liveness-parked service no longer reads as plain "live".
func projectWorkloadDeploymentStatus(workload api.ProjectWorkloadResponse, parked map[string]api.AppResponse) string {
	status := orDash(workload.DeploymentStatus)
	if status == "live" && workload.TrafficPercent > 0 && workload.TrafficPercent < 100 {
		status = fmt.Sprintf("live/%d%%", workload.TrafficPercent)
	}
	if workload.Status != appStatusParked {
		return status
	}
	label := "parked"
	if app, ok := parked[workload.Slug]; ok {
		label = appParkedLabel(app)
	}
	return status + " (" + label + ")"
}

func printProjectServices(w io.Writer, workloads []api.ProjectWorkloadResponse, parked map[string]api.AppResponse) {
	if len(workloads) == 0 {
		return
	}
	_, _ = fmt.Fprintln(w, "  services:")
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "    NAME\tAPP\tDEPLOYMENT\tCALLS")
	for _, workload := range workloads {
		_, _ = fmt.Fprintf(tw, "    %s\t%s\t%s\t%s\n", orDash(workload.WorkloadName), workload.Slug,
			projectWorkloadDeploymentStatus(workload, parked), orDash(strings.Join(workload.DependsOn, ", ")))
	}
	_ = tw.Flush()
}

// printEnvironmentDeletionPlan names the data a delete destroys. A server
// that does not send the plan gets a warning instead of silence.
func printEnvironmentDeletionPlan(w io.Writer, plan *api.ProjectEnvironmentDeletionPlan) {
	switch {
	case plan == nil:
		_, _ = fmt.Fprintln(w, "This server does not list managed data; databases and buckets copied for the environment are also deleted.")
	case plan.BranchCopies:
		_, _ = fmt.Fprintln(w, "The branch's own copies of databases and buckets are deleted with their data; the parent's stay.")
	case len(plan.Databases)+len(plan.Buckets) > 0:
		_, _ = fmt.Fprintln(w, "These copies are permanently deleted with their data:")
		for _, database := range plan.Databases {
			_, _ = fmt.Fprintf(w, "  database  %s\n", database.Name)
		}
		for _, bucket := range plan.Buckets {
			_, _ = fmt.Fprintf(w, "  bucket    %s\n", bucket.Name)
		}
	}
}

// previewProjectEnvironmentDelete lists the deployments a confirmed delete
// would stop and remove, then exits 1 without deleting anything.
func previewProjectEnvironmentDelete(client *api.Client, project, environment string) int {
	releases, err := client.GetProjectEnvironmentReleases(context.Background(), project, environment)
	if err != nil {
		return printErr("Could not read environment", err)
	}
	var live []api.ProjectEnvironmentReleaseWorkloadResponse
	for _, workload := range releases.Workloads {
		if workload.DeploymentID != "" {
			live = append(live, workload)
		}
	}
	planned, err := client.GetProjectEnvironmentDeletionPlan(context.Background(), project, environment)
	if err != nil {
		return printErr("Could not read what a delete would remove", err)
	}
	if jsonOutput {
		_ = writeJSON(map[string]any{"project": project, "environment": environment, "deleted": false, "would_remove": live, "would_delete_data": planned.Deletion})
		return 1
	}
	_, _ = fmt.Fprintf(os.Stderr, "Deleting environment %s of project %s also stops and removes %d deployment(s):\n", environment, project, len(live))
	for _, workload := range live {
		_, _ = fmt.Fprintf(os.Stderr, "  %s  %s  %s\n", workload.WorkloadSlug, workload.DeploymentID, workload.Status)
	}
	printEnvironmentDeletionPlan(os.Stderr, planned.Deletion)
	if caches := environmentRedisCaches(client, project, environment); len(caches) > 0 {
		_, _ = fmt.Fprintf(os.Stderr, "Its Redis cache bindings go with it; the caches themselves stay (gregale redis delete NAME removes one):\n")
		for _, cache := range caches {
			_, _ = fmt.Fprintf(os.Stderr, "  %s  bound to %s\n", cache.Name, strings.Join(cache.Bound, ", "))
		}
	}
	_, _ = fmt.Fprintf(os.Stderr, "Repeat with --yes to delete: gregale environment delete %s %s --yes\n", project, environment)
	return 1
}
