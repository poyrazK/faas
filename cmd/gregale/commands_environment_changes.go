// adr: 20261205155648 — changes held in a protected environment until an
// owner or admin decides them.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const environmentChangeUsage = "usage: gregale environment change <list|get|approve|reject> <project-slug> <environment-slug> [<change-id>]"

func cmdProjectsEnvironmentChanges(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, environmentChangeUsage, "projects environments")
		return 1
	}
	switch args[0] {
	case "list", "ls":
		return cmdEnvironmentChangeList(args[1:])
	case "get", "show":
		return cmdEnvironmentChangeGet(args[1:])
	case "approve":
		return cmdEnvironmentChangeDecide(args[1:], true)
	case "reject":
		return cmdEnvironmentChangeDecide(args[1:], false)
	default:
		return printUnknownSubcommand(os.Stderr, "projects environments change", nestedCliCommand("projects", "environments", "change"), args[0])
	}
}

func validEnvironmentChangeTarget(project, environment string) bool {
	return api.ValidProjectSlug(project) && api.ValidProjectEnvironmentSlug(environment)
}

func cmdEnvironmentChangeList(args []string) int {
	if len(args) != 2 || !validEnvironmentChangeTarget(args[0], args[1]) {
		PrintUsage(os.Stderr, "usage: gregale environment change list <project-slug> <environment-slug>", "projects environments")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListEnvironmentChanges(context.Background(), args[0], args[1], 0)
	if err != nil {
		return printErr("Could not list held changes", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Changes) == 0 {
		_, _ = fmt.Fprintf(osStdout, "No held changes in %s/%s.\n", args[0], args[1])
		return 0
	}
	tw := tabwriter.NewWriter(osStdout, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tKIND\tSTATE\tAPP\tREQUESTED BY\tCREATED")
	for _, c := range out.Changes {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", c.ID, c.Kind, c.State, orDash(c.App), c.RequestedBy, c.CreatedAt.Local().Format(time.DateTime))
	}
	_ = tw.Flush()
	return 0
}

func cmdEnvironmentChangeGet(args []string) int {
	if len(args) != 3 || !validEnvironmentChangeTarget(args[0], args[1]) || strings.TrimSpace(args[2]) == "" {
		PrintUsage(os.Stderr, "usage: gregale environment change get <project-slug> <environment-slug> <change-id>", "projects environments")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	c, err := client.GetEnvironmentChange(context.Background(), args[0], args[1], args[2])
	if err != nil {
		return printErr("Could not read the held change", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(c))
	}
	printEnvironmentChange(c)
	return 0
}

func printEnvironmentChange(c api.EnvironmentChange) {
	_, _ = fmt.Fprintf(osStdout, "%s\n  kind: %s\n  state: %s\n  environment: %s/%s\n", c.ID, c.Kind, c.State, c.Project, c.Environment)
	if c.App != "" {
		_, _ = fmt.Fprintf(osStdout, "  app: %s\n", c.App)
	}
	if c.Deployment != "" {
		_, _ = fmt.Fprintf(osStdout, "  release: %s\n", c.Deployment)
	}
	_, _ = fmt.Fprintf(osStdout, "  requested by: %s at %s\n  expires: %s\n", c.RequestedBy,
		c.CreatedAt.Local().Format(time.DateTime), c.ExpiresAt.Local().Format(time.DateTime))
	if c.DecidedBy != "" && c.DecidedAt != nil {
		_, _ = fmt.Fprintf(osStdout, "  decided by: %s at %s\n", c.DecidedBy, c.DecidedAt.Local().Format(time.DateTime))
	}
	if c.Comment != "" {
		_, _ = fmt.Fprintf(osStdout, "  comment: %s\n", c.Comment)
	}
	if c.URL != "" {
		_, _ = fmt.Fprintf(osStdout, "  review: %s\n", c.URL)
	}
}

// environmentChangeDecision is the --json output of approve and reject.
type environmentChangeDecision struct {
	Change api.EnvironmentChange `json:"change"`
	// Started is set when an approved deploy's release was started.
	Started    bool   `json:"started"`
	StartError string `json:"start_error,omitempty"`
}

func cmdEnvironmentChangeDecide(args []string, approve bool) int {
	verb := "reject"
	if approve {
		verb = "approve"
	}
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("environment-change-"+verb, flag.ContinueOnError)
	comment := fs.String("comment", "", "why you decided so; required to reject")
	noStart := fs.Bool("no-start", false, "approve without starting the held release; anyone who may deploy starts it later")
	usage := "usage: gregale environment change " + verb + " <project-slug> <environment-slug> <change-id> [--comment TEXT]"
	if approve {
		usage += " [--no-start]"
	}
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if len(positional) != 3 || !validEnvironmentChangeTarget(positional[0], positional[1]) || strings.TrimSpace(positional[2]) == "" {
		PrintUsage(os.Stderr, usage, "projects environments")
		return 1
	}
	if !approve && strings.TrimSpace(*comment) == "" {
		return printErr("Reason required", fmt.Errorf("say why you reject the change with --comment"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	decided, err := client.DecideEnvironmentChange(ctx, positional[0], positional[1], positional[2], approve, *comment)
	if err != nil {
		return printErr("Could not "+verb+" the change", err)
	}
	out := environmentChangeDecision{Change: decided.Change}
	var startErr error
	if approve && !*noStart && decided.Change.Kind == "deploy" && decided.Change.Deployment != "" {
		if _, startErr = client.PromoteDeploymentWithBindings(ctx, decided.Change.Deployment, api.BindingPromotionRequest{}); startErr == nil {
			out.Started = true
		} else {
			out.StartError = startErr.Error()
		}
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(out)); code != 0 || startErr == nil {
			return code
		}
		return 1
	}
	return renderEnvironmentChangeDecision(out, startErr)
}

func renderEnvironmentChangeDecision(out environmentChangeDecision, startErr error) int {
	c := out.Change
	if c.State == api.EnvironmentChangeRejected {
		PrintOK(osStdout, "Rejected change %s.", c.ID)
		return 0
	}
	PrintOK(osStdout, "Approved change %s.", c.ID)
	switch {
	case out.Started:
		PrintProgress(osStdout, "Started release %s; follow: gregale release wait %s --rollout", c.Deployment, c.Deployment)
	case startErr != nil:
		PrintFail(osStderr, "The release stays approved and staged, but could not start: %v", startErr)
		PrintProgress(osStderr, "start it later: gregale release traffic promote --release %s", c.Deployment)
		return 1
	case c.Deployment != "":
		PrintProgress(osStdout, "start it: gregale release traffic promote --release %s", c.Deployment)
	}
	return 0
}

// renderHeldChange tells the deployer their release is held in a protected
// environment until an owner or admin approves it, and how it is decided.
// It reports whether the release is held.
func renderHeldChange(dep api.DeploymentResponse) bool {
	held := dep.HeldChange
	if held == nil || held.State != api.EnvironmentChangePending {
		return false
	}
	PrintOK(osStdout, "Deployment %s is staged with no traffic: the %s environment is protected, so it waits for an owner or admin to approve it.", dep.ID, held.Environment)
	PrintProgress(osStdout, "change: %s (expires %s)", held.ID, held.ExpiresAt.Local().Format(time.DateTime))
	if held.URL != "" {
		PrintProgress(osStdout, "review: %s", held.URL)
	}
	PrintProgress(osStdout, "approve: gregale environment change approve %s %s %s", held.Project, held.Environment, held.ID)
	return true
}
