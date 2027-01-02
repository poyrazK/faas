// adr: 20261229103500
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// teamServePoll is how often `agent team serve` looks for a task in the team's
// open missions.
const teamServePoll = 10 * time.Second

const teamRoleList = "role list"

var agentTeamRoleVerbs = []string{"invite", "join", "revoke"}

// cmdAgentTeamRoles shows and changes who fills a team's outside roles.
func cmdAgentTeamRoles(verb string, args []string) int {
	fs := newFlagSet("agent team "+verb, flag.ContinueOnError)
	app := fs.String("app", "", "app whose gregale.yaml declares the team")
	var role, key string
	if verb != teamRoleList {
		fs.StringVar(&role, "role", "", "role that the team names with outside")
	}
	if verb == "invite" {
		fs.StringVar(&key, "key", "", "ID of the API or agent key")
	}
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || *app == "" || verb != teamRoleList && role == "" || verb == "invite" && key == "" {
		PrintUsage(os.Stderr, agentTeamUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, team := context.Background(), fs.Arg(0)
	switch verb {
	case teamRoleList:
		out, err := client.ListAgentTeamRoles(ctx, *app, team)
		if err != nil {
			return printErr("Could not list the team's roles", err)
		}
		return printTeamRoles(out)
	case "revoke":
		if err := client.OpenAgentTeamRole(ctx, *app, team, role); err != nil {
			return printErr("Could not take back the invitation", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(map[string]any{"revoked": role}))
		}
		_, _ = fmt.Fprintf(osStdout, "The role %s is open. The team cannot start until it is filled.\n", terminalSafe(role))
		return 0
	}
	out, err := client.FillAgentTeamRole(ctx, *app, team, role, api.FillAgentTeamRoleRequest{KeyID: key, Self: verb == "join"})
	if err != nil {
		return printErr("Could not fill the role", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	as := ""
	if verb == "join" {
		as = " --as " + role
	}
	_, _ = fmt.Fprintf(osStdout, "%s fills the role %s in every later mission of the team.\n", terminalSafe(out.Name), terminalSafe(role))
	_, _ = fmt.Fprintf(osStdout, "Where the agent runs: gregale agent team serve %s --app %s%s -- <command>\n", team, *app, as)
	return 0
}

func printTeamRoles(out api.AgentTeamRoleList) int {
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "The team has no outside roles.")
		return 0
	}
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ROLE\tFILLED BY\tKIND\tSTATUS")
	for _, r := range out.Items {
		status := "ready"
		switch {
		case r.Kind == "":
			status = "open"
		case r.Undeclared:
			status = "not in the released team"
		case !r.Usable:
			status = "the key or login no longer works"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", terminalSafe(r.Role), terminalSafe(dashIfEmpty(r.Name)), dashIfEmpty(r.Kind), status)
	}
	_ = tw.Flush()
	return 0
}

// cmdAgentTeamServe runs a command for each task the caller gets in the team's
// missions, until it is stopped.
func cmdAgentTeamServe(args []string) int {
	split := slices.Index(args, "--")
	if split < 0 || split == len(args)-1 {
		PrintUsage(os.Stderr, agentTeamUsage, "agents")
		return 1
	}
	fs := newFlagSet("agent team serve", flag.ContinueOnError)
	app := fs.String("app", "", "app whose gregale.yaml declares the team")
	f := missionTaskFlags{}
	fs.StringVar(&f.as, "as", "", "role you joined with your own login")
	fs.DurationVar(&f.lease, "lease", api.AgentMissionTaskDefaultLease*time.Second, "how long a claim lasts without a renewal")
	if err := parseInterspersed(fs, args[:split]); err != nil {
		return 1
	}
	if fs.NArg() != 1 || *app == "" || f.lease < api.AgentMissionTaskMinLease*time.Second || f.lease > api.AgentMissionTaskMaxLease*time.Second {
		PrintUsage(os.Stderr, agentTeamUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), testTerminationSignals()...)
	defer stop()
	if err := joinedAs(ctx, client, *app, fs.Arg(0), f.as); err != nil {
		return printErr("Could not wait for the team's tasks", err)
	}
	return serveTeam(ctx, client, teamWorker{app: *app, team: fs.Arg(0), flags: f, command: args[split+1:], poll: teamServePoll})
}

// joinedAs checks the role before the wait, in which a wrong name would only
// look like a team without work.
func joinedAs(ctx context.Context, client *api.Client, app, team, role string) error {
	if role == "" {
		return nil
	}
	out, err := client.ListAgentTeamRoles(ctx, app, team)
	if err != nil {
		return err
	}
	for _, r := range out.Items {
		if r.Role == role && r.Kind == "profile" {
			return nil
		}
	}
	return fmt.Errorf("nobody joined the role %q; run: gregale agent team join %s --app %s --role %s", role, team, app, role)
}

type teamWorker struct {
	app, team string
	flags     missionTaskFlags
	command   []string
	poll      time.Duration
}

func serveTeam(ctx context.Context, client *api.Client, w teamWorker) int {
	_, _ = fmt.Fprintf(osStderr, "Waiting for tasks of team %s. Stop with Ctrl-C.\n", terminalSafe(w.team))
	for {
		mission, hold, err := w.next(ctx, client)
		switch {
		case ctx.Err() != nil:
			return 0 // stopped while it waited: no task was held
		case err != nil && !teamServeRetries(err):
			return printErr("Could not look for a task", err)
		case err != nil:
			_, _ = fmt.Fprintf(osStderr, "Could not look for a task, trying again: %s\n", terminalSafe(err.Error()))
		case hold != nil:
			if code, started := runMissionTask(ctx, client, mission, hold, w.flags, w.command); !started || ctx.Err() != nil {
				return code
			}
			continue // look at once for the next one
		}
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(w.poll):
		}
	}
}

// next claims a task in the oldest of the team's open missions that has one.
func (w teamWorker) next(ctx context.Context, client *api.Client) (string, *api.AgentMissionTaskHold, error) {
	var missions []string
	for before := ""; ; {
		page, err := client.ListAgentMissions(ctx, "open", before)
		if err != nil {
			return "", nil, err
		}
		for _, m := range page.Items {
			if m.Team != nil && m.Team.App == w.app && m.Team.Name == w.team {
				missions = append(missions, m.ID)
			}
		}
		if before = page.NextBefore; before == "" {
			break
		}
	}
	slices.Reverse(missions) // the list is newest first
	for _, id := range missions {
		hold, err := claimMissionTask(ctx, client, id, 0, w.flags)
		// A mission can end or reach a limit meanwhile, and one that started
		// before the invitation doesn't know this agent. Others may have work.
		if missionProblemIs(err, api.CodeAgentMissionClosed, api.CodeAgentMissionBudgetReached, api.CodeAgentMissionLimit, api.CodeNotFound, api.CodeValidation) {
			continue
		}
		if err != nil || hold != nil {
			return id, hold, err
		}
	}
	return "", nil, nil
}

// teamServeRetries reports whether waiting may help: the network, a rate
// limit or the server failed, not the request.
func teamServeRetries(err error) bool {
	var p *api.APIError
	if !errors.As(err, &p) {
		var local *os.PathError // the claim's token could not be kept
		return !errors.As(err, &local)
	}
	return p.Problem.Status == http.StatusTooManyRequests || p.Problem.Status >= http.StatusInternalServerError
}
