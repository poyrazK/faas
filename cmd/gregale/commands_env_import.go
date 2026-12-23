// adr: 20261206204353

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretimport"
)

// secretImportRunner runs the provider CLI; tests swap it for a fake.
var secretImportRunner secretimport.Runner = secretimport.ExecRunner{}

// secretImportFetchTimeout bounds the provider CLI, including an interactive
// sign-in.
const secretImportFetchTimeout = 5 * time.Minute

// importCleanupTimeout bounds removing plain copies after the writes.
const importCleanupTimeout = 30 * time.Second

const envImportUsage = "usage: gregale env import <doppler:<project>/<config> | op://<vault>/<item> | aws-sm:<secret-id> | vault:<path>> [--app <slug> [--scope <scope>] | --project-env <project>/<environment> | --secret-group <name> [--org <org>]] [--overwrite] [--only KEY,...] [--prefix P] [--skip-invalid] [--key NAME] [--restart] [--dry-run]"

// envImportReceipt is `env import`'s JSON. It never carries a value.
type envImportReceipt struct {
	Source           string   `json:"source"`
	Provider         string   `json:"provider"`
	Target           string   `json:"target"`
	TargetKind       string   `json:"target_kind"`
	Result           string   `json:"result"`
	DryRun           bool     `json:"dry_run,omitempty"`
	LimitWarning     string   `json:"limit_warning,omitempty"`
	Warnings         []string `json:"warnings,omitempty"`
	Created          []string `json:"created"`
	Overwritten      []string `json:"overwritten"`
	SkippedExisting  []string `json:"skipped_existing"`
	SkippedInvalid   []string `json:"skipped_invalid"`
	SkippedEmpty     []string `json:"skipped_empty"`
	Written          []string `json:"written"`
	FailedKey        string   `json:"failed_key,omitempty"`
	RestartRequested bool     `json:"restart_requested,omitempty"`
	WakeID           string   `json:"wake_id,omitempty"`
	Restarted        []string `json:"restarted,omitempty"`
}

type envImportOptions struct {
	source                 secretimport.Source
	awsKey                 string
	plan                   secretimport.PlanOptions
	dryRun, restart        bool
	app, scope, projectEnv string
	group, org             string
	appSource, scopeSource string
}

// importTarget is one place imported values are sealed into.
type importTarget interface {
	kind() string
	describe() string
	// existing lists the target's keys of both kinds.
	existing(ctx context.Context) (importExisting, error)
	// valueLimit is the owner plan's per-value byte limit; 0 when it cannot
	// be read (the server still enforces it).
	valueLimit(ctx context.Context) int
	write(ctx context.Context, key, value string) error
	// cleanup removes plain copies of the overwritten keys that were sealed;
	// it runs even after a failed write (one kind per key).
	cleanup(ctx context.Context, sealed []string) error
	// finish applies the written keys (restart, reach report).
	finish(ctx context.Context, written []string, restart bool, receipt *envImportReceipt) error
}

// importExisting is what a target holds before the import.
type importExisting struct {
	all    map[string]bool // keys of either kind
	sealed map[string]bool // sealed keys; the rest of all are plain
	count  int             // sealed keys the plan limit counts
	limit  int             // 0: not known
}

// newSealed counts the keys the plan adds to the sealed count: new keys and
// overwritten plain keys, which become sealed.
func (e importExisting) newSealed(plan secretimport.Plan) int {
	n := len(plan.Create)
	for _, p := range plan.Overwrite {
		if !e.sealed[p.Key] {
			n++
		}
	}
	return n
}

