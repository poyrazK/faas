// adr: 20261218082208

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"golang.org/x/term"
)

const envSyncUsage = "usage: gregale env sync <create|list|get|run|set-token|webhook|detach|delete>"

const envSyncCreateUsage = "usage: gregale env sync create doppler:<project>/<config>|op://<vault>/<item> [--app <slug> [--scope <scope>] | --project-env <project>/<environment> | --secret-group <name>] [--only KEY,...] [--prefix P] [--org ORG] [--adopt] [--restart-on-change] [--dry-run]   # token on stdin"

// envSyncTimeout bounds one call; a create or run reads the provider once.
const envSyncTimeout = 90 * time.Second

// envSync routes `gregale env sync …` (ADR-20261218082208 §7).
func envSync(args []string) int {
	if len(args) == 0 {
		PrintUsage(osStderr, envSyncUsage, "env")
		return 1
	}
	switch args[0] {
	case "create":
		return envSyncCreate(args[1:])
	case "list":
		return envSyncList(args[1:])
	case "get":
		return envSyncByID("get", args[1:], func(ctx context.Context, c *Client, org, id string) (api.SecretSyncResponse, error) {
			return c.GetSecretSync(ctx, org, id)
		})
	case "run":
		return envSyncRun(args[1:])
	case "set-token":
		return envSyncSetToken(args[1:])
	case "webhook":
		return envSyncByID("webhook", args[1:], func(ctx context.Context, c *Client, org, id string) (api.SecretSyncResponse, error) {
			return c.RotateSecretSyncWebhook(ctx, org, id)
		})
	case "detach":
		return envSyncDetach(args[1:])
	case "delete":
		return envSyncDelete(args[1:])
	}
	printCommandValidation(os.Stderr, "gregale env sync: unknown subcommand %q\n", args[0])
	PrintUsage(osStderr, envSyncUsage, "env")
	return 1
}

type envSyncCreateOptions struct {
	req               api.CreateSecretSyncRequest
	app, scope        string
	projectEnv, group string
	org               string
}

func parseEnvSyncCreate(args []string) (envSyncCreateOptions, bool) {
	fs := newFlagSet("env sync create", flag.ContinueOnError)
	var opts envSyncCreateOptions
	var only string
	fs.StringVar(&opts.app, "app", "", "app slug (defaults to linked context)")
	fs.StringVar(&opts.scope, "scope", "", "env scope (defaults to linked project environment)")
	fs.StringVar(&opts.projectEnv, "project-env", "", "sync into a project environment: <project>/<environment>")
	fs.StringVar(&opts.group, "secret-group", "", "sync into a secret group")
	fs.StringVar(&opts.org, "org", "", envSyncOrgFlagUsage)
	fs.StringVar(&only, "only", "", "sync just these comma-separated keys (after --prefix)")
	fs.StringVar(&opts.req.Prefix, "prefix", "", "prepend this to every synced key")
	fs.BoolVar(&opts.req.Adopt, "adopt", false, "take over keys the app already has (old values stay in history)")
	fs.BoolVar(&opts.req.RestartOnChange, "restart-on-change", false, "restart the scope's workloads (or the group's linked apps) after a run that changed a value")
	fs.BoolVar(&opts.req.DryRun, "dry-run", false, "show the first run's plan without creating the sync")
	if err := parseInterspersed(fs, args); err != nil {
		return opts, false
	}
	if fs.NArg() != 1 {
		PrintUsage(osStderr, envSyncCreateUsage, "env")
		return opts, false
	}
	opts.req.Source = fs.Arg(0)
	if _, prob := api.ParseSecretSyncSource(opts.req.Source); prob != nil {
		printErr("Invalid sync source", errors.New(prob.Detail))
		return opts, false
	}
	opts.req.Only = splitKeyList(only)
	return opts, resolveEnvSyncApp(&opts)
}

