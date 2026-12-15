// adr: 20261128195037
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"sort"

	"github.com/onebox-faas/faas/pkg/api"
)

// `gregale environment env` gives project environments the same verbs as
// `gregale env` (ADR-20261128195037 §1.6): a variable is sealed unless
// --plain, sealed values go to the environment's shared secrets, plain values
// into its configuration document, and a key lives in one of the two.

const environmentEnvUsage = "usage: gregale environment env list <project-slug> <environment-slug>\n" +
	"       gregale environment env set <project-slug> <environment-slug> (KEY=VALUE ...|--from-stdin|--file PATH) [--plain]\n" +
	"       gregale environment env push <project-slug> <environment-slug> --file PATH [--plain]\n" +
	"       gregale environment env unset <project-slug> <environment-slug> KEY ... [--plain]\n" +
	"       gregale environment env history <project-slug> <environment-slug> [--limit N]\n" +
	"       gregale environment env version purge <project-slug> <environment-slug> KEY ... [--yes]"

// environmentEnvRetries bounds how often a plain write re-reads the document
// after someone else changed it.
const environmentEnvRetries = 3

func cmdEnvironmentEnv(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, environmentEnvUsage, "projects environments")
		return 1
	}
	switch args[0] {
	case "list", "ls":
		return environmentEnvList(args[1:])
	case "set":
		return environmentEnvSet(args[1:], false)
	case "push":
		return environmentEnvSet(args[1:], true)
	case "unset", "rm":
		return environmentEnvUnset(args[1:])
	case "history":
		return environmentEnvHistory(args[1:])
	case "purge-history":
		return environmentEnvPurgeHistory(args[1:])
	}
	printCommandValidation(os.Stderr, "gregale environment env: unknown subcommand %q\n", args[0])
	PrintUsage(os.Stderr, environmentEnvUsage, "projects environments")
	return 1
}

// environmentEnvTarget checks the project and environment positionals.
func environmentEnvTarget(positional []string, min int) bool {
	if len(positional) < min || !api.ValidProjectSlug(positional[0]) || !api.ValidProjectEnvironmentSlug(positional[1]) {
		PrintUsage(os.Stderr, environmentEnvUsage, "projects environments")
		return false
	}
	return true
}

// environmentEnvExactTarget checks a command that takes only the project and
// environment, saying which argument was unexpected.
func environmentEnvExactTarget(positional []string) bool {
	if !environmentEnvTarget(positional, 2) {
		return false
	}
	if len(positional) > 2 {
		printCommandValidation(os.Stderr, "gregale environment env: unexpected argument %q\n", positional[2])
		PrintUsage(os.Stderr, environmentEnvUsage, "projects environments")
		return false
	}
	return true
}

type environmentEnvListing struct {
	Project        string                               `json:"project"`
	Environment    string                               `json:"environment"`
	Sealed         []api.ProjectEnvironmentSharedSecret `json:"sealed"`
	PlainVariables []environmentEnvPlainVariable        `json:"plain_variables"`
	ConfigVersion  int64                                `json:"config_version"`
}

type environmentEnvPlainVariable struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

