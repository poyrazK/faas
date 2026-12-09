package postgressetup

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

// The same setup uses the existing personal and organization Postgres routes.
type Client struct {
	*api.Client
	Organization string
}

func (c Client) ListManagedPostgresDatabases(ctx context.Context) (api.ManagedPostgresDatabaseList, error) {
	if c.Organization != "" {
		return c.ListOrgManagedPostgresDatabases(ctx, c.Organization)
	}
	return c.Client.ListManagedPostgresDatabases(ctx)
}

func (c Client) GetManagedPostgresCapabilities(ctx context.Context, region string) (api.ManagedPostgresCapabilities, error) {
	if c.Organization != "" {
		return c.GetOrgManagedPostgresCapabilities(ctx, c.Organization, region)
	}
	return c.Client.GetManagedPostgresCapabilities(ctx, region)
}

func (c Client) CreateManagedPostgresDatabase(ctx context.Context, request api.CreateManagedPostgresDatabaseRequest) (api.ManagedPostgresDatabase, error) {
	if c.Organization != "" {
		return c.CreateOrgManagedPostgresDatabase(ctx, c.Organization, request)
	}
	return c.Client.CreateManagedPostgresDatabase(ctx, request)
}

func (c Client) GetManagedPostgresDatabase(ctx context.Context, id string) (api.ManagedPostgresDatabase, error) {
	if c.Organization != "" {
		return c.GetOrgManagedPostgresDatabase(ctx, c.Organization, id)
	}
	return c.Client.GetManagedPostgresDatabase(ctx, id)
}

func (c Client) ListManagedPostgresBindings(ctx context.Context, id string) (api.ManagedPostgresBindingList, error) {
	if c.Organization != "" {
		return c.ListOrgManagedPostgresBindings(ctx, c.Organization, id)
	}
	return c.Client.ListManagedPostgresBindings(ctx, id)
}

func (c Client) CreateManagedPostgresBinding(ctx context.Context, id string, request api.CreateManagedPostgresBindingRequest) (api.ManagedPostgresBinding, error) {
	if c.Organization != "" {
		return c.CreateOrgManagedPostgresBinding(ctx, c.Organization, id, request)
	}
	return c.Client.CreateManagedPostgresBinding(ctx, id, request)
}

func (c Client) GetManagedPostgresBinding(ctx context.Context, id string) (api.ManagedPostgresBinding, error) {
	if c.Organization != "" {
		return c.GetOrgManagedPostgresBinding(ctx, c.Organization, id)
	}
	return c.Client.GetManagedPostgresBinding(ctx, id)
}