// resolveEnvSyncApp checks that one target is named, and fills the app and
// scope from the linked context when none is.
func resolveEnvSyncApp(opts *envSyncCreateOptions) bool {
	named := 0
	for _, set := range []bool{opts.app != "" || opts.scope != "", opts.projectEnv != "", opts.group != ""} {
		if set {
			named++
		}
	}
	if named > 1 {
		printErr("Invalid sync target", errors.New("name one of --app/--scope, --project-env or --secret-group"))
		return false
	}
	switch {
	case opts.group != "":
		opts.req.Target = api.SecretSyncTarget{Kind: api.SecretSyncTargetSecretGroup, Group: opts.group}
		return true
	case opts.projectEnv != "":
		project, environment, ok := strings.Cut(opts.projectEnv, "/")
		if !ok || project == "" || environment == "" || strings.Contains(environment, "/") {
			printErr("Invalid --project-env", errors.New("--project-env wants <project>/<environment>"))
			return false
		}
		if opts.req.RestartOnChange {
			printErr("Invalid --restart-on-change", fmt.Errorf("the services of %s read new values at their next boot; restart them with `gregale app restart <app> --fresh`", opts.projectEnv))
			return false
		}
		opts.req.Target = api.SecretSyncTarget{Kind: api.SecretSyncTargetProjectEnvironment, Project: project, Environment: environment}
		return true
	}
	app, err := resolveAppFlagOrContext(opts.app)
	if err != nil && !errors.Is(err, errProjectContextNotFound) {
		printErr("Could not read local project context", err)
		return false
	}
	if app == "" {
		PrintUsage(osStderr, envSyncCreateUsage+" (or run `gregale link <project-slug>`)", "env")
		return false
	}
	scope, err := resolveEnvironmentFlagOrContext(opts.scope)
	if err != nil {
		printErr("Could not read local project context", err)
		return false
	}
	opts.req.Target = api.SecretSyncTarget{Kind: api.SecretSyncTargetApp, App: app, Scope: scope}
	return true
}

func splitKeyList(list string) []string {
	var out []string
	for _, k := range strings.Split(list, ",") {
		if k = strings.TrimSpace(k); k != "" {
			out = append(out, k)
		}
	}
	return out
}

func envSyncCreate(args []string) int {
	opts, ok := parseEnvSyncCreate(args)
	if !ok {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	provider, _ := api.ParseSecretSyncSource(opts.req.Source)
	token, err := readSyncToken(provider)
	if err != nil {
		return printErr("Provider token required", err)
	}
	opts.req.Token = token
	ctx, cancel := context.WithTimeout(context.Background(), envSyncTimeout)
	defer cancel()
	resp, err := client.CreateSecretSync(ctx, opts.org, opts.req)
	if err != nil {
		return printErr("Could not create the sync", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	if resp.DryRun {
		_, _ = fmt.Fprintf(osStdout, "Dry run: %s → %s (nothing was created)\n", opts.req.Source, envSyncTargetLabel(opts.req.Target))
		renderEnvSyncPlan(osStdout, resp.Plan)
		return 0
	}
	renderEnvSync(osStdout, resp.Sync)
	renderEnvSyncPlan(osStdout, resp.Plan)
	renderEnvSyncWebhook(osStdout, resp.Webhook)
	return 0
}

// renderEnvSyncWebhook prints a Doppler sync's webhook, which the API shows
// only at create and rotate.
func renderEnvSyncWebhook(w io.Writer, webhook *api.SecretSyncWebhook) {
	if webhook == nil {
		return
	}
	_, _ = fmt.Fprintf(w, "\nDoppler webhook (shown once). In Doppler, open the project's Webhooks, add this URL and paste the secret as the signing secret, so changes sync at once instead of on the next scheduled run:\n  URL:    %s\n  Secret: %s\nLost it? `gregale env sync webhook <id>` makes a new secret.\n", webhook.URL, webhook.Secret)
}

// syncTokenWords names the token a provider wants and how to pipe one.
func syncTokenWords(provider string) (noun, example string) {
	switch provider {
	case "doppler":
		return "Doppler service token (dp.st.…)", ", e.g. `doppler configs tokens create gregale --plain | gregale env sync create …`"
	case "1password":
		return "1Password service account token (ops_…)", ", e.g. `printf %s \"$OP_SERVICE_ACCOUNT_TOKEN\" | gregale env sync create op://… …`"
	}
	return "provider token", ""
}

// readSyncToken reads the provider token without echo on a terminal, else
// the first line of stdin. Never from an argument, so it stays out of shell
// history, process lists and agent transcripts.
func readSyncToken(provider string) (string, error) {
	noun, example := syncTokenWords(provider)
	if f, ok := osStdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		if nonInteractive {
			return "", errors.New("pipe the " + noun + " on stdin")
		}
		_, _ = fmt.Fprint(osStderr, strings.ToUpper(noun[:1])+noun[1:]+": ")
		raw, err := term.ReadPassword(int(f.Fd()))
		_, _ = fmt.Fprintln(osStderr)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(raw)), nil
	}
	raw, err := io.ReadAll(io.LimitReader(osStdin, api.SecretSyncTokenMaxBytes+2))
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return "", errors.New("no token on stdin; pipe the " + noun + example)
	}
	return token, nil
}

