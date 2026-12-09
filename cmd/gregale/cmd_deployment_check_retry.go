package main

import (
	"context"
	"errors"
	"flag"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdDeploymentCheckRetry(args []string) int {
	fs := newFlagSet("release checks retry", flag.ContinueOnError)
	selector := fs.String("check", "", "required .github/workflows/FILE.yml:JOB to review")
	id := fs.String("retry", "", "review or receipt ID")
	apply := fs.Bool("apply", false, "apply the saved retry review")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	deployment := fs.Arg(0)
	_, _, selectorValid := api.ParseGitHubReleaseCheck(*selector)
	if fs.NArg() != 1 || !api.ValidDeploymentResponseCheckID(deployment) ||
		(*id == "" && (!selectorValid || *apply)) || (*id != "" && (*selector != "" || !api.ValidDeploymentResponseCheckID(*id))) {
		return printErr("Invalid deployment check retry", errors.New("supply the deployment ID and either --check WORKFLOW:JOB or --retry ID [--apply]"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
	defer cancel()
	var receipt api.DeploymentCheckRetry
	switch {
	case *apply:
		receipt, err = client.ApplyDeploymentCheckRetry(ctx, deployment, *id)
	case *id != "":
		receipt, err = client.GetDeploymentCheckRetry(ctx, deployment, *id)
	default:
		receipt, err = client.PlanDeploymentCheckRetry(ctx, deployment, *selector)
	}
	if err != nil {
		return printErr("Could not review or resume the deployment check retry", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	PrintProgress(osStdout, "Check retry %s · %s", receipt.ID, strings.ReplaceAll(receipt.Status, "_", " "))
	PrintProgress(osStdout, "%s · deployment %s · policy revision %d", receipt.Selector, receipt.DeploymentID, receipt.PolicyRevision)
	PrintProgress(osStdout, "Reviewed GitHub attempt %d · %s", receipt.Attempt, receipt.RunURL)
	if receipt.AttemptURL != "" {
		PrintProgress(osStdout, "Observed GitHub attempt %d · %s", receipt.ObservedAttempt, receipt.AttemptURL)
	}
	if receipt.Reason != "" {
		PrintProgress(osStdout, "GitHub retry blocked · %s", strings.ReplaceAll(receipt.Reason, "_", " "))
	}
	switch receipt.Status {
	case api.DeploymentCheckRetryPlanned:
		PrintProgress(osStdout, "GitHub also reruns jobs that depend on this one.")
		PrintProgress(osStdout, "gregale release checks retry %s --retry %s --apply", deployment, receipt.ID)
	case api.DeploymentCheckRetryAccepted, api.DeploymentCheckRetryUnknown:
		PrintProgress(osStdout, "gregale release checks retry %s --retry %s", deployment, receipt.ID)
	}
	return 0
}
