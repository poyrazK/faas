package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretscan"
)

// plainVariableLister reads an app's readable variables.
type plainVariableLister interface {
	GetAppsSlugEnvValues(ctx context.Context, slug, scope string) (api.AppEnvListResponse, error)
}

// secretListWithPlain is `env list --json`: the sealed listing with the
// plain variables added (ADR-20261128195037 §1.5).
type secretListWithPlain struct {
	api.AppSecretListResponse
	PlainVariables []api.AppEnvResponse `json:"plain_variables"`
}

// plainVariableRows returns the app's plain variables in key order, filtered
// to keys when given; a read failure yields none, as the listing did before.
func plainVariableRows(client plainVariableLister, app, scope string, keys []string) []api.AppEnvResponse {
	rows := []api.AppEnvResponse{}
	resp, err := client.GetAppsSlugEnvValues(context.Background(), app, scope)
	if err != nil {
		return rows
	}
	for _, row := range resp.Env {
		if len(keys) == 0 || slices.Contains(keys, row.Key) {
			rows = append(rows, row)
		}
	}
	slices.SortFunc(rows, func(a, b api.AppEnvResponse) int { return strings.Compare(a.Key, b.Key) })
	return rows
}

// printPlainVariables lists an app's plain (non-secret) variables with their
// values under the sealed secrets, so `gregale env list` shows imported
// Compose values and rewritten service addresses such as
// http://orders.svc.gregale:10081 (retail-store feedback B7, 2026-11-17).
// A failure to read them leaves the secret listing as it was.
func printPlainVariables(w io.Writer, client plainVariableLister, app, scope string, keys []string) {
	resp, err := client.GetAppsSlugEnvValues(context.Background(), app, scope)
	if err != nil {
		return
	}
	rows := make([]api.AppEnvResponse, 0, len(resp.Env))
	for _, row := range resp.Env {
		if len(keys) == 0 || slices.Contains(keys, row.Key) {
			rows = append(rows, row)
		}
	}
	if len(rows) == 0 {
		return
	}
	slices.SortFunc(rows, func(a, b api.AppEnvResponse) int { return strings.Compare(a.Key, b.Key) })
	_, _ = fmt.Fprintf(w, "\nVariables (plain, readable; %d/%d):\n", resp.Count, resp.Quota)
	for _, row := range rows {
		value := "(value not returned by this server)"
		if row.Value != nil {
			value = oneLine(*row.Value)
		}
		_, _ = fmt.Fprintf(w, "  %s=%s\n", row.Key, value)
	}
}

