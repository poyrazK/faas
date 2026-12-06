package main

// commands_registry_owner.go lets `gregale registry list|set|rm` act on an
// app (--app) or a project (--project, ADR-20261205140000): a project's
// credentials serve every app of the project for the hosts the app holds
// none for, including apps its next deploy creates.

import (
	"context"
	"errors"
	"flag"

	"github.com/onebox-faas/faas/pkg/api"
)

type registryOwner struct{ app, project string }

func registryOwnerFlags(fs *flag.FlagSet) *registryOwner {
	o := &registryOwner{}
	fs.StringVar(&o.app, "app", "", "app slug (or --project)")
	fs.StringVar(&o.project, "project", "", "project slug: credentials every app of the project pulls with when it holds none for the host")
	return o
}

// check requires exactly one of --app and --project.
func (o *registryOwner) check() error {
	switch {
	case o.app == "" && o.project == "":
		return errors.New("name the credential's owner with --app or --project")
	case o.app != "" && o.project != "":
		return errors.New("--app and --project are mutually exclusive")
	}
	return nil
}

func (o *registryOwner) label() string {
	if o.project != "" {
		return "project " + o.project
	}
	return o.app
}

func (o *registryOwner) list(ctx context.Context, client *Client) (api.AppRegistryCredentialListResponse, error) {
	if o.project != "" {
		return client.ListProjectRegistryCredentials(ctx, o.project)
	}
	return client.ListAppRegistryCredentials(ctx, o.app)
}

func (o *registryOwner) set(ctx context.Context, client *Client, registry, username, password string) (api.AppRegistryCredentialResponse, error) {
	if o.project != "" {
		return client.SetProjectRegistryCredential(ctx, o.project, registry, username, password)
	}
	return client.SetAppRegistryCredential(ctx, o.app, registry, username, password)
}

func (o *registryOwner) remove(ctx context.Context, client *Client, registry string) error {
	if o.project != "" {
		return client.DeleteProjectRegistryCredential(ctx, o.project, registry)
	}
	return client.DeleteAppRegistryCredential(ctx, o.app, registry)
}
