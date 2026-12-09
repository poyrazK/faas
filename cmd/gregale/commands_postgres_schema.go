package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
	"github.com/onebox-faas/faas/pkg/postgresschema"
)

type postgresSchemaTarget struct {
	DatabaseID    string `json:"database_id"`
	AppID         string `json:"app_id"`
	ProjectID     string `json:"project_id,omitempty"`
	EnvironmentID string `json:"environment_id,omitempty"`
	Organization  string `json:"organization,omitempty"`
	Scope         string `json:"scope"`
	Namespace     string `json:"schema"`
}

type postgresSchemaResult struct {
	SchemaVersion int                    `json:"schema_version"`
	Status        string                 `json:"status"`
	Code          string                 `json:"code"`
	Detail        string                 `json:"detail"`
	Target        *postgresSchemaTarget  `json:"target,omitempty"`
	SnapshotPath  string                 `json:"snapshot_path,omitempty"`
	Changes       []postgresSchemaChange `json:"changes"`
}

type postgresSchemaProblem struct {
	code, detail, nextAction string
}

func cmdPostgresSchema(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "manifest":
			return cmdPostgresSchemaManifest(args[1:])
		case "compare", "check-manifest":
			return cmdPostgresSchemaCheckManifest(args[1:])
		case "review":
			return cmdPostgresSchemaReview(args[1:])
		case "verify":
			return cmdPostgresSchemaVerify(args[1:])
		case "adopt":
			return cmdPostgresSchemaAdopt(args[1:])
		case "handoff":
			return cmdPostgresSchemaHandoff(args[1:])
		}
	}
	if len(args) == 0 || (args[0] != "snapshot" && args[0] != "check") {
		PrintUsage(os.Stderr, "usage: gregale postgres schema <snapshot|check|manifest|compare|review|verify|adopt|handoff>", "postgres")
		return 1
	}
	snapshot := args[0] == "snapshot"
	fs := newFlagSet("postgres schema "+args[0], flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to the linked app)")
	scope := fs.String("scope", "", "exact binding scope (defaults to the linked environment or default)")
	fileFlag, help := "baseline", "saved PostgreSQL schema baseline JSON"
	if snapshot {
		fileFlag, help = "out", "new file for the PostgreSQL schema baseline"
	}
	file := fs.String(fileFlag, "", help)
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	ref := strings.TrimSpace(fs.Arg(0))
	if fs.NArg() != 1 || ref == "" || *file == "" {
		PrintUsage(os.Stderr, "usage: gregale postgres schema "+args[0]+" DATABASE --"+fileFlag+" FILE [--app SLUG] [--scope SCOPE] [--json]", "postgres")
		return 1
	}

	result := postgresSchemaResult{SchemaVersion: 1, Changes: []postgresSchemaChange{}}
	var baseline postgresSchemaSnapshot
	var err error
	if snapshot {
		if _, err := os.Lstat(*file); !errors.Is(err, os.ErrNotExist) {
			return result.unknown("schema_snapshot_path_unavailable", "Choose a new path with --out.")
		}
	} else {
		baseline, err = readPostgresSchemaSnapshot(*file)
		if err != nil {
			return result.unknown("schema_baseline_invalid", "Use a complete version 1 baseline saved by postgres schema snapshot.")
		}
	}
	slug, err := resolveAppFlagOrContext(*app)
	if err != nil || (!api.ValidAppSlug(slug) && !api.IsPreviewAppSlug(slug)) {
		return result.unknown("schema_target_unavailable", "Provide a linked app or a valid --app slug.")
	}
	selectedScope, err := resolveEnvironmentFlagOrContext(*scope)
	selectedScope = postgresdiagnosis.Scope(selectedScope)
	if err != nil || api.ValidateScope(selectedScope) != nil {
		return result.unknown("schema_target_unavailable", "Select a valid app binding scope.")
	}
	client, err := authedClient()
	if err != nil {
		return result.unknown("schema_target_unavailable", "Sign in to Gregale with access to the target app and database.")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	target, err := resolvePostgresSchemaTarget(ctx, client, slug, selectedScope, ref)
	if err != nil {
		return result.unknown("schema_target_unavailable", "Verify the database binding and read access for the selected app and scope.")
	}
	result.Target = &target
	if !snapshot && baseline.Target != target {
		return result.unknown("schema_baseline_target_mismatch", "Use a baseline captured from this exact database, app, and environment.")
	}
	objects, problem := readCheckedPostgresSchema(ctx, client, slug, ref, target)
	if problem != nil {
		return result.unknown(problem.code, problem.detail)
	}
	if snapshot {
		value := postgresSchemaSnapshot{SchemaVersion: 1, Target: target, CapturedAt: time.Now().UTC(), Objects: objects}
		if err := writeNewPrivateJSONFile(*file, value); err != nil {
			return result.unknown("schema_snapshot_write_failed", "Use a new filename in a writable directory.")
		}
		result.Status, result.Code = "captured", "schema_snapshot_saved"
		result.Detail, result.SnapshotPath = "Saved the public schema baseline.", *file
		return result.render(0)
	}
	result.Changes = diffPostgresSchema(baseline.Objects, objects)
	if len(result.Changes) > 0 {
		result.Status, result.Code, result.Detail = "drift", "schema_drift_detected", "The live public schema differs from the baseline."
		return result.render(1)
	}
	result.Status, result.Code, result.Detail = "match", "schema_matches_baseline", "The live public schema matches the baseline."
	return result.render(0)
}

