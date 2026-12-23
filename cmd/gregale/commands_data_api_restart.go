package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// The restart API refuses a parked app: nothing runs to restart. Parked is
// the normal state of an idle Data API, so its commands must not fail there.

const dataAPIParkedSettingsNote = "App is parked; its next wake boots with the updated settings, so no restart was needed."

// dataAPIParkedWakeTimeout bounds how long a schema refresh waits for a
// parked app it woke to become active before restarting it.
const dataAPIParkedWakeTimeout = 2 * time.Minute

func dataAPIAppParked(ctx context.Context, client *Client, slug string) bool {
	app, err := client.GetApp(ctx, slug)
	return err == nil && app.Status == "evicted_cold"
}

// restartDataAPISettings applies Data API settings stored as secrets with a
// fresh restart. Storing a secret invalidates the app's snapshots, so a
// parked app's next wake boots with it: parked is reported, not an error.
//
// It returns once the restart has completed, like `env set --restart`: the
// old instance keeps serving until then without the new settings. Returning
// at acceptance let `configure --mcp on` hand agents a key the running
// instance refused (401 token_invalid) or that no instance could serve yet
// (429 app_concurrency_reached) on the 2026-12-09 production journey.
func restartDataAPISettings(ctx context.Context, client *Client, slug string) (api.AppRestartResponse, bool, error) {
	out, err := client.RestartAppFresh(ctx, slug)
	if err == nil {
		return out, false, waitDataAPISettingsRestart(ctx, client, slug, out.WakeID)
	}
	if dataAPIAppParked(ctx, client, slug) {
		return api.AppRestartResponse{}, true, nil
	}
	return out, false, err
}

// restartDataAPISettingsInScope is restartDataAPISettings for settings
// stored in scope: a stage's settings restart only the stage's copy, so
// production keeps running and the stage picks up its own values (a stage's
// MCP key hash, ADR-590 amendment 2026-12-18). A stage with nothing running
// reports parked: the settings apply when it next starts.
func restartDataAPISettingsInScope(ctx context.Context, client *Client, slug, scope string) (api.AppRestartResponse, bool, error) {
	if trimmed := strings.TrimSpace(scope); trimmed == "" || trimmed == api.DefaultEnvScope || trimmed == "production" {
		return restartDataAPISettings(ctx, client, slug)
	}
	out, notRunning, err := client.RestartAppFreshInScope(ctx, slug, scope)
	if err != nil {
		return out, false, err
	}
	if notRunning {
		return out, true, nil
	}
	return out, false, waitDataAPISettingsRestart(ctx, client, slug, out.WakeID)
}

// waitDataAPISettingsRestart waits like `env set --restart`, but a restart still
// running when the wait ends is an error rather than a warning: a receipt
// must not say restarted while the old instance still serves without the new
// settings (or refuses a key just created).
func waitDataAPISettingsRestart(ctx context.Context, client *Client, slug, wakeID string) error {
	if wakeID == "" {
		return nil
	}
	if !jsonOutput {
		_, _ = fmt.Fprintf(osStderr, "Waiting for the fresh restart of %s to complete (up to %s)...\n", slug, secretRestartWait)
	}
	waitCtx, cancel := context.WithTimeout(ctx, secretRestartWait)
	defer cancel()
	last, err := pollAppRestartStatus(waitCtx, client, slug, wakeID, true, 2*time.Second, nil)
	if err == nil || last.Status == "failed" || waitCtx.Err() == nil || ctx.Err() != nil {
		return err
	}
	return fmt.Errorf("restart not confirmed: still %s after %s; follow it with: %s", orUnknown(last.Status), secretRestartWait, restartStatusCommand(slug, wakeID))
}

// refreshDataAPIFresh restarts the Data API fresh so it reads the current
// schema. A migration stores no setting, so a parked app's snapshot would
// restore the old contract on its next wake: the app is woken, then
// restarted, which also invalidates that snapshot.
func refreshDataAPIFresh(ctx context.Context, client *Client, slug string) (api.AppRestartResponse, error) {
	out, err := client.RestartAppFresh(ctx, slug)
	if err == nil || !dataAPIAppParked(ctx, client, slug) {
		return out, err
	}
	if _, err := client.Wake(ctx, slug); err != nil {
		return out, fmt.Errorf("wake the parked app before refreshing it: %w", err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, dataAPIParkedWakeTimeout)
	defer cancel()
	for {
		out, err = client.RestartAppFresh(waitCtx, slug)
		if err == nil {
			return out, nil
		}
		if app, getErr := client.GetApp(waitCtx, slug); getErr == nil && app.Status != "evicted_cold" && app.Status != "active" {
			return out, err
		}
		select {
		case <-waitCtx.Done():
			return out, fmt.Errorf("the parked app did not become active to refresh: %w", err)
		case <-time.After(time.Second):
		}
	}
}