func envImport(args []string) int {
	opts, ok := parseEnvImportFlags(args)
	if !ok {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	target, err := newImportTarget(client, opts)
	if err != nil {
		return printErr("Invalid import target", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pairs, code := fetchImportPairs(ctx, opts)
	if code != 0 {
		return code
	}
	existing, err := target.existing(ctx)
	if err != nil {
		return printErr("Could not read the keys already in "+target.describe(), err)
	}
	opts.plan.ValueMaxBytes = target.valueLimit(ctx)
	plan, planErr := secretimport.BuildPlan(pairs, existing.all, opts.plan)
	receipt := newEnvImportReceipt(opts, target, plan)
	limitErr := errors.Join(planErr, importLimitError(target, existing, plan), plan.TooLargeError())
	if opts.dryRun {
		// A dry run still shows the plan, so the keys for --only can be picked.
		if limitErr != nil {
			receipt.LimitWarning = strings.ReplaceAll(limitErr.Error(), "\n", "; ")
		}
		return finishEnvImportDryRun(receipt)
	}
	if limitErr != nil {
		return printErr("Nothing imported", fmt.Errorf("%s; nothing was written", strings.ReplaceAll(limitErr.Error(), "\n", "; ")))
	}
	return applyEnvImport(ctx, target, plan, opts, receipt)
}

// importLimitError reports a plan that would pass the target's sealed-key
// limit, or nil.
func importLimitError(target importTarget, existing importExisting, plan secretimport.Plan) error {
	adds := existing.newSealed(plan)
	if existing.limit <= 0 || existing.count+adds <= existing.limit {
		return nil
	}
	return fmt.Errorf("%s allows %d sealed key(s); it has %d and the import adds %d (overwritten plain keys become sealed); import fewer keys with --only, or see %s/secrets",
		target.describe(), existing.limit, existing.count, adds, cliDocsURL)
}

func parseEnvImportFlags(args []string) (envImportOptions, bool) {
	fs := newFlagSet("env import", flag.ContinueOnError)
	var opts envImportOptions
	var only string
	fs.StringVar(&opts.app, "app", "", "app slug (defaults to linked context)")
	fs.StringVar(&opts.scope, "scope", "", "env scope (defaults to linked project environment)")
	fs.StringVar(&opts.projectEnv, "project-env", "", "import into a project environment: <project>/<environment>")
	fs.StringVar(&opts.group, "secret-group", "", "import into an existing secret group")
	fs.StringVar(&opts.org, "org", "", "organization that owns the secret group")
	fs.BoolVar(&opts.plan.Overwrite, "overwrite", false, "replace keys that already exist (their old value stays in history)")
	fs.StringVar(&only, "only", "", "import just these comma-separated keys (after --prefix)")
	fs.StringVar(&opts.plan.Prefix, "prefix", "", "prepend this to every imported key")
	fs.BoolVar(&opts.plan.SkipInvalid, "skip-invalid", false, "skip source keys that are not valid Gregale keys instead of stopping")
	fs.StringVar(&opts.awsKey, "key", "", "store a whole AWS secret string under this key")
	fs.BoolVar(&opts.restart, "restart", false, "restart the app (or the group's linked apps) after importing")
	fs.BoolVar(&opts.dryRun, "dry-run", false, "show what would be created, skipped or overwritten without writing")
	if err := parseInterspersed(fs, args); err != nil {
		return opts, false
	}
	if fs.NArg() != 1 {
		PrintUsage(osStderr, envImportUsage, "env")
		return opts, false
	}
	src, err := secretimport.ParseSource(fs.Arg(0))
	if err != nil {
		printErr("Invalid import source", err)
		return opts, false
	}
	opts.source = src
	if only != "" {
		for _, k := range strings.Split(only, ",") {
			if k = strings.TrimSpace(k); k != "" {
				opts.plan.Only = append(opts.plan.Only, k)
			}
		}
	}
	if opts.awsKey != "" {
		// --skip-invalid must not drop the one key the user named.
		if problem := api.ValidateSecretKey(opts.plan.Prefix + opts.awsKey); problem != nil {
			printErr("Invalid --key", fmt.Errorf("%s: %s", opts.plan.Prefix+opts.awsKey, problem.Detail))
			return opts, false
		}
	}
	if opts.awsKey != "" && src.Provider != secretimport.AWSSM {
		printErr("Invalid --key", errors.New("--key names the key of a plain-string AWS Secrets Manager secret"))
		return opts, false
	}
	return opts, resolveEnvImportTarget(&opts)
}

// resolveEnvImportTarget checks that at most one target is named and fills
// the app target from the linked context when none is.
func resolveEnvImportTarget(opts *envImportOptions) bool {
	named := 0
	for _, set := range []bool{opts.app != "" || opts.scope != "", opts.projectEnv != "", opts.group != ""} {
		if set {
			named++
		}
	}
	if named > 1 {
		printErr("Invalid import target", errors.New("name one of --app/--scope, --project-env or --secret-group"))
		return false
	}
	if opts.org != "" && opts.group == "" {
		printErr("Invalid --org", errors.New("--org applies to --secret-group"))
		return false
	}
	if opts.restart && opts.projectEnv != "" {
		printErr("Invalid --restart", fmt.Errorf("the services of %s read imported values at their next boot; to apply them now, run `gregale app restart <app> --fresh` for each of its services", opts.projectEnv))
		return false
	}
	if opts.projectEnv != "" || opts.group != "" {
		return true
	}
	resolved, err := resolveAppFlagOrContext(opts.app)
	opts.appSource = targetValueSource(opts.app, resolved)
	if err != nil && !errors.Is(err, errProjectContextNotFound) {
		printErr("Could not read local project context", err)
		return false
	}
	opts.app = resolved
	if opts.app == "" {
		PrintUsage(osStderr, envImportUsage+" (or run `gregale link <project-slug>`)", "env")
		return false
	}
	scope, err := resolveEnvironmentFlagOrContext(opts.scope)
	if err != nil {
		printErr("Could not read local project context", err)
		return false
	}
	opts.scopeSource = targetValueSource(opts.scope, scope)
	opts.scope = scope
	return true
}

func fetchImportPairs(ctx context.Context, opts envImportOptions) ([]secretimport.Pair, int) {
	ctx, cancel := context.WithTimeout(ctx, secretImportFetchTimeout)
	defer cancel()
	pairs, err := secretimport.Fetch(ctx, secretImportRunner, opts.source, opts.awsKey)
	if errors.Is(err, secretimport.ErrCLIMissing) {
		return nil, printErr("Provider CLI not found", fmt.Errorf("%w; %s (see %s/secrets#import-from-another-secret-manager); nothing was written", err, opts.source.Provider.InstallHint(), cliDocsURL))
	}
	if err != nil {
		return nil, printErr("Could not read "+opts.source.Ref, fmt.Errorf("%w; nothing was written", err))
	}
	if len(pairs) == 0 {
		return nil, printErr("Nothing to import", fmt.Errorf("%s holds no keys", opts.source.Ref))
	}
	return pairs, 0
}

func newEnvImportReceipt(opts envImportOptions, target importTarget, plan secretimport.Plan) envImportReceipt {
	return envImportReceipt{
		Source: opts.source.Ref, Provider: string(opts.source.Provider),
		Target: target.describe(), TargetKind: target.kind(), Result: "applied", DryRun: opts.dryRun,
		Created: secretimport.Keys(plan.Create), Overwritten: secretimport.Keys(plan.Overwrite),
		SkippedExisting: plan.SkippedExisting, SkippedInvalid: plan.SkippedInvalid, SkippedEmpty: plan.SkippedEmpty,
		Written: []string{}, Warnings: platformOwnedImportNotes(plan),
	}
}

// platformOwnedImportNotes lists, for the keys an import writes, those the
// app never receives as set (PORT, the FAAS_* identity variables). The plan
// shows them in a dry run too, not only after the write.
func platformOwnedImportNotes(plan secretimport.Plan) []string {
	var notes []string
	for _, p := range plan.Writes() {
		if note := platformOwnedEnvKeyNote(p.Key); note != "" {
			notes = append(notes, note)
		}
	}
	return notes
}

func finishEnvImportDryRun(receipt envImportReceipt) int {
	receipt.Result = "dry_run"
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	printEnvImportPlan(receipt)
	if receipt.LimitWarning != "" {
		PrintWarn(osStdout, "The import would fail: %s.", receipt.LimitWarning)
	}
	_, _ = fmt.Fprintln(osStdout, "Dry run: nothing was written.")
	return 0
}

func printEnvImportPlan(r envImportReceipt) {
	_, _ = fmt.Fprintf(osStdout, "Import %s into %s\n", r.Source, r.Target)
	rows := []struct {
		label, note string
		keys        []string
	}{
		{"create", "", r.Created},
		{"overwrite", " (old value kept in history)", r.Overwritten},
		{"skip", " (exists; --overwrite replaces it)", r.SkippedExisting},
		{"skip", " (empty value)", r.SkippedEmpty},
		{"skip", " (not a valid key)", r.SkippedInvalid},
	}
	for _, row := range rows {
		for _, k := range row.keys {
			note := row.note
			if row.label != "skip" && platformOwnedEnvKeyNote(k) != "" {
				note += " (saved, but Gregale sets it at runtime)"
			}
			_, _ = fmt.Fprintf(osStdout, "  %-9s  %s%s\n", row.label, k, note)
		}
	}
}

func applyEnvImport(ctx context.Context, target importTarget, plan secretimport.Plan, opts envImportOptions, receipt envImportReceipt) int {
	if opts.app != "" {
		printMutationTarget(opts.app, opts.scope, opts.appSource, opts.scopeSource)
	}
	if !jsonOutput {
		printEnvImportPlan(receipt)
	}
	var writeErr error
	for _, p := range plan.Writes() {
		if writeErr = target.write(ctx, p.Key, p.Value); writeErr != nil {
			receipt.Result, receipt.FailedKey = "partial", p.Key
			break
		}
		receipt.Written = append(receipt.Written, p.Key)
	}
	// Overwritten keys sealed so far lose their plain copies even when a
	// later write failed, so no key is left as both kinds.
	// Its own context: after Ctrl-C the import's context is cancelled, and
	// the cleanup must still run.
	cleanupCtx, cancelCleanup := context.WithTimeout(context.WithoutCancel(ctx), importCleanupTimeout)
	defer cancelCleanup()
	if err := target.cleanup(cleanupCtx, writtenOverwrites(receipt)); err != nil {
		writeErr = errors.Join(writeErr, err)
		if receipt.Result == "applied" {
			receipt.Result = "cleanup_failed"
		}
	}
	if writeErr != nil {
		if opts.restart {
			writeErr = fmt.Errorf("%w; nothing was restarted", writeErr)
		}
		return envImportFailure(receipt, writeErr)
	}
	if len(receipt.Written) == 0 {
		return finishEmptyEnvImport(receipt, opts.restart)
	}
	if err := target.finish(ctx, receipt.Written, opts.restart, &receipt); err != nil {
		receipt.Result = "finish_failed"
		return envImportFailure(receipt, err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	_, _ = fmt.Fprintf(osStdout, "Imported %d key(s) into %s, sealed.\n", len(receipt.Written), receipt.Target)
	if receipt.RestartRequested {
		_, _ = fmt.Fprintf(osStdout, "Restart requested (wake_id=%s).\n", receipt.WakeID)
	}
	return 0
}

// writtenOverwrites lists the overwritten keys that were written.
func writtenOverwrites(r envImportReceipt) []string {
	written := map[string]bool{}
	for _, k := range r.Written {
		written[k] = true
	}
	var out []string
	for _, k := range r.Overwritten {
		if written[k] {
			out = append(out, k)
		}
	}
	return out
}

// finishEmptyEnvImport reports an import that wrote nothing, and says that a
// requested restart was skipped.
func finishEmptyEnvImport(receipt envImportReceipt, restart bool) int {
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	_, _ = fmt.Fprintf(osStdout, "Nothing to import into %s.\n", receipt.Target)
	if restart {
		PrintWarn(osStdout, "No key was written, so nothing was restarted.")
	}
	return 0
}

func envImportFailure(receipt envImportReceipt, err error) int {
	if jsonOutput {
		if code := jsonOut(writeJSON(receipt)); code != 0 {
			return code
		}
	}
	if len(receipt.Written) == 0 {
		return printErr("Import failed at "+receipt.FailedKey, fmt.Errorf("%w; nothing was written", err))
	}
	return printErr("Import stopped", fmt.Errorf("%w; already imported: %s", err, strings.Join(receipt.Written, ", ")))
}

func newImportTarget(client *api.Client, opts envImportOptions) (importTarget, error) {
	switch {
	case opts.group != "":
		return &groupImportTarget{client: client, org: opts.org, name: opts.group}, nil
	case opts.projectEnv != "":
		project, environment, ok := strings.Cut(opts.projectEnv, "/")
		if !ok || project == "" || environment == "" || strings.Contains(environment, "/") {
			return nil, errors.New("--project-env wants <project>/<environment>")
		}
		return &projectEnvImportTarget{client: client, project: project, environment: environment}, nil
	}
	scope := scopeOrDefault(opts.scope)
	if problem := api.ValidateScope(scope); problem != nil {
		return nil, errors.New(problem.Detail)
	}
	return &appImportTarget{client: client.WithKindChangeNotice(printKindChange), app: opts.app, scope: opts.scope}, nil
}

type appImportTarget struct {
	client     *api.Client
	app, scope string
}

func (t *appImportTarget) kind() string { return "app" }
func (t *appImportTarget) describe() string {
	return fmt.Sprintf("app %s (scope %s)", t.app, scopeOrDefault(t.scope))
}

func (t *appImportTarget) existing(ctx context.Context) (importExisting, error) {
	list, err := t.client.ListSecretsWithScope(ctx, t.app, t.scope)
	if err != nil {
		return importExisting{}, err
	}
	out := importExisting{all: map[string]bool{}, sealed: map[string]bool{}, count: list.Count, limit: list.Quota}
	for _, s := range list.Secrets {
		if scopeOrDefault(s.Scope) == scopeOrDefault(t.scope) {
			out.all[s.Key], out.sealed[s.Key] = true, true
		}
	}
	// Names only: the import never needs a plain variable's value.
	plain, err := t.client.GetAppsSlugEnvWithScope(ctx, t.app, t.scope)
	if err != nil {
		return importExisting{}, fmt.Errorf("plain variables: %w", err)
	}
	for _, row := range plain.Env {
		out.all[row.Key] = true
	}
	return out, nil
}

func (t *appImportTarget) write(ctx context.Context, key, value string) error {
	return t.client.SetSecretWithScope(ctx, t.app, key, value, t.scope)
}

// cleanup has nothing to do: the API replaces a plain key's kind in the same
// write (replace_kind).
func (t *appImportTarget) cleanup(context.Context, []string) error { return nil }

func (t *appImportTarget) finish(ctx context.Context, _ []string, restart bool, receipt *envImportReceipt) error {
	if !jsonOutput {
		printConfigGuardNotice(ctx, t.client, t.app, t.scope)
	}
	if !restart {
		if !jsonOutput {
			PrintWarn(osStdout, "Imported values apply on the next cold wake; running instances keep their current environment. Use --restart to apply now.")
		}
		return nil
	}
	// Same as `env push --restart`: a fresh restart (a snapshot one would keep
	// the old environment in process memory), success for a parked app, and a
	// wait until the rolling refresh is done.
	wakeID, parked, err := restartAfterSecretChange(ctx, t.client, t.app, t.scope)
	if err != nil {
		return fmt.Errorf("restart %s: %w", t.app, err)
	}
	if parked {
		receipt.Warnings = append(receipt.Warnings, parkedSecretChangeNote)
		if !jsonOutput {
			PrintOK(osStdout, "%s", parkedSecretChangeNote)
		}
		return nil
	}
	receipt.RestartRequested, receipt.WakeID = true, wakeID
	if err := waitSecretRestart(ctx, t.client, t.app, wakeID); err != nil {
		return fmt.Errorf("restart %s: %w", t.app, err)
	}
	return nil
}

func (t *appImportTarget) valueLimit(ctx context.Context) int {
	info, err := t.client.GetApp(ctx, t.app)
	if err != nil {
		return 0
	}
	return planValueLimit(string(info.ResourcePlan))
}

// planValueLimit is a plan's per-secret value limit, or 0 for an unknown plan.
func planValueLimit(plan string) int {
	limits, ok := api.LimitsFor(api.Plan(plan))
	if !ok {
		return 0
	}
	return limits.SecretValueMaxBytes
}

// accountValueLimit reads the caller's own plan.
func accountValueLimit(ctx context.Context, client *api.Client) int {
	account, err := client.Whoami(ctx)
	if err != nil {
		return 0
	}
	return planValueLimit(account.Plan)
}

type projectEnvImportTarget struct {
	client               *api.Client
	project, environment string
}

func (t *projectEnvImportTarget) kind() string { return "project_environment" }
func (t *projectEnvImportTarget) describe() string {
	return fmt.Sprintf("project environment %s/%s", t.project, t.environment)
}

func (t *projectEnvImportTarget) existing(ctx context.Context) (importExisting, error) {
	sealed, err := t.client.ListProjectEnvironmentSecrets(ctx, t.project, t.environment)
	if err != nil {
		return importExisting{}, err
	}
	out := importExisting{all: map[string]bool{}, sealed: map[string]bool{}, count: len(sealed.Secrets), limit: sealed.Limit}
	for _, s := range sealed.Secrets {
		out.all[s.Key], out.sealed[s.Key] = true, true
	}
	config, err := t.client.GetProjectEnvironmentConfig(ctx, t.project, t.environment)
	if err != nil {
		return importExisting{}, fmt.Errorf("configuration: %w", err)
	}
	plain, err := api.ProjectEnvironmentConfigEnv(config.Values)
	if err != nil {
		return importExisting{}, fmt.Errorf("configuration: %w", err)
	}
	for k := range plain {
		out.all[k] = true
	}
	return out, nil
}

// valueLimit is the caller's own plan: the project secrets API seals with
// the calling account's limits (pkg/apid/projectsecrets).
func (t *projectEnvImportTarget) valueLimit(ctx context.Context) int {
	return accountValueLimit(ctx, t.client)
}

func (t *projectEnvImportTarget) write(ctx context.Context, key, value string) error {
	_, err := t.client.SetProjectEnvironmentSecret(ctx, t.project, t.environment, key, value)
	return err
}

// cleanup drops plain copies of the overwritten keys now sealed: one kind
// per key.
func (t *projectEnvImportTarget) cleanup(ctx context.Context, overwritten []string) error {
	if len(overwritten) == 0 {
		return nil
	}
	removed, err := editEnvironmentConfig(ctx, t.client, t.project, t.environment, func(doc map[string]json.RawMessage) bool {
		changed := false
		for _, k := range overwritten {
			if _, ok := doc[k]; ok && api.ProjectEnvironmentConfigEnvKey(k) {
				delete(doc, k)
				changed = true
			}
		}
		return changed
	})
	if err != nil {
		return fmt.Errorf("sealed the values, but could not remove their plain copies (%w); remove them with `gregale environment env unset %s %s KEY --plain`", err, t.project, t.environment)
	}
	for _, k := range overwritten {
		if removed[k] {
			printKindChange(k, false)
		}
	}
	return nil
}

// finish has nothing to apply: services read the values at their next boot.
func (t *projectEnvImportTarget) finish(context.Context, []string, bool, *envImportReceipt) error {
	if !jsonOutput {
		_, _ = fmt.Fprintln(osStdout, "Services of the environment read the imported values at their next boot.")
	}
	return nil
}

type groupImportTarget struct {
	client    *api.Client
	org, name string
	written   []api.SecretGroupValueResponse
}

func (t *groupImportTarget) kind() string { return "secret_group" }
func (t *groupImportTarget) describe() string {
	if t.org != "" {
		return fmt.Sprintf("secret group %s (org %s)", t.name, t.org)
	}
	return "secret group " + t.name
}

func (t *groupImportTarget) existing(ctx context.Context) (importExisting, error) {
	group, err := t.client.GetSecretGroup(ctx, t.org, t.name)
	if err != nil {
		return importExisting{}, err
	}
	out := importExisting{all: map[string]bool{}, sealed: map[string]bool{}, count: len(group.Values), limit: group.KeyLimit}
	for _, v := range group.Values {
		out.all[v.Key], out.sealed[v.Key] = true, true
	}
	return out, nil
}

func (t *groupImportTarget) valueLimit(ctx context.Context) int {
	if t.org == "" {
		return accountValueLimit(ctx, t.client)
	}
	org, err := t.client.GetOrg(ctx, t.org)
	if err != nil {
		return 0
	}
	return planValueLimit(org.Plan)
}

func (t *groupImportTarget) write(ctx context.Context, key, value string) error {
	out, err := t.client.SetSecretGroupValue(ctx, t.org, t.name, key, value)
	if err == nil {
		t.written = append(t.written, out)
	}
	return err
}

// cleanup has nothing to do: a group holds only sealed values.
func (t *groupImportTarget) cleanup(context.Context, []string) error { return nil }

func (t *groupImportTarget) finish(ctx context.Context, _ []string, restart bool, receipt *envImportReceipt) error {
	groupReceipt, err := secretGroupWriteReceipt(ctx, t.client, t.org, t.name, t.written, restart)
	receipt.Restarted = groupReceipt.Restarted
	if err != nil {
		return err
	}
	if !jsonOutput {
		printSecretGroupReach(groupReceipt.Reach, groupReceipt.Restarted)
	}
	return nil
}
