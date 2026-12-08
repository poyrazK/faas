package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

type secretUnsetClient interface {
	UnsetSecretWithScopeAndStatus(ctx context.Context, slug, key, scope string) (api.AppSecretRevocationResponse, error)
}

// unsetSecretWithStatus removes a key; a client from WithPurgeHistory
// (`env unset --purge-history`) also deletes its retained earlier values
// (ADR-20261128195037 §2.5).
func unsetSecretWithStatus(ctx context.Context, client secretUnsetClient, app, key, scope string) (api.AppSecretRevocationResponse, error) {
	return client.UnsetSecretWithScopeAndStatus(ctx, app, key, scope)
}

// secretsRotateUndoReceipt is the --json receipt of `env rotate --undo`: the
// rollback plus the restart --restart asked for.
type secretsRotateUndoReceipt struct {
	api.ConfigRollbackResponse
	RestartRequested bool   `json:"restart_requested,omitempty"`
	WakeID           string `json:"wake_id,omitempty"`
	Parked           bool   `json:"parked,omitempty"`
}

// secretsRotateUndo implements `gregale env rotate --undo KEY`: the server
// restores the newest retained earlier value of KEY as a config rollback, and
// --restart then restarts the app fresh so running instances read it.
func secretsRotateUndo(args []string, app, scope string, appSource, scopeSource string, restart, conflicting bool) int {
	if conflicting {
		return printErr("Invalid flags", errors.New("--undo cannot be combined with --from-stdin, --dry-run or --wait-for-ack"))
	}
	if len(args) != 1 {
		return printErr("Invalid arguments", errors.New("usage: gregale env rotate --undo KEY [--app APP] [--env ENV] [--restart]"))
	}
	key := args[0]
	if problem := api.ValidateSecretKey(key); problem != nil {
		return printErr("Invalid secret key", errors.New(problem.Detail))
	}
	// A restart reaches only the production deployment, so --restart for
	// another environment would restart production and leave that
	// environment's instances on the old value.
	if restart && !productionValueScope(scope) {
		return printErr("Invalid --restart", fmt.Errorf("--restart restarts only production; %s's instances read the restored value at their next cold wake, so run the undo without --restart", scope))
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
	receipt := secretsRotateUndoReceipt{ConfigRollbackResponse: out, RestartRequested: restart}
	if !jsonOutput {
		if restart {
			PrintOK(osStdout, "Restored the previous value of %s (from config revision %d).", key, out.RestoredRevision)
		} else {
			PrintOK(osStdout, "Restored the previous value of %s (from config revision %d); running instances keep the current value until the next cold wake or `gregale app restart %s --fresh`.", key, out.RestoredRevision, app)
		}
		if out.Change != nil && out.Change.Guard != nil {
			_, _ = fmt.Fprintf(osStdout, "The config guard watches the next %d minutes of traffic.\n", out.Change.Guard.WindowMinutes)
		}
	}
	if restart {
		wakeID, parked, err := restartAfterSecretChange(context.Background(), client, app)
		if err != nil {
			return printConfigurationPartialError("Restart failed", err, app, scope, "The previous value was restored; restart was not confirmed.", []string{key}, "")
		}
		receipt.WakeID, receipt.Parked = wakeID, parked
		if !jsonOutput {
			if parked {
				PrintOK(osStdout, "%s", parkedSecretChangeNote)
			} else {
				PrintOK(osStdout, "Restart requested after restoring %s (wake_id=%s)", key, wakeID)
			}
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	return 0
}

// productionValueScope reports whether scope holds production's values: the
// default scope or the production environment.
func productionValueScope(scope string) bool {
	return scope == "" || scope == api.DefaultEnvScope || scope == "production"
}
