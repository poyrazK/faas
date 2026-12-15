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
	return purgeEach(keys, func(key string) (api.SecretHistoryPurgeResponse, error) {
		return client.PurgeAppSecretHistory(context.Background(), resolvedApp, key, resolvedScope)
	}, "")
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
	return purgeEach(keys, func(key string) (api.SecretHistoryPurgeResponse, error) {
		return client.PurgeSecretGroupValueHistory(context.Background(), org, name, key)
	}, " in secret group "+name)
}

// environmentEnvPurgeHistory implements `gregale environment env version
// purge PROJECT ENV KEY...`: each shared sealed key's retained earlier values
// are destroyed and its current value stays (ADR-20261128195037, amendment
// 2026-12-15).
func environmentEnvPurgeHistory(args []string) int {
	flags, positional := splitArgsForFlags(args, "yes")
	fs := newFlagSet("environment env purge-history", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "confirm without prompting")
	if err := fs.Parse(flags); err != nil || rejectUnexpectedFlagArgs(fs) || !environmentEnvTarget(positional, 3) {
		return 1
	}
	project, environment, keys := positional[0], positional[1], positional[2:]
	if code := validateSecretKeys(keys); code != 0 {
		return code
	}
	where := project + "/" + environment
	if !*yes {
		question := fmt.Sprintf("Destroy the earlier values of %s kept for %s? They can no longer be restored.", strings.Join(keys, ", "), where)
		if code := confirmYesNo(question, "--yes", "environment env version purge"); code != 0 {
			return code
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	return purgeEach(keys, func(key string) (api.SecretHistoryPurgeResponse, error) {
		return client.PurgeProjectEnvironmentSecretHistory(context.Background(), project, environment, key)
	}, " in "+where)
}

// secretHistoryPurgeReceipt is the --json output of a purge: the keys purged
// and, when one failed, which key and which keys were not attempted.
type secretHistoryPurgeReceipt struct {
	Purged       []api.SecretHistoryPurgeResponse `json:"purged"`
	Failed       string                           `json:"failed,omitempty"`
	Error        string                           `json:"error,omitempty"`
	NotAttempted []string                         `json:"not_attempted,omitempty"`
}

// purgeEach purges keys in order and stops at the first failure, reporting
// the keys already purged so a retry knows where it stands.
func purgeEach(keys []string, purge func(string) (api.SecretHistoryPurgeResponse, error), where string) int {
	receipt := secretHistoryPurgeReceipt{Purged: make([]api.SecretHistoryPurgeResponse, 0, len(keys))}
	for i, key := range keys {
		out, err := purge(key)
		if err != nil {
			receipt.Failed, receipt.Error, receipt.NotAttempted = key, err.Error(), keys[i+1:]
			if jsonOutput {
				_ = writeJSON(receipt)
				return 1
			}
			if len(receipt.Purged) > 0 {
				_, _ = fmt.Fprintf(osStderr, "Already purged: %s\n", strings.Join(purgedKeys(receipt.Purged), ", "))
			}
			if len(receipt.NotAttempted) > 0 {
				_, _ = fmt.Fprintf(osStderr, "Not attempted: %s\n", strings.Join(receipt.NotAttempted, ", "))
			}
			return printErr("Could not purge the history of "+key+where, err)
		}
		receipt.Purged = append(receipt.Purged, out)
		if !jsonOutput {
			printHistoryPurged(out)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	return 0
}

func purgedKeys(done []api.SecretHistoryPurgeResponse) []string {
	keys := make([]string, 0, len(done))
	for _, out := range done {
		keys = append(keys, out.Key)
	}
	return keys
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
	if out.ProjectEnvironment != "" {
		_, _ = fmt.Fprintf(osStdout, "Warning: %s is also a shared secret of project environment %s. Its earlier values there are kept apart; destroy them with `gregale environment env version purge <project> %s %s`.\n", out.Key, out.ProjectEnvironment, out.ProjectEnvironment, out.Key)
	}
}
