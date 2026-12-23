// adr: 20261219113705 amendment 1 — stop serving a non-production scope.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
)

const releaseStopUsage = "usage: gregale release stop APP --env SCOPE [--yes]"

// cmdReleaseStop stops serving a standalone app's non-production scope:
// builds in it are cancelled and its live deployment stops serving, so its
// URL stops answering. The scope's variables, secrets and policies stay; a
// later deploy to it serves again.
func cmdReleaseStop(args []string) int {
	flags, positional := splitArgsForFlags(args, "yes")
	fs := newFlagSet("release-stop", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "confirm the stop")
	scope := fs.String("env", "", "the scope to stop (staging, qa, ...)")
	fs.StringVar(scope, "scope", "", "alias for --env")
	if err := fs.Parse(flags); err != nil || len(positional) != 1 || *scope == "" {
		PrintUsage(os.Stderr, releaseStopUsage, "release-stop")
		return 1
	}
	app := positional[0]
	if !api.ValidAppSlug(app) {
		return printErr("Invalid app slug", fmt.Errorf("%q does not match the app slug contract", app))
	}
	if problem := api.ValidateScope(*scope); problem != nil {
		return printErr("Invalid scope", problem)
	}
	if !*yes {
		question := fmt.Sprintf("Stop serving app %s's %s scope? Its builds are cancelled and its URL stops answering; its settings stay, and a deploy to it serves again.", app, *scope)
		if code := confirmYesNo(question, "--yes", "stopping the scope"); code != 0 {
			return code
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	stopped, err := client.StopAppScope(context.Background(), app, *scope)
	if err != nil {
		return printErr("Could not stop the scope", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(stopped))
	}
	if stopped.Cancelled == 0 && stopped.Superseded == 0 {
		PrintOK(osStdout, "Nothing was serving or building in %s's %s scope", app, *scope)
		return 0
	}
	PrintOK(osStdout, "Stopped %s's %s scope (%d serving, %d building)", app, *scope, stopped.Superseded, stopped.Cancelled)
	return 0
}
