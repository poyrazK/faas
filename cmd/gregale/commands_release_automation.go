package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdReleaseAutomation(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale release automation <status|enable|disable|resume> [--app SLUG]", "release-automation")
		return 1
	}
	action := args[0]
	switch action {
	case "status", "enable", "disable", "resume":
	default:
		return unknownSubcommandChoices(os.Stderr, "release-automation", nestedCliCommand("release-automation"), action)
	}
	fs := newFlagSet("release automation "+action, flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to linked app)")
	var rollout string
	if action == "enable" {
		fs.StringVar(&rollout, "rollout", "", "rollout strategy (direct or balanced)")
	}
	if err := fs.Parse(args[1:]); err != nil || rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if rollout != "" && rollout != api.ReleaseAutomationDirect && rollout != api.ReleaseAutomationBalanced {
		return printErr("Invalid rollout", errors.New("choose direct or balanced"))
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
	policy, err := client.GetReleaseAutomation(ctx, slug)
	if err != nil {
		return printErr("Could not read release automation", err)
	}
	if action != "status" {
		if action == "enable" && policy.Mode == api.ReleaseAutomationPaused {
			return printErr("Automatic promotion is paused", errors.New("use gregale release automation resume after reviewing the rollback"))
		}
		if action == "resume" && policy.Mode == api.ReleaseAutomationDisabled {
			return printErr("Automatic promotion is disabled", errors.New("use gregale release automation enable to opt in"))
		}
		enabled := action != "disable"
		policy, err = client.SetReleaseAutomation(ctx, slug, api.SetReleaseAutomationRequest{
			Enabled: &enabled, ExpectedGeneration: &policy.Generation, Rollout: rollout,
		})
		if err != nil {
			return printErr("Could not change release automation", err)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(policy))
	}
	_, _ = fmt.Fprintf(osStdout, "%s automatic promotion · %s\n", slug, releaseAutomationText(policy))
	return 0
}

func releaseAutomationText(policy api.ReleaseAutomation) string {
	var parts []string
	if policy.Mode != "" {
		parts = append(parts, policy.Mode)
	}
	if policy.Phase != "" && policy.Phase != policy.Mode {
		parts = append(parts, strings.ReplaceAll(policy.Phase, "_", " "))
	}
	if policy.Rollout != "" {
		parts = append(parts, policy.Rollout)
	}
	if policy.CanaryTotalSteps > 0 {
		parts = append(parts, fmt.Sprintf("canary step %d/%d", policy.CanaryStep, policy.CanaryTotalSteps))
	}
	if policy.Message != "" {
		parts = append(parts, policy.Message)
	}
	return strings.Join(parts, " · ")
}