func environmentEnvList(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("environment env list", flag.ContinueOnError)
	if err := fs.Parse(flags); err != nil || rejectUnexpectedFlagArgs(fs) || !environmentEnvExactTarget(positional) {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	project, environment := positional[0], positional[1]
	sealed, err := client.ListProjectEnvironmentSecrets(ctx, project, environment)
	if err != nil {
		return printErr("Could not list sealed variables", err)
	}
	config, err := client.GetProjectEnvironmentConfig(ctx, project, environment)
	if err != nil {
		return printErr("Could not read the environment configuration", err)
	}
	plain, err := api.ProjectEnvironmentConfigEnv(config.Values)
	if err != nil {
		return printErr("Could not read the environment configuration", err)
	}
	out := environmentEnvListing{Project: project, Environment: environment, Sealed: sealed.Secrets,
		PlainVariables: make([]environmentEnvPlainVariable, 0, len(plain)), ConfigVersion: config.Version}
	if out.Sealed == nil {
		out.Sealed = []api.ProjectEnvironmentSharedSecret{}
	}
	for key, value := range plain {
		out.PlainVariables = append(out.PlainVariables, environmentEnvPlainVariable{Key: key, Value: value})
	}
	sort.Slice(out.PlainVariables, func(i, j int) bool { return out.PlainVariables[i].Key < out.PlainVariables[j].Key })
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	_, _ = fmt.Fprintf(osStdout, "Variables of %s/%s\n", project, environment)
	if len(out.Sealed)+len(out.PlainVariables) == 0 {
		_, _ = fmt.Fprintln(osStdout, "  none")
		return 0
	}
	for _, secret := range out.Sealed {
		_, _ = fmt.Fprintf(osStdout, "  %s  sealed  v%d  updated %s\n", secret.Key, secret.Version, secret.UpdatedAt)
	}
	for _, v := range out.PlainVariables {
		_, _ = fmt.Fprintf(osStdout, "  %s  plain   %s\n", v.Key, v.Value)
	}
	return 0
}

func environmentEnvSet(args []string, push bool) int {
	flags, positional := splitArgsForFlags(args, "from-stdin", "plain")
	name := "environment env set"
	if push {
		name = "environment env push"
	}
	fs := newFlagSet(name, flag.ContinueOnError)
	fromStdin := fs.Bool("from-stdin", false, "read KEY=VALUE pairs from stdin (one per line)")
	file := fs.String("file", "", "read KEY=VALUE pairs from a dotenv file")
	fs.StringVar(file, "f", "", "alias for --file")
	plain := fs.Bool("plain", false, "store readable values in the configuration document instead of sealing them")
	if err := fs.Parse(flags); err != nil || rejectUnexpectedFlagArgs(fs) || !environmentEnvTarget(positional, 2) {
		return 1
	}
	if push && (*file == "" || len(positional) != 2 || *fromStdin) {
		PrintUsage(os.Stderr, environmentEnvUsage, "projects environments")
		return 1
	}
	pairs, err := projectSecretPairs(positional[2:], *fromStdin, *file)
	if err != nil {
		return printErr("Invalid variable input", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	project, environment := positional[0], positional[1]
	if *plain {
		return environmentEnvSetPlain(client, project, environment, pairs)
	}
	return environmentEnvSetSealed(client, project, environment, pairs)
}

func environmentEnvSetSealed(client *api.Client, project, environment string, pairs []secretsPair) int {
	ctx := context.Background()
	for _, pair := range pairs {
		if _, err := client.SetProjectEnvironmentSecret(ctx, project, environment, pair.Key, pair.Value); err != nil {
			return printErr("Could not store sealed variable "+pair.Key, err)
		}
	}
	// One kind per key: drop plain copies of the keys just sealed.
	removed, err := editEnvironmentConfig(context.Background(), client, project, environment, func(doc map[string]json.RawMessage) bool {
		changed := false
		for _, pair := range pairs {
			if _, ok := doc[pair.Key]; ok && api.ProjectEnvironmentConfigEnvKey(pair.Key) {
				delete(doc, pair.Key)
				changed = true
			}
		}
		return changed
	})
	if err != nil {
		return printErr("Stored sealed values, but could not remove their plain copies", fmt.Errorf("%w; remove them with `gregale environment env unset %s %s KEY --plain`", err, project, environment))
	}
	for _, pair := range pairs {
		if removed[pair.Key] {
			printKindChange(pair.Key, false)
		}
		if !jsonOutput {
			_, _ = fmt.Fprintf(osStdout, "Set %s (sealed) for %s/%s. Services receive it at their next boot.\n", pair.Key, project, environment)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(environmentEnvKeys(pairs, false)))
	}
	return 0
}

func environmentEnvSetPlain(client *api.Client, project, environment string, pairs []secretsPair) int {
	values := make([][2]string, 0, len(pairs))
	for _, pair := range pairs {
		if !api.ProjectEnvironmentConfigEnvKey(pair.Key) {
			return printErr("Invalid plain variable "+pair.Key,
				errors.New("plain variables of a project environment are upper case (A-Z, 0-9, _); other keys stay in the document only: use `gregale environment config set`"))
		}
		values = append(values, [2]string{pair.Key, pair.Value})
	}
	if err := refusePlainCredentials(values); err != nil {
		return printErr("Refusing to store a credential as plain", fmt.Errorf("%w; nothing was written", err))
	}
	_, err := editEnvironmentConfig(context.Background(), client, project, environment, func(doc map[string]json.RawMessage) bool {
		for _, pair := range pairs {
			raw, _ := json.Marshal(pair.Value)
			doc[pair.Key] = raw
		}
		return true
	})
	if err != nil {
		return printErr("Could not store plain variables", err)
	}
	// One kind per key: drop sealed copies of the keys just made plain.
	ctx := context.Background()
	sealed, err := client.ListProjectEnvironmentSecrets(ctx, project, environment)
	if err != nil {
		return printErr("Stored plain values, but could not check for sealed copies", err)
	}
	held := map[string]bool{}
	for _, secret := range sealed.Secrets {
		held[secret.Key] = true
	}
	for _, pair := range pairs {
		if held[pair.Key] {
			if err := client.DeleteProjectEnvironmentSecret(ctx, project, environment, pair.Key); err != nil {
				return printErr("Stored the plain value, but could not remove the sealed "+pair.Key,
					fmt.Errorf("%w; the sealed value still wins: remove it with `gregale environment env unset %s %s %s`", err, project, environment, pair.Key))
			}
			printKindChange(pair.Key, true)
		}
		if !jsonOutput {
			_, _ = fmt.Fprintf(osStdout, "Set %s (plain) for %s/%s. Services receive it at their next boot.\n", pair.Key, project, environment)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(environmentEnvKeys(pairs, true)))
	}
	return 0
}

func environmentEnvUnset(args []string) int {
	flags, positional := splitArgsForFlags(args, "plain")
	fs := newFlagSet("environment env unset", flag.ContinueOnError)
	plain := fs.Bool("plain", false, "remove plain variables from the configuration document")
	if err := fs.Parse(flags); err != nil || rejectUnexpectedFlagArgs(fs) || !environmentEnvTarget(positional, 3) {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	project, environment, keys := positional[0], positional[1], positional[2:]
	if !*plain {
		for _, key := range keys {
			if err := client.DeleteProjectEnvironmentSecret(context.Background(), project, environment, key); err != nil {
				return printErr("Could not remove sealed variable "+key, err)
			}
			if !jsonOutput {
				_, _ = fmt.Fprintf(osStdout, "Removed %s (sealed) from %s/%s. Services stop receiving it at their next boot.\n", key, project, environment)
			}
		}
		return environmentEnvUnsetJSON(keys, false)
	}
	var missing string
	_, err = editEnvironmentConfig(context.Background(), client, project, environment, func(doc map[string]json.RawMessage) bool {
		// Every key must be a plain variable before anything is removed, so
		// a typo removes nothing; document-only entries are not variables.
		missing = ""
		for _, key := range keys {
			if _, ok := doc[key]; !ok || !api.ProjectEnvironmentConfigEnvKey(key) {
				missing = key
				return false
			}
		}
		for _, key := range keys {
			delete(doc, key)
		}
		return true
	})
	if err != nil {
		return printErr("Could not remove plain variables", err)
	}
	if missing != "" {
		return printErr("No plain variable "+missing, fmt.Errorf("%s/%s has no plain %s, so nothing was removed; without --plain, unset removes sealed variables", project, environment, missing))
	}
	for _, key := range keys {
		if !jsonOutput {
			_, _ = fmt.Fprintf(osStdout, "Removed %s (plain) from %s/%s. Services stop receiving it at their next boot.\n", key, project, environment)
		}
	}
	return environmentEnvUnsetJSON(keys, true)
}

// environmentEnvUnsetJSON prints the removed keys under --json, like set and
// push print the stored ones.
func environmentEnvUnsetJSON(keys []string, plain bool) int {
	if !jsonOutput {
		return 0
	}
	pairs := make([]secretsPair, 0, len(keys))
	for _, key := range keys {
		pairs = append(pairs, secretsPair{Key: key})
	}
	return jsonOut(writeJSON(environmentEnvKeys(pairs, plain)))
}

// editEnvironmentConfig applies edit to the latest configuration document and
// stores it only if nobody changed it in between, retrying on a conflict. It
// returns the keys whose entries edit changed or removed. edit reports whether
// it changed anything; when it did not, nothing is written.
func editEnvironmentConfig(ctx context.Context, client *api.Client, project, environment string, edit func(map[string]json.RawMessage) bool) (map[string]bool, error) {
	for attempt := 0; ; attempt++ {
		current, err := client.GetProjectEnvironmentConfig(ctx, project, environment)
		if err != nil {
			return nil, err
		}
		doc := map[string]json.RawMessage{}
		if len(current.Values) > 0 && string(current.Values) != "null" {
			if err := json.Unmarshal(current.Values, &doc); err != nil {
				return nil, fmt.Errorf("the configuration is not a JSON object: %w", err)
			}
		}
		before := make(map[string]string, len(doc))
		for k, v := range doc {
			before[k] = string(v)
		}
		if !edit(doc) {
			return map[string]bool{}, nil
		}
		changed := map[string]bool{}
		for k, v := range before {
			if after, ok := doc[k]; !ok || string(after) != v {
				changed[k] = true
			}
		}
		raw, err := json.Marshal(doc)
		if err != nil {
			return nil, err
		}
		version := current.Version
		_, err = client.UpdateProjectEnvironmentConfig(ctx, project, environment,
			api.UpdateProjectEnvironmentConfigRequest{Values: raw, ExpectedVersion: &version})
		var apiErr *api.APIError
		if err != nil && errors.As(err, &apiErr) && apiErr.Problem.Code == api.CodeProjectEnvironmentConfigChanged && attempt+1 < environmentEnvRetries {
			continue
		}
		return changed, err
	}
}

type environmentEnvKey struct {
	Key  string `json:"key"`
	Kind string `json:"kind"`
}

func environmentEnvKeys(pairs []secretsPair, plain bool) []environmentEnvKey {
	kind := "sealed"
	if plain {
		kind = "plain"
	}
	out := make([]environmentEnvKey, 0, len(pairs))
	for _, pair := range pairs {
		out = append(out, environmentEnvKey{Key: pair.Key, Kind: kind})
	}
	return out
}

// environmentEnvHistory lists the environment's configuration versions,
// newest first, with the plain keys each added, changed or removed. Sealed
// variables keep their own versions, so they are not listed here.
func environmentEnvHistory(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("environment env history", flag.ContinueOnError)
	limit := fs.Int("limit", api.ProjectEnvironmentConfigVersionsListDefault, fmt.Sprintf("most versions to list, newest first (1-%d)", api.ConfigRevisionsListMax))
	if err := fs.Parse(flags); err != nil || rejectUnexpectedFlagArgs(fs) || !environmentEnvExactTarget(positional) {
		return 1
	}
	if *limit < 1 || *limit > api.ConfigRevisionsListMax {
		printCommandValidation(os.Stderr, "gregale environment env history: --limit must be between 1 and %d\n", api.ConfigRevisionsListMax)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	project, environment := positional[0], positional[1]
	out, err := client.ListProjectEnvironmentConfigVersions(context.Background(), project, environment, *limit)
	if err != nil {
		return printErr("Could not list configuration versions", err)
	}
	if out.Versions == nil {
		out.Versions = []api.ProjectEnvironmentConfigVersion{}
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	_, _ = fmt.Fprintf(osStdout, "Configuration history of %s/%s\n", project, environment)
	if len(out.Versions) == 0 {
		_, _ = fmt.Fprintln(osStdout, "  none")
		return 0
	}
	for _, version := range out.Versions {
		_, _ = fmt.Fprintf(osStdout, "  v%d  %s\n", version.Version, version.CreatedAt)
		if len(version.Changes) == 0 {
			_, _ = fmt.Fprintln(osStdout, "    no key changes")
		}
		for _, change := range version.Changes {
			_, _ = fmt.Fprintf(osStdout, "    %-8s %s\n", change.Kind, change.Key)
		}
	}
	return 0
}
