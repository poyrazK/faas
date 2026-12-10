package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
	"github.com/onebox-faas/faas/pkg/postgressetup"
)

type addPostgresSetupOptions struct {
	postgressetup.Options
	dryRun bool
	wait   time.Duration
}

type addPostgresSetupReport struct {
	postgressetup.Plan
}

func runAddPostgresSetup(ctx context.Context, client *Client, app api.AppResponse, options addPostgresSetupOptions) int {
	postgres := postgressetup.Client{Client: client, Organization: client.ProjectOrganization()}
	plan, err := postgressetup.Read(ctx, postgres, app, options.Options)
	plan.DryRun = options.dryRun
	report := addPostgresSetupReport{Plan: plan}
	if err != nil {
		return report.stop("blocked", "preflight_failed", "Could not read the setup metadata.", err)
	}
	if report.HasBlockers() || options.dryRun {
		return report.render()
	}

	database := api.ManagedPostgresDatabase{ID: report.Database.ID, Name: report.Database.Name, Region: report.Database.Region, State: report.Database.State}
	if report.DatabaseAction == "create" {
		var err error
		options.Create.Region = report.Database.Region
		database, err = createAddPostgresDatabase(ctx, postgres, app.Slug, report.Scope, options.RuntimeKey, options.Create)
		if err != nil {
			return report.stop("incomplete", "database_create_failed", "Could not create the database. Rerun setup to check for existing resources.", err)
		}
		if database.ID == "" || database.Name != options.Create.Name {
			return report.stop("incomplete", "database_identity_unavailable", "Could not confirm the created database. Rerun setup to check for existing resources.", nil)
		}
	}
	database, err = waitForManagedPostgresDatabase(ctx, postgres, database, options.wait)
	report.SetDatabase(database)
	if err != nil {
		return report.stop("incomplete", "database_not_ready", "Rerun setup to continue waiting for the database.", err)
	}
	for i := range report.Bindings {
		scope := report.Scope
		if err := report.applyBinding(ctx, postgres, i, options.wait); err != nil {
			return report.stop("incomplete", "binding_not_ready", fmt.Sprintf("Could not finish %s. Rerun setup to continue with the same database and bindings.", report.Bindings[i].Key), err)
		}
		if scope != report.Scope && i+1 < len(report.Bindings) {
			if err := report.ReadBindings(ctx, postgres, i+1); err != nil {
				return report.stop("incomplete", "preflight_failed", "Could not check the remaining binding in the resolved scope. Rerun setup to continue.", err)
			}
			if report.HasBlockers() {
				report.Status = "incomplete"
				return report.render()
			}
		}
	}
	report.Status = "ready"
	return report.render()
}

func (r *addPostgresSetupReport) applyBinding(ctx context.Context, client postgressetup.Client, index int, timeout time.Duration) error {
	binding := &r.Bindings[index]
	current := api.ManagedPostgresBinding{ID: binding.ID, State: binding.State}
	if binding.ID == "" || binding.State == "failed" {
		request := api.CreateManagedPostgresBindingRequest{AppID: r.AppID, Scope: r.Scope, EnvironmentKey: binding.Key, Access: binding.Access}
		key := addResourceIdempotencyKey("binding", r.AppID, r.Database.ID, r.Scope, binding.Key, "access", binding.Access)
		var err error
		current, err = client.CreateManagedPostgresBinding(api.ContextWithIdempotencyKey(ctx, key), r.Database.ID, request)
		if err != nil {
			var adopted bool
			current, adopted = adoptPostgresBindingAfterUncertainError(ctx, client, err, r.Database.ID, r.AppID, r.Scope, binding.Key)
			if !adopted || current.Access != binding.Access || current.DatabaseID != r.Database.ID {
				return err
			}
		}
		if current.ID == "" || current.DatabaseID != r.Database.ID || current.AppID != r.AppID ||
			current.EnvironmentKey != binding.Key || current.Access != binding.Access {
			return fmt.Errorf("binding response did not identify the requested target")
		}
		if postgresDoctorScope(current.Scope) != r.Scope {
			if index != 0 || r.Scope != "production" || current.Scope != api.DefaultEnvScope {
				return fmt.Errorf("binding response returned an unexpected environment scope")
			}
			r.Scope = current.Scope
		}
	}
	binding.ID, binding.State = current.ID, current.State
	current, err := waitForManagedPostgresBinding(ctx, client, current, timeout)
	binding.State = current.State
	return err
}

func (r *addPostgresSetupReport) stop(status, code, detail string, err error) int {
	r.Status = status
	var problem *api.APIError
	if errors.As(err, &problem) && problem.Problem.Code != "" {
		code = problem.Problem.Code
	}
	r.AddIssue(code, detail)
	return r.render()
}

func (r *addPostgresSetupReport) render() int {
	if !r.DryRun && r.Database.ID != "" && r.Bindings[0].Access != "migration" {
		r.DoctorArgv = postgresdiagnosis.DoctorArgv(r.Organization, r.App, r.Scope, r.Database.ID, r.Bindings[0].Key)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(r)); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "PostgreSQL setup for %s in %s [%s]\n", r.App, r.Scope, r.Status)
		_, _ = fmt.Fprintf(osStdout, "  Database %s in %s (%s %s)\n", r.Database.Name, r.Database.Region, r.DatabaseAction, r.Database.State)
		for _, binding := range r.Bindings {
			_, _ = fmt.Fprintf(osStdout, "  %s %s (%s, %s)\n", binding.Action, binding.Key, binding.Access, binding.State)
		}
		for _, issue := range r.Issues {
			_, _ = fmt.Fprintf(osStdout, "  %s (%s)\n", issue.Detail, issue.Code)
		}
		if r.Status == "ready" {
			_, _ = fmt.Fprintln(osStdout, "Run schema changes through the app's release command using MIGRATION_DATABASE_URL.")
		}
		if len(r.DoctorArgv) > 0 {
			argv := slices.Clone(r.DoctorArgv)
			for i, arg := range argv {
				argv[i] = quoteCLIArg(arg)
			}
			_, _ = fmt.Fprintf(osStdout, "  %s\n", strings.Join(argv, " "))
		}
	}
	if r.Status == "ready" || r.Status == "planned" {
		return 0
	}
	return 1
}