func readCheckedPostgresSchema(ctx context.Context, client *Client, app, ref string, target postgresSchemaTarget) ([]postgresschema.Object, *postgresSchemaProblem) {
	catalog, err := client.GetManagedPostgresSchema(ctx, target.DatabaseID)
	if err != nil {
		return nil, &postgresSchemaProblem{"schema_catalog_unavailable", "Confirm data:read access and that the database supports catalog inspection, then retry.", "retry_check"}
	}
	objects, err := postgresschema.ParseCatalog(target.DatabaseID, catalog)
	if err != nil {
		return nil, &postgresSchemaProblem{"schema_catalog_incomplete", "The public catalog is missing, incomplete, or exceeds the snapshot limit.", "inspect_catalog"}
	}
	currentTarget, err := resolvePostgresSchemaTarget(ctx, client, app, target.Scope, ref)
	if err != nil || currentTarget != target {
		return nil, &postgresSchemaProblem{"schema_target_changed", "The target could not be verified after reading the schema. Check the binding and retry.", "review_bindings"}
	}
	return objects, nil
}

func resolvePostgresSchemaTarget(ctx context.Context, client *Client, app, scope, ref string) (postgresSchemaTarget, error) {
	bound, err := resolveBoundPostgresTarget(ctx, client, app, scope, ref)
	if err != nil {
		return postgresSchemaTarget{}, err
	}
	target := postgresSchemaTarget{
		DatabaseID: bound.DatabaseID, AppID: bound.AppID, ProjectID: bound.ProjectID,
		Organization: bound.Organization, Scope: scope, Namespace: "public",
	}
	if scope == api.DefaultEnvScope {
		return target, nil
	}
	projects, err := client.ListProjects(ctx)
	if err != nil {
		return postgresSchemaTarget{}, err
	}
	for _, project := range projects {
		if project.ID != target.ProjectID || project.ID == "" || !api.ValidProjectSlug(project.Slug) {
			continue
		}
		environment, err := client.GetProjectEnvironment(ctx, project.Slug, scope)
		if err != nil {
			return postgresSchemaTarget{}, err
		}
		if environment.ID == "" || environment.ProjectID != project.ID || environment.Slug != scope {
			break
		}
		target.EnvironmentID = environment.ID
		return target, nil
	}
	return postgresSchemaTarget{}, errors.New("could not identify the named project environment")
}

func (r postgresSchemaResult) unknown(code, detail string) int {
	r.Status, r.Code, r.Detail = "unknown", code, detail
	return r.render(2)
}

func (r postgresSchemaResult) render(exit int) int {
	if jsonOutput {
		if err := writeJSON(r); err != nil {
			return printErr("Could not write schema result", err)
		}
		return exit
	}
	_, _ = fmt.Fprintf(osStdout, "PostgreSQL schema %s (%s)\n%s\n", r.Status, r.Code, r.Detail)
	if r.SnapshotPath != "" {
		_, _ = fmt.Fprintf(osStdout, "Baseline %q\n", r.SnapshotPath)
	}
	for _, change := range r.Changes {
		_, _ = fmt.Fprintf(osStdout, "  %s %s %q", change.Action, change.Kind, change.Relation)
		if change.Name != "" {
			_, _ = fmt.Fprintf(osStdout, " %q", change.Name)
		}
		if change.Before != "" {
			_, _ = fmt.Fprintf(osStdout, " before %q", change.Before)
		}
		if change.After != "" {
			_, _ = fmt.Fprintf(osStdout, " after %q", change.After)
		}
		_, _ = fmt.Fprintln(osStdout)
	}
	return exit
}
