package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

type postgresDeployBindingError struct {
	error
	appID, scope, database, key string
}

func (e *postgresDeployBindingError) Unwrap() error { return e.error }

func printPostgresDeployBindingDiagnosis(ctx context.Context, client *Client, out io.Writer, app string, err error) {
	var failure *postgresDeployBindingError
	if !errors.As(err, &failure) {
		return
	}
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	printDeployPostgresDoctor(out, client.ProjectOrganization(), app, failure.scope, failure.database, failure.key)
	printPostgresDeployServing(readCtx, client, out, app, failure.appID, failure.scope)
}

func printPostgresReleaseDiagnosis(ctx context.Context, client *Client, out io.Writer, app string, d api.DeploymentResponse) {
	bindingFailure := strings.HasPrefix(d.ErrorCode, "managed_postgres_binding_")
	if !bindingFailure && d.ErrorCode != api.CodeReleaseCommandFailed &&
		(d.Release == nil || !api.AppTaskStatus(d.Release.Status).Terminal() || d.Release.Status == string(api.AppTaskStatusSucceeded)) {
		return
	}
	if !api.ValidAppSlug(app) || d.ID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if !bindingFailure && d.Release == nil {
		observed, err := client.GetDeployment(ctx, d.ID)
		if err != nil || observed.ID != d.ID || (d.AppID != "" && observed.AppID != d.AppID) ||
			(d.Scope != "" && postgresdiagnosis.Scope(observed.Scope) != postgresdiagnosis.Scope(d.Scope)) {
			return
		}
		d = observed
	}
	if d.AppID == "" {
		return
	}
	migrationDatabases := map[string]bool{}
	if d.Release != nil {
		for _, database := range d.Release.MigrationDatabases {
			migrationDatabases[database.ID] = true
		}
	}
	if !bindingFailure && len(migrationDatabases) == 0 {
		return
	}
	scope := postgresdiagnosis.Scope(d.Scope)
	environment := scope
	if scope == api.DefaultEnvScope {
		environment = ""
	} else if !api.ValidProjectEnvironmentSlug(scope) {
		return
	}
	page, err := client.GetAppResourceInventory(ctx, app, "databases", environment, 100, 0)
	if err != nil || page.AppID != d.AppID || page.Scope != scope || page.Kind != "databases" {
		return
	}
	printed := map[string]bool{}
	for _, item := range page.Items {
		b := item.Binding
		if item.ID == "" || item.AppID != d.AppID || item.Scope != scope || b == nil ||
			b.DatabaseID != item.ID || b.AppID != d.AppID || b.Scope != scope || b.Access == "migration" ||
			api.ValidateEnvKey(b.EnvironmentKey) != nil || b.State == "deleted" ||
			(!migrationDatabases[item.ID] && (!bindingFailure || b.State == "ready")) {
			continue
		}
		key := item.ID + "\x00" + b.EnvironmentKey
		if printed[key] {
			continue
		}
		printDeployPostgresDoctor(out, client.ProjectOrganization(), app, scope, item.ID, b.EnvironmentKey)
		printed[key] = true
	}
	if len(printed) > 0 {
		printPostgresDeployServing(ctx, client, out, app, d.AppID, scope)
	}
}

func printDeployPostgresDoctor(out io.Writer, org, app, scope, database, key string) {
	args := postgresdiagnosis.DoctorArgv(org, app, scope, database, key)
	for i, arg := range args {
		args[i] = quoteCLIArg(arg)
	}
	_, _ = fmt.Fprintf(out, "  Check Postgres with %s\n", strings.Join(args, " "))
}

func printPostgresDeployServing(ctx context.Context, client *Client, out io.Writer, app, appID, scope string) {
	review, err := postgresdiagnosis.ReadReleaseReview(ctx, client, app, scope)
	if err == nil && review.AppID == appID && postgresdiagnosis.Scope(review.Scope) == scope && len(review.ServingDeploymentIDs) != 0 {
		_, _ = fmt.Fprintf(out, "  Still serving in %s: %s\n", scope, strings.Join(review.ServingDeploymentIDs, ", "))
	}
}
