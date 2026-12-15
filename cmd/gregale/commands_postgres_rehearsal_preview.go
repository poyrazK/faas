package main

import (
	"context"
	"flag"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

func cmdPostgresRehearsalPreviewSwitch(args []string) int {
	fs := newFlagSet("postgres rehearsal preview-switch", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to the linked app)")
	environment := fs.String("scope", "", "binding scope (defaults to the linked environment or default)")
	name := fs.String("name", "", "name for the restored database")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || !api.ValidPostgresAppRehearsalID(fs.Arg(0)) || !api.ValidManagedPostgresDatabaseName(*name) {
		return printErr("Invalid restore switch preview", api.ErrValidation("use gregale postgres rehearsal preview-switch RUN_ID --name NAME with a rehearsal UUID and valid database name"))
	}
	slug, err := resolveAppFlagOrContext(*app)
	if err != nil {
		return printErr("Could not select an app", err)
	}
	if !api.ValidAppSlug(slug) || api.IsPreviewAppSlug(slug) {
		return printErr("Invalid app", api.ErrValidation("--app must name a parent app by slug"))
	}
	scope, err := resolveEnvironmentFlagOrContext(*environment)
	if err != nil {
		return printErr("Could not select an environment", err)
	}
	scope = postgresdiagnosis.Scope(scope)
	if scope != api.DefaultEnvScope && !api.ValidProjectEnvironmentSlug(scope) {
		return printErr("Invalid scope", api.ErrValidation("select the default scope or a named project environment"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	receipt, err := readPostgresRehearsalReceipt(ctx, client, slug, fs.Arg(0), nil)
	if err != nil {
		return printErr("Could not read the rehearsal receipt", err)
	}
	if postgresdiagnosis.Scope(receipt.Scope) != scope {
		return printErr("Could not select the rehearsed environment", rehearsalPreviewEnvironmentChanged())
	}
	if !api.ValidPostgresAppRehearsalEnvironment(scope, receipt.ProjectID, receipt.EnvironmentID) ||
		!api.ValidDeploymentResponseCheckID(receipt.SourceDatabaseID) {
		return printErr("Invalid rehearsal receipt", api.ErrValidation("the receipt must identify its source database and environment"))
	}
	point, err := postgresdiagnosis.RehearsalRestorePoint(receipt)
	if err != nil {
		return printErr("Invalid rehearsal receipt", err)
	}
	review, err := postgresdiagnosis.ReadReleaseReview(ctx, client, slug, scope)
	if err != nil {
		return printErr("Could not verify the rehearsed environment", err)
	}
	if !api.ValidDeploymentResponseCheckID(review.AppID) || postgresdiagnosis.Scope(review.Scope) != scope ||
		review.ProjectID != receipt.ProjectID || review.EnvironmentID != receipt.EnvironmentID {
		return printErr("Could not verify the rehearsed environment", rehearsalPreviewEnvironmentChanged())
	}
	preview, err := client.PreviewDatabaseRestoreSwitch(ctx, slug, api.CreateDatabaseSwitchRequest{
		DatabaseID: receipt.SourceDatabaseID, Name: *name, PointInTime: point, Scope: scope, RehearsalRunID: receipt.ID,
	})
	if err != nil {
		return printErr("Could not preview the restore switch", err)
	}
	if !sameUUID(preview.AppID, review.AppID) {
		return printErr("Invalid restore switch preview", api.ErrValidation("the preview did not match the reviewed app identity"))
	}
	if jsonOutput {
		return jsonOut(writeJSON(savePostgresRestoreSwitchPreview(client, preview, review)))
	}
	applyCommand := ""
	if preview.PlanHash != "" {
		args := recoveryCLIArgs()
		if org := client.ProjectOrganization(); org != "" {
			args = append(args, "--org", org)
		}
		args = append(args, "postgres", "restore", receipt.SourceDatabaseID, "--name", *name, "--point-in-time", point,
			"--switch", slug, "--env", scope, "--rehearsal-run", receipt.ID, "--plan-hash", preview.PlanHash)
		applyCommand = devSetupShellCommand(args)
	}
	renderPostgresRestoreSwitchPreview(osStdout, preview, applyCommand)
	return 0
}

func rehearsalPreviewEnvironmentChanged() *api.APIError {
	return &api.APIError{Problem: *api.NewProblem(http.StatusConflict, "rehearsal_environment_changed",
		"Rehearsal environment changed", "Select the original rehearsed environment or plan a new rehearsal for the current environment.")}
}
