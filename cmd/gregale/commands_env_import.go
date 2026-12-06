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

const envImportUsage = "usage: gregale env import <doppler:<project>/<config> | op://<vault>/<item> | aws-sm:<secret-id> | vault:<path>> [--app <slug> [--scope <scope>] | --project-env <project>/<environment> | --secret-group <name> [--org <org>]] [--overwrite] [--only KEY,...] [--prefix P] [--skip-invalid] [--key NAME] [--restart] [--dry-run]"

// envImportReceipt is `env import`'s JSON. It never carries a value.
type envImportReceipt struct {
	Source           string   `json:"source"`
	Provider         string   `json:"provider"`
	Target           string   `json:"target"`
	TargetKind       string   `json:"target_kind"`
	Result           string   `json:"result"`
	DryRun           bool     `json:"dry_run,omitempty"`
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
	// existing lists the target's keys of both kinds and the sealed count
	// and limit that new keys count against (limit 0: not known).
	existing(ctx context.Context) (keys map[string]bool, count, limit int, err error)
	write(ctx context.Context, key, value string) error
	// finish applies the written keys (restart, plain-copy removal).
	finish(ctx context.Context, written []string, overwritten []string, restart bool, receipt *envImportReceipt) error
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
	keys, count, limit, err := target.existing(ctx)
	if err != nil {
		return printErr("Could not read the keys already in "+target.describe(), err)
	}
	plan, err := secretimport.BuildPlan(pairs, keys, opts.plan)
	if err != nil {
		return printErr("Nothing imported", err)
	}
	if limit > 0 && count+len(plan.Create) > limit {
		return printErr("Import would pass the plan limit", fmt.Errorf("%s allows %d sealed key(s); it has %d and the import adds %d; import fewer keys with --only, or see %s/secrets; nothing was written",
			target.describe(), limit, count, len(plan.Create), cliDocsURL))
	}
	receipt := newEnvImportReceipt(opts, target, plan)
	if opts.dryRun {
		return finishEnvImportDryRun(receipt)
	}
	return applyEnvImport(ctx, target, plan, opts, receipt)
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
	fs.StringVar(&opts.awsKey, "key", "", "key name for a plain-string AWS secret")
	fs.BoolVar(&opts.restart, "restart", false, "restart the app (or the group's linked apps) after importing")
	fs.BoolVar(&opts.dryRun, "dry-run", false, "show what would be created, skipped or overwritten without writing")
	if err := parseInterspersed(fs, args); err != nil {
		return opts, false
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, envImportUsage, "env")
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
		printErr("Invalid --restart", errors.New("project environment services read imported values at their next boot; restart them with `gregale restart`"))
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
		PrintUsage(os.Stderr, envImportUsage+" (or run `gregale link <project-slug>`)", "env")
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
		return nil, printErr("Provider CLI not found", fmt.Errorf("%w; %s; nothing was written", err, opts.source.Provider.InstallHint()))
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
		Written: []string{},
	}
}

func finishEnvImportDryRun(receipt envImportReceipt) int {
	receipt.Result = "dry_run"
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	printEnvImportPlan(receipt)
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
			_, _ = fmt.Fprintf(osStdout, "  %-9s  %s%s\n", row.label, k, row.note)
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
	for _, p := range plan.Writes() {
		if err := target.write(ctx, p.Key, p.Value); err != nil {
			receipt.Result, receipt.FailedKey = "partial", p.Key
			return envImportFailure(receipt, err)
		}
		receipt.Written = append(receipt.Written, p.Key)
	}
	if err := target.finish(ctx, receipt.Written, receipt.Overwritten, opts.restart, &receipt); err != nil {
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

func (t *appImportTarget) existing(ctx context.Context) (map[string]bool, int, int, error) {
	list, err := t.client.ListSecretsWithScope(ctx, t.app, t.scope)
	if err != nil {
		return nil, 0, 0, err
	}
	keys := map[string]bool{}
	for _, s := range list.Secrets {
		if scopeOrDefault(s.Scope) == scopeOrDefault(t.scope) {
			keys[s.Key] = true
		}
	}
	plain, err := t.client.GetAppsSlugEnvValues(ctx, t.app, t.scope)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("plain variables: %w", err)
	}
	for _, row := range plain.Env {
		keys[row.Key] = true
	}
	return keys, list.Count, list.Quota, nil
}

func (t *appImportTarget) write(ctx context.Context, key, value string) error {
	return t.client.SetSecretWithScope(ctx, t.app, key, value, t.scope)
}

func (t *appImportTarget) finish(ctx context.Context, written, _ []string, restart bool, receipt *envImportReceipt) error {
	if len(written) == 0 {
		return nil
	}
	if !jsonOutput {
		printConfigGuardNotice(ctx, t.client, t.app, t.scope)
	}
	if !restart {
		if !jsonOutput {
			PrintWarn(osStdout, "Imported values apply on the next cold wake; running instances keep their current environment. Use --restart to apply now.")
		}
		return nil
	}
	// A snapshot restart would keep the old environment in process memory.
	out, err := t.client.RestartAppFresh(ctx, t.app)
	if err != nil {
		return fmt.Errorf("restart %s: %w", t.app, err)
	}
	receipt.RestartRequested, receipt.WakeID = true, out.WakeID
	return nil
}

type projectEnvImportTarget struct {
	client               *api.Client
	project, environment string
}

func (t *projectEnvImportTarget) kind() string { return "project_environment" }
func (t *projectEnvImportTarget) describe() string {
	return fmt.Sprintf("project environment %s/%s", t.project, t.environment)
}

func (t *projectEnvImportTarget) existing(ctx context.Context) (map[string]bool, int, int, error) {
	sealed, err := t.client.ListProjectEnvironmentSecrets(ctx, t.project, t.environment)
	if err != nil {
		return nil, 0, 0, err
	}
	keys := map[string]bool{}
	for _, s := range sealed.Secrets {
		keys[s.Key] = true
	}
	config, err := t.client.GetProjectEnvironmentConfig(ctx, t.project, t.environment)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("configuration: %w", err)
	}
	plain, err := api.ProjectEnvironmentConfigEnv(config.Values)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("configuration: %w", err)
	}
	for k := range plain {
		keys[k] = true
	}
	return keys, len(sealed.Secrets), sealed.Limit, nil
}

func (t *projectEnvImportTarget) write(ctx context.Context, key, value string) error {
	_, err := t.client.SetProjectEnvironmentSecret(ctx, t.project, t.environment, key, value)
	return err
}

// finish drops plain copies of overwritten keys: one kind per key.
func (t *projectEnvImportTarget) finish(ctx context.Context, _, overwritten []string, _ bool, _ *envImportReceipt) error {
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

func (t *groupImportTarget) existing(ctx context.Context) (map[string]bool, int, int, error) {
	group, err := t.client.GetSecretGroup(ctx, t.org, t.name)
	if err != nil {
		return nil, 0, 0, err
	}
	keys := map[string]bool{}
	for _, v := range group.Values {
		keys[v.Key] = true
	}
	return keys, len(group.Values), group.KeyLimit, nil
}

func (t *groupImportTarget) write(ctx context.Context, key, value string) error {
	out, err := t.client.SetSecretGroupValue(ctx, t.org, t.name, key, value)
	if err == nil {
		t.written = append(t.written, out)
	}
	return err
}

func (t *groupImportTarget) finish(ctx context.Context, written, _ []string, restart bool, receipt *envImportReceipt) error {
	if len(written) == 0 {
		return nil
	}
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
