package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func waitProductionVerification(app, ref, attempt string, timeout time.Duration) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(signalCtx, timeout)
	defer cancel()
	id, err := resolveDeploymentReadArg(ctx, client, app, ref)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return printWaitTimeout(fmt.Sprintf("could not resolve deployment %s within %s", ref, timeout))
		}
		return printErr("Could not resolve deployment", err)
	}
	result, err := client.WaitForProductionVerification(ctx, api.ProductionVerificationTarget{
		DeploymentID: id, App: app, PromotionAttemptID: attempt,
	})
	if err != nil {
		return printErr("Could not wait for production verification", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(result)); code != 0 {
			return code
		}
	}
	if result.TimedOut {
		resume := "gregale release wait " + result.DeploymentID + " --for ProductionVerified"
		if result.PromotionAttemptID != "" {
			resume += " --attempt " + result.PromotionAttemptID
		}
		return printWaitTimeout(fmt.Sprintf("production verification is pending after %s. Resume with %s", timeout, resume))
	}
	if result.Status != api.PromotionServingVerified {
		if result.Status == api.PromotionServingFailed && result.ServingVerification != nil {
			return printErr("Production verification failed", fmt.Errorf("deployment %s returned HTTP %d", result.DeploymentID, result.ServingVerification.HTTPStatus))
		}
		return printErr("Production verification "+result.Status, fmt.Errorf("deployment %s", result.DeploymentID))
	}
	if !jsonOutput {
		PrintOK(osStdout, "Production verified for %s. HTTP %d from the exact release.", result.DeploymentID, result.ServingVerification.HTTPStatus)
	}
	return 0
}
