package main

// Data-only developer sessions for Compose projects (ADR-20261203140817):
// `gregale dev --postgres` or `--bucket NAME` in a directory where
// `gregale dev --local` runs a Compose project creates or renews that
// directory's session and deploys nothing. `dev --local` then uses the
// session's database through a local login, and its buckets.

import (
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// devComposeDataOnlyConflicts are the flags that need a deployed session app.
func devComposeDataOnlyConflicts(debug, watch bool, watchCommand, goCommand, postgresSeed string, once bool, envFile, serviceOverrideFile string) error {
	for _, c := range []struct {
		set  bool
		flag string
	}{
		{debug, "--debug"}, {watch || watchCommand != "", "--watch"}, {goCommand != "", "--go-command"},
		{postgresSeed != "", "--postgres-seed"}, {once, "--once"},
		{envFile != "", "--env-file (dev.env_file)"}, {serviceOverrideFile != "", "--service-override-file"},
	} {
		if c.set {
			return fmt.Errorf("%s needs a deployed app; in a Compose project gregale dev only keeps the session's database and buckets for gregale dev --local", c.flag)
		}
	}
	return nil
}

// runDevComposeDataOnlySession creates or renews the session's data and
// stops there.
func runDevComposeDataOnlySession(client *Client, project, sourceDir string, req api.UpsertDevSessionRequest) int {
	session, err := upsertDevSession(client, project, req)
	if err != nil {
		return printErr("Could not create developer environment", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(session))
	}
	PrintOK(osStdout, "Developer session %s for the Compose project in %s (nothing deployed)", project, sourceDir)
	if session.Postgres != nil {
		PrintProgress(osStdout, "Postgres %s: %s", session.Postgres.Name, session.Postgres.State)
	}
	for _, b := range session.Buckets {
		PrintProgress(osStdout, "Bucket %s", b.Bucket.Name)
	}
	PrintProgress(osStdout, "Expires %s; run this command again to renew it. Its database and buckets go with it.", session.ExpiresAt.Local().Format(time.RFC1123))
	PrintProgress(osStdout, "Next: gregale dev --local")
	PrintProgress(osStdout, "Stop: gregale dev --stop")
	return 0
}