func envSyncList(args []string) int {
	fs := newFlagSet("env sync list", flag.ContinueOnError)
	org := fs.String("org", "", envSyncOrgFlagUsage)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), envSyncTimeout)
	defer cancel()
	resp, err := client.ListSecretSyncs(ctx, *org)
	if err != nil {
		return printErr("Could not list syncs", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	if len(resp.Syncs) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No secret syncs. Create one with `gregale env sync create doppler:<project>/<config> --app <slug>`.")
		return 0
	}
	for _, s := range resp.Syncs {
		_, _ = fmt.Fprintf(osStdout, "%s  %-28s → %-28s %s · %d keys%s\n", s.ID, s.Source, envSyncTargetLabel(s.Target),
			envSyncStatusLabel(s), len(s.Keys), envSyncLastRun(s.LastRunAt))
	}
	return 0
}

// envSyncByID runs one call on a sync named by its ID and renders the sync.
func envSyncByID(verb string, args []string, call envSyncCallFunc) int {
	fs := newFlagSet("env sync "+verb, flag.ContinueOnError)
	org := fs.String("org", "", envSyncOrgFlagUsage)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(osStderr, "usage: gregale env sync "+verb+" <id> [--org ORG]", "env")
		return 1
	}
	return envSyncCall(*org, fs.Arg(0), call)
}

// envSyncOrgFlagUsage is every verb's --org flag.
const envSyncOrgFlagUsage = "organization that owns the sync (default: your personal account)"

// envSyncCallFunc is one call on a sync, by owner and ID.
type envSyncCallFunc func(ctx context.Context, c *Client, org, id string) (api.SecretSyncResponse, error)

func envSyncCall(org, id string, call envSyncCallFunc) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), envSyncTimeout)
	defer cancel()
	resp, err := call(ctx, client, org, id)
	if err != nil {
		return printErr("Secret sync "+id, err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	renderEnvSync(osStdout, resp.Sync)
	renderEnvSyncPlan(osStdout, resp.Plan)
	renderEnvSyncWebhook(osStdout, resp.Webhook)
	return 0
}

func envSyncRun(args []string) int {
	fs := newFlagSet("env sync run", flag.ContinueOnError)
	confirm := fs.Bool("confirm-removals", false, "apply a run held because it removes most of the sync's keys")
	org := fs.String("org", "", envSyncOrgFlagUsage)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(osStderr, "usage: gregale env sync run <id> [--confirm-removals]", "env")
		return 1
	}
	return envSyncCall(*org, fs.Arg(0), func(ctx context.Context, c *Client, org, id string) (api.SecretSyncResponse, error) {
		return c.RunSecretSync(ctx, org, id, api.RunSecretSyncRequest{ConfirmRemovals: *confirm})
	})
}

func envSyncSetToken(args []string) int {
	fs := newFlagSet("env sync set-token", flag.ContinueOnError)
	org := fs.String("org", "", envSyncOrgFlagUsage)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(osStderr, "usage: gregale env sync set-token <id>   # token on stdin", "env")
		return 1
	}
	token, err := readSyncToken("")
	if err != nil {
		return printErr("Provider token required", err)
	}
	return envSyncCall(*org, fs.Arg(0), func(ctx context.Context, c *Client, org, id string) (api.SecretSyncResponse, error) {
		return c.SetSecretSyncToken(ctx, org, id, token)
	})
}

func envSyncDetach(args []string) int {
	fs := newFlagSet("env sync detach", flag.ContinueOnError)
	key := fs.String("key", "", "key to stop syncing; its value stays as an ordinary secret")
	org := fs.String("org", "", envSyncOrgFlagUsage)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || *key == "" {
		PrintUsage(osStderr, "usage: gregale env sync detach <id> --key KEY", "env")
		return 1
	}
	return envSyncCall(*org, fs.Arg(0), func(ctx context.Context, c *Client, org, id string) (api.SecretSyncResponse, error) {
		return c.DetachSecretSyncKey(ctx, org, id, *key)
	})
}

