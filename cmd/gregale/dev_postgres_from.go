package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

// `gregale dev --postgres-from DATABASE` starts the developer database as a
// copy of a managed database (ADR-20261222125255).

// resolveDevPostgresFrom applies dev.postgres_from and validates the choice.
// Naming a source implies --postgres; an explicit --postgres=false drops the
// manifest's source. A copy lives in its source's region, so source and region
// exclude each other: a flag wins over the manifest's other one.
func resolveDevPostgresFrom(manifest *gregalemanifest.Manifest, explicit map[string]bool, from *string, postgres *bool, region *string) error {
	if explicit["postgres"] && !*postgres {
		if explicit["postgres-from"] && *from != "" {
			return errors.New("--postgres-from cannot be combined with --postgres=false")
		}
		*from = ""
		return nil
	}
	if !explicit["postgres-from"] && !explicit["postgres-region"] && manifest != nil && manifest.Dev != nil {
		*from = manifest.Dev.PostgresFrom
	}
	if *from == "" {
		return nil
	}
	if !explicit["postgres-region"] {
		*region = ""
	}
	if *region != "" {
		return errors.New("--postgres-region cannot be combined with --postgres-from: a copy lives in its source's region")
	}
	*postgres = true
	return nil
}

// resolveDevPostgresSource turns a database name or ID into the ID the
// session request carries.
func resolveDevPostgresSource(client *Client, reference string) (string, error) {
	if reference == "" {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	database, err := resolveManagedPostgresDatabase(ctx, client, reference)
	if err != nil {
		return "", fmt.Errorf("find database %s: %w", reference, err)
	}
	return database.ID, nil
}

// withDevPostgresSource adds the copy's source to a session request. Every
// renewal carries it: if the copy was deleted meanwhile, the session gets a
// new copy rather than an empty database.
func withDevPostgresSource(req api.UpsertDevSessionRequest, sourceID string) api.UpsertDevSessionRequest {
	if sourceID != "" {
		req.Postgres = &api.DevPostgresRequest{SourceDatabaseID: sourceID}
	}
	return req
}

// devPostgresCopyPending explains why the first sync does not start: unlike an
// empty database, a copy can take longer than the wait, and syncing without
// it would run the app and its migrations against nothing.
func devPostgresCopyPending(postgres *api.DevPostgresResponse, from string) error {
	if from == "" || postgres == nil || postgres.BindingState == "ready" {
		return nil
	}
	return fmt.Errorf("the copy of %s is still %s; run the same command again to keep waiting", from, postgres.BindingState)
}
