package main

import (
	"context"
	"fmt"
	"io"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
)

// managedPostgresPort is the TCP port managed PostgreSQL bindings connect to.
const managedPostgresPort = 5432

// announcePostgresEgress says how a newly bound app reaches its database.
// Tenant egress allows only TCP 80/443 by default (ADR-361); the binding
// itself opens the database port toward that database's own addresses on
// every plan (ADR-20261026150000). Binding commands used to also add 5432 to
// the app's extra egress ports, which opened it toward every host (prod hunt
// r95); they no longer widen it (ADR-20261026150000 amendment 2026-12-01 (2)).
func announcePostgresEgress(app api.AppResponse) {
	if slices.Contains(app.EgressPorts, managedPostgresPort) {
		return
	}
	PrintOK(osStderr, "App %s reaches this database on outbound TCP %d through the binding; other hosts stay closed on that port.", app.Slug, managedPostgresPort)
}

type postgresBindingLister interface {
	ListManagedPostgresBindings(context.Context, string) (api.ManagedPostgresBindingList, error)
}

// postgresBindingIsNew reports whether the app has no live binding for the
// scope and key on the database yet. An unreadable list counts as new, so
// the delivery guidance errs toward being shown.
func postgresBindingIsNew(ctx context.Context, client postgresBindingLister, databaseID, appID, scope, key string) bool {
	list, err := client.ListManagedPostgresBindings(ctx, databaseID)
	if err != nil {
		return true
	}
	for _, binding := range list.Items {
		if binding.AppID == appID && binding.Scope == scope && binding.EnvironmentKey == key && binding.State != "deleted" {
			return false
		}
	}
	return true
}

// printPostgresBindingDelivery says when a new binding reaches the app. On
// production-us an attached key stayed absent from the running instance
// until `app restart`, and a migration binding never appeared there at all,
// with nothing saying either (hunt #9, H9-P111).
// postgresMigrationEnvKey is the default key of a migration binding: the
// release task reads it, while DATABASE_URL stays the running app's.
const postgresMigrationEnvKey = "MIGRATION_DATABASE_URL"

func printPostgresBindingDelivery(w io.Writer, appSlug, key, access string) {
	if access == "migration" {
		_, _ = fmt.Fprintf(w, "%s is delivered only to the release task (release.command); serving instances and `app exec` never receive migration credentials.\n", key)
		if key == "DATABASE_URL" {
			_, _ = fmt.Fprintf(w, "Warning: the running app will not see DATABASE_URL from this binding. Attach a read_write binding for the app, and name this one %s.\n", postgresMigrationEnvKey)
		}
		return
	}
	_, _ = fmt.Fprintf(w, "Running instances keep their current environment; %s applies when the app next starts. Run `gregale app restart %s` to apply it now.\n", key, appSlug)
}