func envSyncDelete(args []string) int {
	fs := newFlagSet("env sync delete", flag.ContinueOnError)
	org := fs.String("org", "", envSyncOrgFlagUsage)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(osStderr, "usage: gregale env sync delete <id>", "env")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), envSyncTimeout)
	defer cancel()
	if err := client.DeleteSecretSync(ctx, *org, fs.Arg(0)); err != nil {
		return printErr("Could not delete the sync", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"id": fs.Arg(0), "deleted": true}))
	}
	_, _ = fmt.Fprintf(osStdout, "Deleted sync %s; its keys keep their values as ordinary secrets.\n", fs.Arg(0))
	return 0
}

func envSyncTargetLabel(t api.SecretSyncTarget) string {
	switch t.Kind {
	case api.SecretSyncTargetProjectEnvironment:
		return "project " + t.Project + "/" + t.Environment
	case api.SecretSyncTargetSecretGroup:
		return "group " + t.Group
	}
	if t.Scope == "" {
		return t.App
	}
	return t.App + "/" + t.Scope
}

// envSyncStatusLabel names the status and, when not active, what to do.
func envSyncStatusLabel(s api.SecretSync) string {
	switch s.Status {
	case "failing":
		return "failing (" + s.LastErrorCode + ")"
	case "paused_large_removal":
		return "paused: large removal, run `gregale env sync run " + s.ID + " --confirm-removals`"
	case "disabled":
		return "disabled: token refused, run `gregale env sync set-token " + s.ID + "`"
	}
	return s.Status
}

func envSyncLastRun(at *time.Time) string {
	if at == nil {
		return " · not run yet"
	}
	return " · last run " + at.UTC().Format(time.RFC3339)
}

func renderEnvSync(w io.Writer, s *api.SecretSync) {
	if s == nil {
		return
	}
	_, _ = fmt.Fprintf(w, "Sync %s: %s → %s\n", s.ID, s.Source, envSyncTargetLabel(s.Target))
	_, _ = fmt.Fprintf(w, "  Status:   %s%s\n", envSyncStatusLabel(*s), envSyncLastRun(s.LastRunAt))
	_, _ = fmt.Fprintf(w, "  Every:    %s (next %s)\n", time.Duration(s.IntervalSeconds)*time.Second, s.NextRunAt.UTC().Format(time.RFC3339))
	if s.RestartOnChange {
		_, _ = fmt.Fprintln(w, "  Restarts: after a run that changes a value")
	} else {
		_, _ = fmt.Fprintln(w, "  Applies:  changed values at the next cold wake")
	}
	_, _ = fmt.Fprintf(w, "  Keys:     %s\n", envSyncKeyList(s.Keys))
	if len(s.LastChangedKeys) > 0 {
		_, _ = fmt.Fprintf(w, "  Changed:  %s\n", strings.Join(s.LastChangedKeys, ", "))
	}
}

func envSyncKeyList(keys []string) string {
	if len(keys) == 0 {
		return "(none yet)"
	}
	return strings.Join(keys, ", ")
}

func renderEnvSyncPlan(w io.Writer, p *api.SecretSyncPlan) {
	if p == nil {
		return
	}
	for _, row := range []struct {
		label string
		keys  []string
	}{
		{"Create", p.Create}, {"Update", p.Update}, {"Adopt", p.Adopt}, {"Remove", p.Remove},
		{"Skipped (already set; --adopt takes them)", p.SkippedExisting},
		{"Skipped (invalid key)", p.SkippedInvalid}, {"Skipped (empty)", p.SkippedEmpty},
		{"Duplicate after --prefix", p.Duplicates}, {"Too large", p.TooLarge},
	} {
		if len(row.keys) > 0 {
			_, _ = fmt.Fprintf(w, "  %s: %s\n", row.label, strings.Join(row.keys, ", "))
		}
	}
	if p.LargeRemoval {
		_, _ = fmt.Fprintln(w, "  Held: this run removes most of the sync's keys; apply it with --confirm-removals.")
	}
}
