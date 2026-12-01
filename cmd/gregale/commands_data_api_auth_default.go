package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// dataAPIAuthLookup is the part of the management client the default Auth
// app lookup reads.
type dataAPIAuthLookup interface {
	ListManagedPostgresBindings(context.Context, string) (api.ManagedPostgresBindingList, error)
	ListManagedPostgresDatabases(context.Context) (api.ManagedPostgresDatabaseList, error)
	ListApps(context.Context) ([]api.AppResponse, error)
}

// errNoDataAPIAuthApp and errSeveralDataAPIAuthApps tell the caller why no
// default could be chosen; both messages name the flags that decide instead.
var (
	errNoDataAPIAuthApp       = errors.New("no Gregale Auth app found: create one with `gregale auth create`, or pass --issuer, --jwks-url and --audience for another identity provider")
	errSeveralDataAPIAuthApps = errors.New("several Gregale Auth apps")
)

// defaultDataAPIAuthApp picks the Auth app whose tokens a new Data API
// verifies when `data-api create` names neither --auth nor an external
// issuer (ADR-20261129120500). An Auth app is an app holding a live
// managed PostgreSQL binding with access "auth". The Auth app on the API's
// own database wins; otherwise the account must have exactly one. Several
// candidates are an error that lists them, never a guess.
func defaultDataAPIAuthApp(ctx context.Context, client dataAPIAuthLookup, databaseID string) (string, error) {
	local, err := dataAPIAuthAppIDs(ctx, client, []string{databaseID})
	if err != nil {
		return "", err
	}
	candidates := local
	if len(candidates) == 0 {
		databases, err := client.ListManagedPostgresDatabases(ctx)
		if err != nil {
			return "", fmt.Errorf("list databases: %w", err)
		}
		ids := make([]string, 0, len(databases.Items))
		for _, db := range databases.Items {
			if db.ID != databaseID {
				ids = append(ids, db.ID)
			}
		}
		if candidates, err = dataAPIAuthAppIDs(ctx, client, ids); err != nil {
			return "", err
		}
	}
	if len(candidates) == 0 {
		return "", errNoDataAPIAuthApp
	}
	apps, err := client.ListApps(ctx)
	if err != nil {
		return "", fmt.Errorf("list apps: %w", err)
	}
	slugs := make([]string, 0, len(candidates))
	for _, app := range apps {
		if slices.Contains(candidates, app.ID) {
			slugs = append(slugs, app.Slug)
		}
	}
	slices.Sort(slugs)
	switch len(slugs) {
	case 0:
		return "", errNoDataAPIAuthApp
	case 1:
		return slugs[0], nil
	}
	where := "this account"
	if len(local) > 0 {
		where = "this database"
	}
	return "", fmt.Errorf("%w on %s (%s): pass --auth NAME to choose one", errSeveralDataAPIAuthApps, where, strings.Join(slugs, ", "))
}

// dataAPIAuthAppIDs returns the distinct apps with a live "auth" binding on
// any of the databases.
func dataAPIAuthAppIDs(ctx context.Context, client dataAPIAuthLookup, databaseIDs []string) ([]string, error) {
	var ids []string
	for _, databaseID := range databaseIDs {
		bindings, err := client.ListManagedPostgresBindings(ctx, databaseID)
		if err != nil {
			return nil, fmt.Errorf("list bindings: %w", err)
		}
		for _, binding := range bindings.Items {
			if binding.Access == "auth" && dataAPIAuthBindingLive(binding.State) && !slices.Contains(ids, binding.AppID) {
				ids = append(ids, binding.AppID)
			}
		}
	}
	return ids, nil
}

// dataAPIAuthBindingLive excludes bindings being removed or never usable.
func dataAPIAuthBindingLive(state string) bool {
	return state == "ready" || state == "provisioning"
}
