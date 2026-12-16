// adr: 20261205155648 — changes held in a protected environment until an
// owner or admin decides them.
package main

import (
	"context"
	"encoding/json"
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
	flags, positional := splitArgsForFlags(args, "wait")
	fs := newFlagSet("environment-change-get", flag.ContinueOnError)
	wait := fs.Bool("wait", false, "wait until the change is decided or expires")
	timeout := fs.Duration("timeout", 0, "with --wait, stop waiting after this long (default: until the change expires)")
	if err := fs.Parse(flags); err != nil || len(positional) != 3 || !validEnvironmentChangeTarget(positional[0], positional[1]) || strings.TrimSpace(positional[2]) == "" {
		PrintUsage(os.Stderr, "usage: gregale environment change get <project-slug> <environment-slug> <change-id> [--wait [--timeout D]]", "projects environments")
		return 1
	}
	if *timeout != 0 && !*wait {
		return printErr("Invalid flags", fmt.Errorf("--timeout needs --wait"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	c, err := client.GetEnvironmentChange(ctx, positional[0], positional[1], positional[2])
	if err == nil && *wait {
		c, err = waitEnvironmentChange(ctx, client, c, *timeout, environmentChangePollInterval)
	}
	if err != nil {
		return printErr("Could not read the held change", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(c))
	}
	printEnvironmentChange(c)
	if *wait && c.State == api.EnvironmentChangePending {
		return 3
	}
	return 0
}

// environmentChangePollInterval is how often --wait reads a held change.
var environmentChangePollInterval = 5 * time.Second

// waitEnvironmentChange polls c until it is no longer pending, it expires,
// or timeout passes (0 waits until it expires). The pending change is
// returned when the wait times out.
func waitEnvironmentChange(ctx context.Context, client *Client, c api.EnvironmentChange, timeout, every time.Duration) (api.EnvironmentChange, error) {
	deadline := c.ExpiresAt
	if timeout > 0 && time.Now().Add(timeout).Before(deadline) {
		deadline = time.Now().Add(timeout)
	}
	if !jsonOutput && c.State == api.EnvironmentChangePending {
		PrintProgress(osStderr, "waiting for an owner or admin to decide change %s (until %s)", c.ID, deadline.Local().Format(time.DateTime))
	}
	for c.State == api.EnvironmentChangePending && time.Now().Before(deadline) {
		time.Sleep(min(every, time.Until(deadline)))
		next, err := client.GetEnvironmentChange(ctx, c.Project, c.Environment, c.ID)
		if err != nil {
			return c, err
		}
		c = next
	}
	return c, nil
}

func printEnvironmentChange(c api.EnvironmentChange) {
	_, _ = fmt.Fprintf(osStdout, "%s\n  kind: %s\n  state: %s\n  environment: %s/%s\n", c.ID, c.Kind, c.State, c.Project, c.Environment)
	if c.App != "" {
		_, _ = fmt.Fprintf(osStdout, "  app: %s\n", c.App)
	}
	if c.RollbackTo != "" {
		_, _ = fmt.Fprintf(osStdout, "  rollback to: %s\n", c.RollbackTo)
	}
	if heldRequestKind(c.Kind) {
		var req struct {
			Method string   `json:"method"`
			Path   string   `json:"path"`
			Keys   []string `json:"keys"`
		}
		if json.Unmarshal(c.Summary, &req) == nil && req.Method != "" {
			_, _ = fmt.Fprintf(osStdout, "  request: %s %s\n", req.Method, req.Path)
			if len(req.Keys) > 0 {
				_, _ = fmt.Fprintf(osStdout, "  names: %s\n", strings.Join(req.Keys, ", "))
			}
		}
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
	// Started is set when an approved deploy's release was started or an
	// approved rollback was run.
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
	if approve && !*noStart {
		if started, err := startApprovedChange(ctx, client, decided.Change); started || err != nil {
			out.Started, startErr = err == nil, err
			if err != nil {
				out.StartError = err.Error()
			}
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

// heldRequestKind reports whether kind is a held request, which applies
// when its requester repeats it (ADR-20261205155648 amendment 6).
func heldRequestKind(kind string) bool {
	return kind == "config" || kind == "scaling" || kind == "routing"
}

// startApprovedChange starts what an approved change unlocks: a held
// deploy's release through the ordinary promote, a held rollback through
// the ordinary rollback. started is false when there is nothing to start.
func startApprovedChange(ctx context.Context, client *api.Client, c api.EnvironmentChange) (started bool, err error) {
	switch {
	case c.Kind == "deploy" && c.Deployment != "":
		_, err = client.PromoteDeploymentWithBindings(ctx, c.Deployment, api.BindingPromotionRequest{})
		return true, err
	case c.Kind == "rollback" && c.RollbackTo != "" && c.App != "":
		_, err = client.RollbackTo(ctx, c.App, c.RollbackTo)
		return true, err
	}
	return false, nil
}

func renderEnvironmentChangeDecision(out environmentChangeDecision, startErr error) int {
	c := out.Change
	if c.State == api.EnvironmentChangeRejected {
		PrintOK(osStdout, "Rejected change %s.", c.ID)
		return 0
	}
	PrintOK(osStdout, "Approved change %s.", c.ID)
	if c.Kind == "rollback" {
		return renderApprovedRollback(out, startErr)
	}
	if heldRequestKind(c.Kind) {
		PrintProgress(osStdout, "It applies when %s repeats the same command (with --wait-for-approval it repeats on its own).", c.RequestedBy)
		return 0
	}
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

func renderApprovedRollback(out environmentChangeDecision, startErr error) int {
	c := out.Change
	retry := fmt.Sprintf("gregale rollback %s --to %s", c.App, c.RollbackTo)
	switch {
	case out.Started:
		PrintProgress(osStdout, "Rolling %s back to %s; follow: gregale status %s", c.App, c.RollbackTo, c.App)
	case startErr != nil:
		PrintFail(osStderr, "The rollback stays approved, but could not run: %v", startErr)
		PrintProgress(osStderr, "run it later, while the release it replaces still serves: %s", retry)
		return 1
	default:
		PrintProgress(osStdout, "run it while the release it replaces still serves: %s", retry)
	}
	return 0
}

// outputHeldRollback prints a rollback held in a protected environment and
// reports whether it was held.
func outputHeldRollback(dep api.DeploymentResponse) (int, bool) {
	held := dep.HeldChange
	if held == nil || held.Kind != "rollback" || held.State != api.EnvironmentChangePending {
		return 0, false
	}
	if jsonOutput {
		return jsonOut(writeJSON(dep)), true
	}
	PrintOK(osStdout, "Rollback of %s to %s waits for approval: the %s environment is protected, so an owner or admin approves it first. The current release keeps serving.", held.App, held.RollbackTo, held.Environment)
	PrintProgress(osStdout, "change: %s (expires %s)", held.ID, held.ExpiresAt.Local().Format(time.DateTime))
	if held.URL != "" {
		PrintProgress(osStdout, "review: %s", held.URL)
	}
	PrintProgress(osStdout, "approve: gregale environment change approve %s %s %s", held.Project, held.Environment, held.ID)
	PrintProgress(osStdout, "wait for the decision: gregale environment change get %s %s %s --wait", held.Project, held.Environment, held.ID)
	return 0, true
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
	PrintProgress(osStdout, "wait for the decision: gregale environment change get %s %s %s --wait", held.Project, held.Environment, held.ID)
	return true
}
