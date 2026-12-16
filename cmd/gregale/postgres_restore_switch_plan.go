package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const postgresRestoreSwitchPlanVersion = 1

type postgresRestoreSwitchPlan struct {
	api.DatabaseRestoreSwitchPreview
	SavedPlan *postgresRestoreSwitchPlanContext `json:"saved_plan,omitempty"`
}

type postgresRestoreSwitchPlanContext struct {
	Version       int    `json:"version"`
	APIBaseSHA256 string `json:"api_base_sha256"`
	Organization  string `json:"organization"`
	ProjectID     string `json:"project_id,omitempty"`
	EnvironmentID string `json:"environment_id,omitempty"`
}

func savePostgresRestoreSwitchPreview(client *Client, preview api.DatabaseRestoreSwitchPreview, review api.AppReleaseReview) postgresRestoreSwitchPlan {
	plan := postgresRestoreSwitchPlan{DatabaseRestoreSwitchPreview: preview}
	if preview.PlanHash != "" {
		plan.SavedPlan = &postgresRestoreSwitchPlanContext{
			Version: postgresRestoreSwitchPlanVersion, APIBaseSHA256: postgresRestoreSwitchEndpointDigest(client.BaseURL()),
			Organization: client.ProjectOrganization(), ProjectID: review.ProjectID, EnvironmentID: review.EnvironmentID,
		}
	}
	return plan
}

func postgresRestoreSwitchEndpointDigest(base string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(base)))
}

func readPostgresRestoreSwitchPlan(path string) (postgresRestoreSwitchPlan, error) {
	const maxBytes = 128 * 1024
	var plan postgresRestoreSwitchPlan
	file, err := openCustomerFile(path)
	if err != nil {
		return plan, err
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return plan, err
	}
	if len(raw) > maxBytes || json.Unmarshal(raw, &plan) != nil || !plan.valid() {
		return postgresRestoreSwitchPlan{}, &api.APIError{Problem: *api.NewProblem(http.StatusBadRequest, "invalid_restore_switch_plan",
			"Invalid restore switch plan", "Save the JSON from a rehearsal preview-switch that returned a review hash.")}
	}
	return plan, nil
}

func (p postgresRestoreSwitchPlan) valid() bool {
	if p.SavedPlan == nil || p.SavedPlan.Version != postgresRestoreSwitchPlanVersion ||
		!api.ValidRestoreIdentityDigest(p.SavedPlan.APIBaseSHA256) ||
		p.Status != "ready" && p.Status != "unknown" ||
		!api.ValidAppSlug(p.App) || api.IsPreviewAppSlug(p.App) || p.Scope == "" ||
		!api.ValidDeploymentResponseCheckID(p.SourceDatabase.ID) || !api.ValidManagedPostgresDatabaseName(p.TargetName) ||
		!p.target().Valid(p.Scope) {
		return false
	}
	evidence := p.Rehearsal
	if evidence == nil || !api.ValidPostgresAppRehearsalID(evidence.RunID) || evidence.Status != "matched" {
		return false
	}
	expires, ok := api.ParseDatabaseRestoreSwitchPlanHash(p.PlanHash)
	point, err := time.Parse(time.RFC3339Nano, p.PointInTime)
	return ok && p.PlanExpiresAt != nil && p.PlanExpiresAt.Equal(expires) &&
		err == nil && !point.IsZero() && point.Equal(point.Truncate(time.Microsecond))
}

func (p postgresRestoreSwitchPlan) target() api.DatabaseRestoreSwitchTarget {
	return api.DatabaseRestoreSwitchTarget{
		AppID: p.AppID, DeploymentID: p.ServingDeploymentID,
		ProjectID: p.SavedPlan.ProjectID, EnvironmentID: p.SavedPlan.EnvironmentID,
	}
}

func cmdPostgresApplyRestoreSwitchPlan(path string, o postgresRestoreSwitch) int {
	plan, err := readPostgresRestoreSwitchPlan(path)
	if err != nil {
		return printErr("Could not read the reviewed restore switch", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if plan.SavedPlan.APIBaseSHA256 != postgresRestoreSwitchEndpointDigest(client.BaseURL()) ||
		plan.SavedPlan.Organization != client.ProjectOrganization() {
		return printErr("Could not apply the reviewed restore switch", &api.APIError{Problem: *api.NewProblem(http.StatusConflict,
			"restore_switch_plan_context_mismatch", "Restore switch plan context changed",
			"Select the original API endpoint and organization, then retry with the same reviewed plan.")})
	}
	refresh := recoveryCLIArgs()
	if plan.SavedPlan.Organization != "" {
		refresh = append(refresh, "--org", plan.SavedPlan.Organization)
	}
	refresh = append(refresh, "postgres", "rehearsal", "preview-switch", plan.Rehearsal.RunID, "--app", plan.App,
		"--env", plan.Scope, "--name", plan.TargetName, "--json")
	hint := "Generate a fresh preview for review with `" + devSetupShellCommand(refresh) + "`."
	if !plan.PlanExpiresAt.After(time.Now()) {
		return printErr("Could not apply the reviewed restore switch", &api.APIError{Problem: *api.NewProblem(http.StatusConflict,
			"restore_switch_plan_expired", "Restore switch plan expired", "The reviewed plan has passed its expiry time.").WithHint(hint)})
	}
	target := plan.target()
	o.app = plan.App
	return startPostgresRestoreSwitch(client, o, api.CreateDatabaseSwitchRequest{
		DatabaseID: plan.SourceDatabase.ID, Name: plan.TargetName, PointInTime: plan.PointInTime, Scope: plan.Scope,
		ExpectedPlanHash: plan.PlanHash, RehearsalRunID: plan.Rehearsal.RunID, ExpectedRehearsalTarget: &target,
	}, hint)
}
