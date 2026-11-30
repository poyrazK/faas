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

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

func cmdPostgresIncident(args []string) int {
	fs := newFlagSet("postgres incident", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to the linked app)")
	scope := fs.String("scope", "", "exact app binding scope (defaults to the linked environment or default)")
	since := fs.String("since", "", "lookback such as 30m or 2h (default 30m)")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	ref := strings.TrimSpace(fs.Arg(0))
	if fs.NArg() != 1 || ref == "" {
		PrintUsage(os.Stderr, "usage: gregale postgres incident get DATABASE [--app SLUG] [--env SCOPE] [--since DURATION] [--json]", "postgres")
		return 1
	}
	lookback, err := postgresdiagnosis.IncidentLookback(*since)
	if err != nil {
		return printErr("Invalid incident period", err)
	}
	slug, err := resolveAppFlagOrContext(*app)
	if err != nil {
		return printErr("Could not select an app", err)
	}
	if !api.ValidAppSlug(slug) && !api.IsPreviewAppSlug(slug) {
		return printErr("Invalid app", api.ErrValidation("--app must name an app by its slug"))
	}
	selectedScope, err := resolveEnvironmentFlagOrContext(*scope)
	if err != nil {
		return printErr("Could not select a scope", err)
	}
	selectedScope = postgresdiagnosis.Scope(selectedScope)
	if problem := api.ValidateScope(selectedScope); problem != nil {
		return printErr("Invalid scope", problem)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	target, err := resolveBoundPostgresTarget(ctx, client, slug, selectedScope, ref)
	if err != nil {
		return printErr("Could not select the incident target", err)
	}
	report := postgresdiagnosis.ReadIncident(ctx, client, target, lookback, true)
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	renderPostgresIncident(osStdout, report)
	return 0
}

func resolveBoundPostgresTarget(ctx context.Context, client *Client, slug, scope, ref string) (postgresdiagnosis.IncidentTarget, error) {
	app, err := client.GetApp(ctx, slug)
	if err != nil {
		return postgresdiagnosis.IncidentTarget{}, err
	}
	if app.ID == "" || app.Slug != slug {
		return postgresdiagnosis.IncidentTarget{}, fmt.Errorf("app metadata did not identify %q", slug)
	}
	org := client.ProjectOrganization()
	id, err := postgresDatabaseIDInOrganization(ctx, client, org, ref)
	if err != nil {
		return postgresdiagnosis.IncidentTarget{}, err
	}
	bindings, err := readPostgresBindingList(ctx, client, org, id)
	if err != nil {
		return postgresdiagnosis.IncidentTarget{}, fmt.Errorf("confirm app binding: %w", err)
	}
	if !slices.ContainsFunc(bindings.Items, func(b api.ManagedPostgresBinding) bool {
		return b.AppID == app.ID && b.DatabaseID == id && postgresdiagnosis.Scope(b.Scope) == scope && b.State != "deleted"
	}) {
		return postgresdiagnosis.IncidentTarget{}, api.ErrValidation("the database is not bound to the selected app and scope")
	}
	return postgresdiagnosis.IncidentTarget{App: slug, AppID: app.ID, Scope: scope, ProjectID: app.ProjectID, Organization: org, DatabaseID: id}, nil
}

func renderPostgresIncident(w io.Writer, r postgresdiagnosis.IncidentReport) {
	_, _ = fmt.Fprintf(w, "PostgreSQL incident for %s, app %s, scope %s\n", r.Database, r.App, r.Scope)
	_, _ = fmt.Fprintf(w, "  %s (%s) · %s\n", r.Status, r.Code, r.Detail)
	_, _ = fmt.Fprintf(w, "  Requested lookback from %s\n", r.Since.Format(time.RFC3339))
	_, _ = fmt.Fprintf(w, "  Serving release evidence: %s (%s)\n", r.Release.Status, r.Release.Code)
	for _, id := range r.Release.ServingDeploymentIDs {
		_, _ = fmt.Fprintf(w, "    %s\n", id)
	}
	_, _ = fmt.Fprintf(w, "  Provider health: %s (%s)\n", r.Health.Status, r.Health.Code)
	if r.Health.ObservedAt != nil {
		_, _ = fmt.Fprintf(w, "    %s, compute %s, sampled %s\n", r.Health.ProviderHealth, r.Health.ComputeState, r.Health.ObservedAt.Format(time.RFC3339))
	}
	_, _ = fmt.Fprintf(w, "  Recorded wakes: %s (%s)\n", r.Activity.Status, r.Activity.Code)
	if r.Activity.Starts != nil {
		_, _ = fmt.Fprintf(w, "    %d starts across the database\n", *r.Activity.Starts)
	}
	for _, started := range r.Activity.RecentStarts {
		_, _ = fmt.Fprintf(w, "    %s\n", started.Format(time.RFC3339))
	}
	_, _ = fmt.Fprintf(w, "  App-wide PostgreSQL spans: %s (%s)\n", r.Dependencies.Status, r.Dependencies.Code)
	for _, group := range r.Dependencies.Groups {
		_, _ = fmt.Fprintf(w, "    %d represented calls, %d errors, p95 %d ms\n", group.Calls, group.ErrorCalls, group.P95MS)
	}
	renderIncidentConnectionBudget(w, r.ConnectionBudget, r.NextAction)
	_, _ = fmt.Fprintf(w, "  Next action: %s\n", strings.ReplaceAll(r.NextAction, "_", " "))
}

func renderIncidentConnectionBudget(w io.Writer, b postgresdiagnosis.IncidentConnectionBudget, primaryAction string) {
	_, _ = fmt.Fprintf(w, "  Connection budget: %s (%s)\n", b.Status, b.Code)
	if b.ModeledPeakConnections != nil {
		demand := "modeled peak"
		if b.Enforced != nil && *b.Enforced {
			demand = "reserved connections"
		}
		capacity := "unknown"
		if b.UsableConnections != nil {
			capacity = fmt.Sprint(*b.UsableConnections)
		}
		_, _ = fmt.Fprintf(w, "    %s %d, qualified usable capacity %s\n", demand, *b.ModeledPeakConnections, capacity)
	}
	if b.HeadroomConnections != nil {
		_, _ = fmt.Fprintf(w, "    Connection headroom %d\n", *b.HeadroomConnections)
	}
	if b.CheckedAt != nil && b.ExpiresAt != nil {
		_, _ = fmt.Fprintf(w, "    Checked %s, expires %s\n", b.CheckedAt.Format(time.RFC3339Nano), b.ExpiresAt.Format(time.RFC3339Nano))
	}
	if len(b.Reasons) > 0 {
		_, _ = fmt.Fprintf(w, "    Evidence: %s\n", strings.Join(b.Reasons, ", "))
	}
	if b.NextAction != "" && b.NextAction != primaryAction {
		_, _ = fmt.Fprintf(w, "    Budget next action: %s\n", strings.ReplaceAll(b.NextAction, "_", " "))
	}
}
