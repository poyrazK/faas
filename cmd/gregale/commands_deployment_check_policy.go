package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdDeploymentCheckPolicy(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale release checks <get|set|clear|retry> [flags]", "release-checks")
		return 1
	}
	action := args[0]
	switch action {
	case "retry":
		return cmdDeploymentCheckRetry(args[1:])
	case "get", "set", "clear":
	default:
		return unknownSubcommandChoices(os.Stderr, "release-checks", nestedCliCommand("release-checks"), action)
	}
	fs := newFlagSet("release checks "+action, flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to linked app)")
	checks := stringListFlag{}
	if action == "set" {
		fs.Var(&checks, "check", "required .github/workflows/FILE.yml:JOB (repeatable)")
	}
	var expected int64
	if action != "get" {
		fs.Int64Var(&expected, "expected-revision", -1, "current policy revision")
	}
	if err := fs.Parse(args[1:]); err != nil || rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if _, valid := api.NormalizeDeploymentPolicyChecks(checks); !valid || action == "set" && len(checks) == 0 {
		return printErr("Invalid deployment checks", errors.New("pass one to four distinct --check .github/workflows/FILE.yml:JOB values"))
	}
	if action != "get" && expected < 0 {
		return printErr("Select the current policy revision", errors.New("run gregale release checks get and pass its revision as --expected-revision"))
	}
	slug, err := resolveAppFlagOrContext(*app)
	if err != nil || slug == "" {
		return printErr("Select an app", errors.New("pass --app or link an app first"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	var policy api.DeploymentCheckPolicy
	if action == "get" {
		policy, err = client.GetDeploymentCheckPolicy(ctx, slug)
	} else {
		policy, err = client.SetDeploymentCheckPolicy(ctx, slug, api.SetDeploymentCheckPolicyRequest{
			ExpectedRevision: &expected, RequiredChecks: checks,
		})
	}
	if err != nil {
		return printErr("Deployment check policy request failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(policy))
	}
	_, _ = fmt.Fprintf(osStdout, "%s deployment checks · revision %d\n", slug, policy.Revision)
	if len(policy.RequiredChecks) == 0 {
		_, _ = fmt.Fprintln(osStdout, "  No app-level checks configured")
	}
	for _, check := range policy.RequiredChecks {
		_, _ = fmt.Fprintln(osStdout, "  "+check)
	}
	return 0
}
