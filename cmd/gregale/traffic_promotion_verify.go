package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func promoteAndVerifyProduction(ctx context.Context, client *Client, app string, candidate api.DeploymentResponse, predecessor string) int {
	if candidate.Scope != "" && candidate.Scope != api.DefaultEnvScope {
		return printErr("Production verification unavailable", errors.New("select a default production deployment"))
	}
	if candidate.TrafficPercent == 100 {
		return printErr("Production verification unavailable", errors.New("resume an accepted promotion with release traffic verify --attempt"))
	}
	attempt, err := api.NewDeploymentPromotionAttemptID()
	if err != nil {
		return printErr("Could not create promotion attempt", err)
	}
	_, _ = fmt.Fprintf(os.Stderr, "Promotion attempt %s\nResume with: gregale release traffic verify --app %s --attempt %s\n", attempt, app, attempt)
	ctx = api.ContextWithDeploymentPromotionAttempt(ctx, attempt)
	_, writeErr := client.PatchDeploymentTrafficIfServing(ctx, candidate.ID, 100, predecessor)
	receipt, err := client.GetDeploymentPromotionReceipt(ctx, app, attempt)
	if err != nil {
		if writeErr != nil {
			return printErr("Traffic promotion could not be confirmed", writeErr)
		}
		return printErr("Could not read the promotion receipt", err)
	}
	expectedHash, err := api.DeploymentPromotionRequestHash(candidate.ID, api.UpdateDeploymentTrafficRequest{
		TrafficPercent: 100, ExpectedServingDeploymentID: &predecessor,
	})
	if err != nil || receipt.AttemptID != attempt || receipt.DeploymentID != candidate.ID || receipt.AppID != candidate.AppID ||
		receipt.RequestHash != expectedHash || receipt.Scope != api.DefaultEnvScope || receipt.AcceptedAt.IsZero() {
		return printErr("Could not verify promotion receipt", errors.New("the receipt identifies a different request"))
	}
	return verifyProductionServing(ctx, client, app, receipt, false)
}

func cmdTrafficVerify(args []string) int {
	fs := newFlagSet("traffic verify", flag.ContinueOnError)
	app := fs.String("app", "", "Gregale app slug")
	attempt := fs.String("attempt", "", "guarded promotion attempt ID")
	predecessor := fs.Bool("predecessor", false, "verify the predecessor after guarded rollback")
	if err := fs.Parse(args); err != nil || rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if !validCLISlug(*app) || !api.ValidDeploymentAttemptID(*attempt) {
		return printErr("Invalid promotion verification", errors.New("pass --app and the original --attempt ID"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	receipt, err := client.GetDeploymentPromotionReceipt(ctx, *app, *attempt)
	if err != nil {
		return printErr("Could not read the promotion receipt", err)
	}
	if receipt.AttemptID != *attempt || receipt.Scope != api.DefaultEnvScope || receipt.AcceptedAt.IsZero() || !api.ValidDeploymentResponseCheckID(receipt.DeploymentID) {
		return printErr("Could not verify promotion receipt", errors.New("the receipt identifies a different request"))
	}
	return verifyProductionServing(ctx, client, *app, receipt, *predecessor)
}

func verifyProductionServing(ctx context.Context, client *Client, app string, receipt api.DeploymentPromotionReceipt, predecessor bool) int {
	return verifyProductionServingRequest(ctx, client, app, receipt, api.PromotionServingVerificationRequest{Predecessor: predecessor}, "")
}

func verifyProductionServingRequest(ctx context.Context, client *Client, app string, receipt api.DeploymentPromotionReceipt,
	request api.PromotionServingVerificationRequest, repairPath string) int {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	observation, err := client.VerifyDeploymentPromotion(ctx, app, receipt.AttemptID, request)
	if err != nil {
		return printErr("Production verification pending", err)
	}
	expected := receipt.DeploymentID
	if request.Predecessor {
		expected = receipt.ExpectedServingDeploymentID
	}
	if observation.ExpectedDeploymentID != expected || observation.Status == api.PromotionServingVerified &&
		(!observation.VerifiesExpectedDeployment() || repairPath != "" && observation.ProductionVerificationPath() != repairPath) {
		return printErr("Invalid production evidence", errors.New("the response did not verify the selected deployment"))
	}
	rollback := ""
	diagnose := ""
	if !request.Predecessor && observation.Status == api.PromotionServingFailed && observation.MatchesExpectedDeployment(observation.ObservedDeploymentID) && api.ValidDeploymentResponseCheckID(receipt.ExpectedServingDeploymentID) {
		rollback = fmt.Sprintf("gregale release rollback --app %s --from-promotion %s", app, receipt.AttemptID)
		if request.Repair != nil && request.Repair.FromComparison != "" {
			rollback = fmt.Sprintf("gregale release rollback --app %s --from-comparison %s", app, request.Repair.FromComparison)
		}
	}
	if !request.Predecessor && request.Repair == nil && observation.Status == api.PromotionServingFailed && observation.MatchesExpectedDeployment(observation.ObservedDeploymentID) &&
		api.ValidPromotionServingRequestID(observation.RequestID) {
		diagnose = fmt.Sprintf("gregale release diagnose --app %s --from-promotion %s", app, receipt.AttemptID)
	}
	if jsonOutput {
		out := map[string]any{"promotion": receipt, "serving_verification": observation, "rollback_command": rollback}
		if diagnose != "" {
			out["diagnose_command"] = diagnose
		}
		if code := jsonOut(writeJSON(out)); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "Production verification %s for %s\n", observation.Status, expected)
		if observation.Status == api.PromotionServingPending && request.Repair != nil && request.Repair.FromIncident != "" {
			_, _ = fmt.Fprintln(osStdout, configuredPreviewRepairCommand("gregale alert incident get "+request.Repair.FromIncident))
		}
		if observation.Status == api.PromotionServingPending && request.Repair == nil && !request.Predecessor {
			_, _ = fmt.Fprintln(osStdout, configuredPreviewRepairCommand("gregale release timeline "+expected))
		}
		if observation.URL != "" {
			_, _ = fmt.Fprintf(osStdout, "%s returned HTTP %d", observation.URL, observation.HTTPStatus)
			if observation.ObservedDeploymentID != "" {
				_, _ = fmt.Fprintf(osStdout, " from %s", observation.ObservedDeploymentID)
			}
			_, _ = fmt.Fprintln(osStdout)
		}
		if diagnose != "" {
			_, _ = fmt.Fprintf(osStdout, "Diagnose request %s\n  %s\n", observation.RequestID, diagnose)
		}
		if rollback != "" {
			_, _ = fmt.Fprintf(osStdout, "Review rollback before applying:\n  %s\n", rollback)
		}
	}
	if observation.Status != api.PromotionServingVerified {
		return 1
	}
	return 0
}
