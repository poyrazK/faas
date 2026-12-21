package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

const (
	postgresDoctorUsage = "usage: gregale postgres doctor DATABASE [--app SLUG] [--scope SCOPE] [--env KEY] [--json]"
)

type postgresDoctorReport = postgresdiagnosis.Report

func cmdPostgresDoctor(args []string) int {
	fs := newFlagSet("postgres doctor", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to the linked app)")
	scope := fs.String("scope", "", "exact binding and release scope (defaults to the linked environment or default)")
	runtimeKey := fs.String("env", "DATABASE_URL", "runtime environment key to check")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	ref := strings.TrimSpace(fs.Arg(0))
	if fs.NArg() != 1 || ref == "" {
		PrintUsage(os.Stderr, postgresDoctorUsage, "postgres")
		return 1
	}
	slug, err := resolveAppFlagOrContext(*app)
	if err != nil {
		return printErr("Could not select an app", fmt.Errorf("pass --app SLUG or link an app: %w", err))
	}
	if !api.ValidAppSlug(slug) && !api.IsPreviewAppSlug(slug) {
		return printErr("Invalid app", api.ErrValidation("--app must name an app by its slug"))
	}
	selectedScope, err := resolveEnvironmentFlagOrContext(*scope)
	if err != nil {
		return printErr("Could not select a scope", err)
	}
	selectedScope = postgresDoctorScope(selectedScope)
	if problem := api.ValidateScope(selectedScope); problem != nil {
		return printErr("Invalid scope", problem)
	}
	if problem := api.ValidateEnvKey(*runtimeKey); problem != nil {
		return printErr("Invalid runtime environment key", problem)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	report, err := readPostgresDoctor(ctx, client, ref, slug, selectedScope, *runtimeKey)
	if err != nil {
		return printErr("Could not start PostgreSQL diagnosis", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else {
		renderPostgresDoctor(osStdout, report)
	}
	if report.Healthy {
		return 0
	}
	return 1
}

func postgresDoctorScope(scope string) string {
	return postgresdiagnosis.Scope(scope)
}

func readPostgresDoctor(ctx context.Context, client *Client, ref, slug, scope, runtimeKey string) (postgresDoctorReport, error) {
	org := client.ProjectOrganization()
	database, err := postgresDoctorReadDatabase(ctx, client, org, ref)
	if err != nil {
		return postgresDoctorReport{}, fmt.Errorf("resolve database: %w", err)
	}
	app, err := client.GetApp(ctx, slug)
	if err != nil {
		return postgresDoctorReport{}, fmt.Errorf("resolve app: %w", err)
	}
	if app.ID == "" || app.Slug != slug {
		return postgresDoctorReport{}, fmt.Errorf("app metadata did not identify %q", slug)
	}
	report := postgresDoctorReport{
		Organization: org, App: slug, AppID: app.ID, Scope: scope, RuntimeKey: runtimeKey,
		Bindings: []postgresdiagnosis.Binding{},
	}
	report.SetDatabase(database)
	databaseCheck := postgresdiagnosis.CheckDatabase(database)
	bindingCheck := checkPostgresDoctorBindings(ctx, client, &report)
	releaseCheck := report.CheckRelease(ctx, client, app.ProjectID != "")
	report.SetChecks(databaseCheck, bindingCheck, releaseCheck)
	report.ReadRecovery(ctx, client)
	if action := report.Recovery.Action; action != nil {
		action.CommandArgs = devSetupProfileArgs(action.CommandArgs)
	}
	return report, nil
}

func postgresDoctorReadDatabase(ctx context.Context, client *Client, org, ref string) (api.ManagedPostgresDatabase, error) {
	id, err := postgresDatabaseIDInOrganization(ctx, client, org, ref)
	if err != nil {
		return api.ManagedPostgresDatabase{}, err
	}
	database, err := getPostgresDatabaseInOrganization(ctx, client, org, id)
	if err == nil && (database.ID != id || database.Name == "") {
		return api.ManagedPostgresDatabase{}, fmt.Errorf("database metadata did not identify %q", id)
	}
	return database, err
}

func getPostgresDatabaseInOrganization(ctx context.Context, client *Client, org, id string) (api.ManagedPostgresDatabase, error) {
	if org != "" {
		return client.GetOrgManagedPostgresDatabase(ctx, org, id)
	}
	return client.GetManagedPostgresDatabase(ctx, id)
}

func postgresDatabaseIDInOrganization(ctx context.Context, client *Client, org, ref string) (string, error) {
	var catalog managedPostgresCatalogClient = client
	if org != "" && uuid.Validate(ref) != nil {
		list, err := client.ListOrgManagedPostgresDatabases(ctx, org)
		if err != nil {
			return "", err
		}
		catalog = managedPostgresCatalog{items: list.Items}
	}
	return postgresDatabaseID(ctx, catalog, ref)
}

func readPostgresBindingList(ctx context.Context, client *Client, org, id string) (api.ManagedPostgresBindingList, error) {
	if org != "" {
		return client.ListOrgManagedPostgresBindings(ctx, org, id)
	}
	return client.ListManagedPostgresBindings(ctx, id)
}

func checkPostgresDoctorBindings(ctx context.Context, client *Client, r *postgresDoctorReport) postgresdiagnosis.Check {
	bindings, err := readPostgresBindingList(ctx, client, r.Organization, r.Database.ID)
	if err != nil {
		return postgresdiagnosis.Check{Name: "runtime_binding", Status: postgresdiagnosis.Unknown, Code: "bindings_unavailable", Detail: "Could not read the database's bindings. Check PostgreSQL read access and try again.", NextAction: "review_postgres_read_access"}
	}
	for _, b := range bindings.Items {
		if b.DatabaseID != r.Database.ID || b.AppID != r.AppID || postgresDoctorScope(b.Scope) != r.Scope {
			continue
		}
		r.Bindings = append(r.Bindings, postgresdiagnosis.Binding{ID: b.ID, EnvironmentKey: b.EnvironmentKey, Access: b.Access, State: b.State,
			LastErrorCode: b.LastErrorCode, CredentialGeneration: b.CredentialGeneration, RotationPending: b.RotationPending})
	}
	return r.CheckBinding()
}

func renderPostgresDoctor(w io.Writer, r postgresDoctorReport) {
	_, _ = fmt.Fprintf(w, "PostgreSQL doctor for %s, app %s, scope %s", r.Database.Name, r.App, r.Scope)
	if r.Organization != "" {
		_, _ = fmt.Fprintf(w, ", organization %s", r.Organization)
	}
	_, _ = fmt.Fprintln(w)
	for _, check := range r.Checks {
		_, _ = fmt.Fprintf(w, "  %s %s (%s) — %s\n", doctorStatusMarker(check.Status), check.Name, check.Code, check.Detail)
	}
	_, _ = fmt.Fprintf(w, "  Database %s is %s", r.Database.ID, r.Database.State)
	if r.Database.LastErrorCode != "" {
		_, _ = fmt.Fprintf(w, " (%s)", r.Database.LastErrorCode)
	}
	_, _ = fmt.Fprintln(w)
	if r.RestoreReadiness != nil {
		renderPostgresRestoreReadiness(w, *r.RestoreReadiness)
	}
	if r.LatestRestoreVerification != nil {
		renderPostgresRestoreVerification(w, *r.LatestRestoreVerification)
	}
	renderPostgresRestoreDrillSummary(w, r.LatestRestoreDrillAttempt, r.LatestRestoreDrill)
	if recovery := r.Recovery; recovery != nil {
		_, _ = fmt.Fprintf(w, "  Recovery status %s (%s)\n", recovery.Status, recovery.Code)
		if action := recovery.Action; action != nil {
			_, _ = fmt.Fprintf(w, "    Next check %s\n", devSetupShellCommand(action.CommandArgs))
		}
	}
	_, _ = fmt.Fprintf(w, "  Runtime key %s\n", r.RuntimeKey)
	for _, binding := range r.Bindings {
		_, _ = fmt.Fprintf(w, "  Binding %s (%s, %s)", binding.EnvironmentKey, binding.Access, binding.State)
		if binding.LastErrorCode != "" {
			_, _ = fmt.Fprintf(w, " — %s", binding.LastErrorCode)
		}
		_, _ = fmt.Fprintln(w)
	}
	if r.DeploymentID != "" {
		_, _ = fmt.Fprintf(w, "  Latest attempted release %s", r.DeploymentID)
		if r.DeploymentStatus != "" {
			_, _ = fmt.Fprintf(w, " [%s]", r.DeploymentStatus)
		}
		if r.ReleaseStatus != "" {
			_, _ = fmt.Fprintf(w, " (release command %s)", r.ReleaseStatus)
		}
		_, _ = fmt.Fprintln(w)
	}
	switch {
	case r.ServingDeploymentIDs == nil:
		_, _ = fmt.Fprintln(w, "  Currently serving: unavailable")
	case len(r.ServingDeploymentIDs) == 0:
		_, _ = fmt.Fprintln(w, "  No release is currently serving in this scope.")
	default:
		_, _ = fmt.Fprintf(w, "  Currently serving: %s\n", strings.Join(r.ServingDeploymentIDs, ", "))
	}
	if len(r.ConnectivityProbes) > 0 {
		_, _ = fmt.Fprintln(w, "  Optional connection probes may wake the database.")
		for _, probe := range r.ConnectivityProbes {
			args := slices.Clone(probe.Argv)
			for i, arg := range args {
				args[i] = quoteCLIArg(arg)
			}
			_, _ = fmt.Fprintf(w, "    %s\n", strings.Join(args, " "))
		}
	}
	_, _ = fmt.Fprintln(w, "  Metadata only. No database connection was opened.")
}
