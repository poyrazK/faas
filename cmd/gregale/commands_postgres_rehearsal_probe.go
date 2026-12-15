package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

type postgresRehearsalProbeEvidence struct {
	Source        string    `json:"source"`
	App           string    `json:"app"`
	AppID         string    `json:"app_id"`
	DeploymentID  string    `json:"deployment_id"`
	Scope         string    `json:"scope"`
	ProjectID     string    `json:"project_id,omitempty"`
	EnvironmentID string    `json:"environment_id,omitempty"`
	Path          string    `json:"path"`
	CheckedAt     time.Time `json:"checked_at"`
	HTTPStatus    int       `json:"http_status"`
	BodyTruncated bool      `json:"body_truncated"`
	api.DeploymentResponseSHA256Evidence
}

func cmdPostgresRehearsalVerifyProbe(args []string) int {
	fs := newFlagSet("postgres rehearsal verify-probe", flag.ContinueOnError)
	file := fs.String("plan", "", "reviewed rehearsal plan JSON file")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *file == "" {
		return printErr("Invalid probe check", api.ErrValidation("use gregale postgres rehearsal verify-probe --plan FILE"))
	}
	plan, err := readPostgresAppRehearsalPlan(*file)
	if err != nil {
		return printErr("Could not read the reviewed plan", err)
	}
	request := api.DeploymentResponseCheckRequest{
		AppID: plan.AppID, Scope: scopeOrDefault(plan.Scope), ProjectID: plan.ProjectID,
		EnvironmentID: plan.EnvironmentID, Path: plan.ProbePath,
	}
	if request.Validate() != nil || !api.ValidDeploymentResponseCheckID(plan.ServingDeploymentID) ||
		!api.ValidRestoreIdentityDigest(plan.ConfigurationHash) ||
		!api.ValidPostgresAppRehearsalProbe(plan.ProbePath, plan.ExpectedBodySHA256) {
		return printErr("Invalid reviewed probe", api.ErrValidation("regenerate the ready rehearsal plan with a pinned release and valid HTTP check"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := checkPostgresRehearsalProbeRelease(ctx, client, plan); err != nil {
		return printErr("Could not verify the reviewed release", err)
	}
	response, err := deploymentResponseCheck(ctx, client, plan.App, plan.ServingDeploymentID, request)
	if err != nil {
		var problem *api.APIError
		if errors.As(err, &problem) && problem.Problem.Code == "deployment_check_target_changed" {
			err = postgresRehearsalProbeReleaseChanged()
		}
		return printErr("Could not check the live rehearsal probe", err)
	}
	if err := checkPostgresRehearsalProbeRelease(ctx, client, plan); err != nil {
		return printErr("Could not verify the reviewed release after the probe", err)
	}

	evidence := postgresRehearsalProbeEvidence{
		Source: "live_deployment", App: plan.App, AppID: response.AppID, DeploymentID: response.DeploymentID,
		Scope: response.Scope, ProjectID: response.ProjectID, EnvironmentID: response.EnvironmentID,
		Path: plan.ProbePath, CheckedAt: time.Now().UTC(), HTTPStatus: response.HTTPStatus, BodyTruncated: response.BodyTruncated,
		DeploymentResponseSHA256Evidence: api.EvaluateDeploymentResponseSHA256(response, plan.ExpectedBodySHA256),
	}
	if jsonOutput {
		if exit := jsonOut(writeJSON(evidence)); exit != 0 {
			return exit
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "Live probe for %s (%s) · %s (%d)\n", evidence.App, evidence.Scope, evidence.Code, evidence.HTTPStatus)
		_, _ = fmt.Fprintf(osStdout, "  Deployment %s, GET %s\n", evidence.DeploymentID, evidence.Path)
		_, _ = fmt.Fprintln(osStdout, "  The isolated rehearsal checks the selected restore point.")
	}
	if !evidence.Verified {
		return postgresRehearsalFailedExit
	}
	return 0
}

func checkPostgresRehearsalProbeRelease(ctx context.Context, client *api.Client, plan postgresdiagnosis.AppRehearsalPlan) error {
	ctx, cancel := context.WithTimeout(ctx, deploymentResponseSetupTimeout)
	defer cancel()
	review, err := postgresdiagnosis.ReadReleaseReview(ctx, client, plan.App, scopeOrDefault(plan.Scope))
	if err != nil {
		return err
	}
	if !sameUUID(review.AppID, plan.AppID) || scopeOrDefault(review.Scope) != scopeOrDefault(plan.Scope) ||
		review.ProjectID != plan.ProjectID || review.EnvironmentID != plan.EnvironmentID || review.ConfigurationHash != plan.ConfigurationHash ||
		len(review.ServingDeploymentIDs) != 1 || !sameUUID(review.ServingDeploymentIDs[0], plan.ServingDeploymentID) {
		return postgresRehearsalProbeReleaseChanged()
	}
	return nil
}

func postgresRehearsalProbeReleaseChanged() *api.APIError {
	return &api.APIError{Problem: *api.NewProblem(http.StatusConflict, "deployment_changed", "Reviewed deployment changed", "Review a new rehearsal plan for the current serving deployment and environment.")}
}
