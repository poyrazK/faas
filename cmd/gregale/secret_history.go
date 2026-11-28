package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

// unsetPurgesHistory is set by `env unset --purge-history`: the delete also
// removes every retained earlier value of the key (ADR-20261128195037 §2).
var unsetPurgesHistory bool

type secretUnsetClient interface {
	UnsetSecretWithScopeAndStatus(ctx context.Context, slug, key, scope string) (api.AppSecretRevocationResponse, error)
	UnsetSecretPurgingHistory(ctx context.Context, slug, key, scope string) (api.AppSecretRevocationResponse, error)
}

func unsetSecretWithStatus(ctx context.Context, client secretUnsetClient, app, key, scope string) (api.AppSecretRevocationResponse, error) {
	if unsetPurgesHistory {
		return client.UnsetSecretPurgingHistory(ctx, app, key, scope)
	}
	return client.UnsetSecretWithScopeAndStatus(ctx, app, key, scope)
}

// secretsRotateUndo implements `gregale env rotate --undo KEY`: the server
// restores the newest retained earlier value of KEY as a config rollback.
func secretsRotateUndo(args []string, app, scope string, appSource, scopeSource string, conflicting bool) int {
	if conflicting {
		return printErr("Invalid flags", errors.New("--undo cannot be combined with --from-stdin, --dry-run or --wait-for-ack"))
	}
	if len(args) != 1 {
		return printErr("Invalid arguments", errors.New("usage: gregale env rotate --undo KEY [--app APP] [--env ENV]"))
	}
	key := args[0]
	if problem := api.ValidateSecretKey(key); problem != nil {
		return printErr("Invalid secret key", errors.New(problem.Detail))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	printMutationTarget(app, scope, appSource, scopeSource)
	out, err := client.UndoAppSecret(context.Background(), app, key, scope)
	if err != nil {
		return printErr("Could not restore "+key, err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	PrintOK(osStdout, "Restored the previous value of %s (from config revision %d); running instances keep the current value until the next cold wake or `gregale app restart`.", key, out.RestoredRevision)
	if out.Change != nil && out.Change.Guard != nil {
		_, _ = fmt.Fprintf(osStdout, "The config guard watches the next %d minutes of traffic.\n", out.Change.Guard.WindowMinutes)
	}
	return 0
}