// setPlainVariables writes KEY=VALUE pairs as readable variables
// (`gregale env set --plain`).
func setPlainVariables(app, scope string, pairs []string) int {
	if len(pairs) == 0 {
		return printErr("Invalid --plain", errors.New("pass one or more KEY=VALUE pairs"))
	}
	values := make([][2]string, 0, len(pairs))
	for _, pair := range pairs {
		key, value, ok := strings.Cut(pair, "=")
		if !ok {
			return printErr("Invalid variable", fmt.Errorf("%q is not KEY=VALUE", key))
		}
		if problem := api.ValidateEnvKey(key); problem != nil {
			return printErr("Invalid variable", errors.New(problem.Detail))
		}
		values = append(values, [2]string{key, value})
	}
	if err := refusePlainCredentials(values); err != nil {
		return printErr("Refusing to store a credential as plain", err)
	}
	resolvedScope, err := resolveEnvironmentFlagOrContext(scope)
	if err != nil {
		return printErr("Could not read local project context", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	for _, kv := range values {
		if err := client.PutAppEnvInScope(context.Background(), app, resolvedScope, kv[0], kv[1]); err != nil {
			return printErr("Could not set "+kv[0], err)
		}
		if !jsonOutput {
			PrintOK(osStdout, "Set plain variable %s on %s; it applies to instances started from now on", kv[0], app)
		}
	}
	if jsonOutput {
		keys := make([]string, 0, len(values))
		for _, kv := range values {
			keys = append(keys, kv[0])
		}
		return jsonOut(writeJSON(map[string]any{"app": app, "scope": resolvedScope, "plain": keys}))
	}
	return 0
}

// refusePlainCredentials refuses --plain for a value the secret scanner
// matches: a plain value can be read back by anyone who can read the app's
// config (ADR-20261128195037 §1.4). Without --plain the value is sealed.
func refusePlainCredentials(values [][2]string) error {
	pairs := make([]secretscan.Pair, len(values))
	for i, kv := range values {
		pairs[i] = secretscan.Pair{Key: kv[0], Value: kv[1]}
	}
	findings := secretscan.ScanEnvPairs(pairs, "")
	if len(findings) == 0 {
		return nil
	}
	keys := make([]string, 0, len(findings))
	for _, f := range findings {
		keys = append(keys, fmt.Sprintf("%s (%s)", f.Key, f.Provider))
	}
	return fmt.Errorf("%s looks like a credential; drop --plain to store it sealed", strings.Join(keys, ", "))
}

// leadingWordIsSlug reports whether the first of several unset arguments is
// the app: a valid slug with no upper-case letter. Keys may be lower-case
// (ADR-20261128195037), so `env unset myapp FOO` names the app; pass --app
// to remove a lower-case key that is also a valid slug: with --app, a
// leading word is the app only when it repeats the --app slug.
//
// leadingWordNamesApp applies it to `env unset`: with --app, or in a checkout
// linked to an app, the leading word is the app only when it repeats that
// app, so `env unset debug LOG_LEVEL` in a linked checkout removes two keys
// rather than acting on an app named debug.
func leadingWordNamesApp(fs *flag.FlagSet, app, word string) bool {
	if !leadingWordIsSlug(word) {
		return false
	}
	if explicitAppFlag(fs) {
		return word == app
	}
	if linked, err := resolveAppFlagOrContext(""); err == nil && linked != "" {
		// Prod hunt r100: in a checkout linked to another app,
		// `env unset other-app KEY` took "other-app" for a key and failed
		// "Invalid secret key". A word no key can spell names the app.
		return word == linked || api.ValidateSecretKey(word) != nil
	}
	return true
}

func leadingWordIsSlug(word string) bool {
	if !api.ValidAppSlug(word) {
		return false
	}
	return !strings.ContainsFunc(word, unicode.IsUpper)
}

// unsetPlainVariables removes plain variables (`gregale env unset --plain`).
func unsetPlainVariables(fs *flag.FlagSet, app, scope string, keys []string) int {
	var invalid []string
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "plain", "app", "scope", "yes", "no-guard":
		default:
			invalid = append(invalid, "--"+f.Name)
		}
	})
	if len(invalid) > 0 {
		return printErr("Invalid --plain", fmt.Errorf("--plain removes named keys only; it cannot be combined with %s", strings.Join(invalid, ", ")))
	}
	if len(keys) == 0 {
		return printErr("Invalid --plain", errors.New("pass one or more KEY names"))
	}
	for _, key := range keys {
		if problem := api.ValidateEnvKey(key); problem != nil {
			return printErr("Invalid variable", errors.New(problem.Detail))
		}
	}
	resolvedScope, err := resolveEnvironmentFlagOrContext(scope)
	if err != nil {
		return printErr("Could not read local project context", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if noGuard := fs.Lookup("no-guard"); noGuard != nil && noGuard.Value.String() == "true" {
		client = client.WithoutConfigGuard()
	}
	for _, key := range keys {
		if err := client.DeleteAppEnvInScope(context.Background(), app, resolvedScope, key); err != nil {
			return printErr("Could not remove "+key, err)
		}
		if !jsonOutput {
			PrintOK(osStdout, "Removed plain variable %s from %s; it is gone from instances started from now on", key, app)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"app": app, "scope": resolvedScope, "removed_plain": keys}))
	}
	return 0
}
