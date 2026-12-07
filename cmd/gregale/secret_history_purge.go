package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// secretsPurgeHistory implements `gregale env version purge KEY...`: each
// key's retained earlier values are destroyed and its current value stays, so
// after a leak the old value goes without removing a key the app still reads
// (ADR-20261128195037, amendment 2026-12-07).
func secretsPurgeHistory(args []string) int {
	fs := newFlagSet("secrets purge-history", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to linked project app)")
	scope := fs.String(secretsCmdScopeFlag, "", "env scope of the keys (defaults to linked project environment)")
	yes := fs.Bool("yes", false, "confirm without prompting")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	keys := fs.Args()
	if len(keys) == 0 {
		PrintUsage(osStderr, "usage: gregale env version purge KEY... [--app APP] [--env ENV] [--yes]", "secrets")
		return 1
	}
	if code := validateSecretKeys(keys); code != 0 {
		return code
	}
	resolvedApp, err := resolveSecretApp(*app)
	if err != nil {
		return printErr("Could not resolve app", err)
	}
	appSource := targetValueSource(*app, resolvedApp)
	resolvedScope, err := resolveEnvironmentFlagOrContext(*scope)
	if err != nil {
		return printErr("Could not read local project context", err)
	}
	scopeSource := targetValueSource(*scope, resolvedScope)
	if !*yes {
		question := fmt.Sprintf("Destroy the earlier values of %s kept for %s? rotate --undo can no longer bring them back.", strings.Join(keys, ", "), resolvedApp)
		if code := confirmYesNo(question, "--yes", "env version purge"); code != 0 {
			return code
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	printMutationTarget(resolvedApp, resolvedScope, appSource, scopeSource)
	out := make([]api.SecretHistoryPurgeResponse, 0, len(keys))
	for _, key := range keys {
		purged, err := client.PurgeAppSecretHistory(context.Background(), resolvedApp, key, resolvedScope)
		if err != nil {
			return printErr("Could not purge the history of "+key, err)
		}
		out = append(out, purged)
		if !jsonOutput {
			printHistoryPurged(purged)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	return 0
}

// cmdSecretGroupPurgeHistory implements `gregale secret-group version purge
// NAME KEY...`, the group form of env version purge.
func cmdSecretGroupPurgeHistory(args []string) int {
	var yes *bool
	org, positional, ok := secretGroupFlags("purge-history", args, func(fs *flag.FlagSet) {
		yes = fs.Bool("yes", false, "confirm without prompting")
	})
	if !ok || len(positional) < 2 {
		return secretGroupUsageErr()
	}
	name, keys := positional[0], positional[1:]
	if code := validateSecretKeys(keys); code != 0 {
		return code
	}
	if !*yes {
		question := fmt.Sprintf("Destroy the earlier values of %s kept in secret group %s? rotate --undo can no longer bring them back.", strings.Join(keys, ", "), name)
		if code := confirmYesNo(question, "--yes", "secret-group version purge"); code != 0 {
			return code
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out := make([]api.SecretHistoryPurgeResponse, 0, len(keys))
	for _, key := range keys {
		purged, err := client.PurgeSecretGroupValueHistory(context.Background(), org, name, key)
		if err != nil {
			return printErr("Could not purge the history of "+key+" in secret group "+name, err)
		}
		out = append(out, purged)
		if !jsonOutput {
			printHistoryPurged(purged)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	return 0
}

func validateSecretKeys(keys []string) int {
	for _, key := range keys {
		if problem := api.ValidateSecretKey(key); problem != nil {
			return printErr("Invalid secret key", errors.New(problem.Detail))
		}
	}
	return 0
}

func printHistoryPurged(out api.SecretHistoryPurgeResponse) {
	switch out.Purged {
	case 0:
		PrintOK(osStdout, "%s had no earlier values kept; its current value is unchanged.", out.Key)
	case 1:
		PrintOK(osStdout, "Destroyed 1 earlier value of %s; its current value is unchanged.", out.Key)
	default:
		PrintOK(osStdout, "Destroyed %d earlier values of %s; its current value is unchanged.", out.Purged, out.Key)
	}
}
