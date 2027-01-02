// adr: 20261229103500
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

const agentTeamUsage = "usage: gregale agent team list --app SLUG | run <team> --app SLUG [--input JSON|@FILE] [--title TEXT] [--budget USD] [--json] | role list <team> --app SLUG | invite <team> --app SLUG --role ROLE --key KEY-ID | join <team> --app SLUG --role ROLE | revoke <team> --app SLUG --role ROLE | serve <team> --app SLUG [--as ROLE] -- <command>"

// cmdAgentTeam lists and starts the teams an app has released.
func cmdAgentTeam(args []string) int {
	if len(args) > 0 && slices.Contains(agentTeamRoleVerbs, args[0]) {
		return cmdAgentTeamRoles(args[0], args[1:])
	}
	if len(args) > 1 && args[0] == "role" && args[1] == subList {
		return cmdAgentTeamRoles(teamRoleList, args[2:])
	}
	if len(args) > 0 && args[0] == "serve" {
		return cmdAgentTeamServe(args[1:])
	}
	if len(args) == 0 || args[0] != subList && args[0] != "run" {
		PrintUsage(os.Stderr, agentTeamUsage, "agents")
		return 1
	}
	verb := args[0]
	fs := newFlagSet("agent team "+verb, flag.ContinueOnError)
	app := fs.String("app", "", "app whose gregale.yaml declares the team")
	var input, title, budget string
	if verb == "run" {
		fs.StringVar(&input, "input", "", "JSON inputs, or @FILE")
		fs.StringVar(&title, "title", "", "what the mission is for")
		fs.StringVar(&budget, "budget", "", "spend at most this many US dollars")
	}
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	if want := map[string]int{subList: 0, "run": 1}[verb]; fs.NArg() != want || *app == "" {
		PrintUsage(os.Stderr, agentTeamUsage, "agents")
		return 1
	}
	if verb == subList {
		return agentTeamList(*app)
	}
	req, err := agentTeamRequest(input, title, budget)
	if err != nil {
		return printErr("Could not read the team's options", err)
	}
	return agentTeamRun(*app, fs.Arg(0), req)
}

func agentTeamRequest(input, title, budget string) (api.StartAgentTeamRequest, error) {
	req := api.StartAgentTeamRequest{Title: title}
	inputs, err := agentDevInputs(input)
	if err != nil {
		return req, err
	}
	if input != "" {
		req.Inputs = inputs
	}
	if budget != "" {
		if req.BudgetCents, err = parseUSDCents(budget); err != nil || req.BudgetCents < 1 {
			return req, fmt.Errorf("--budget %q is not a dollar amount of at least 0.01", budget)
		}
	}
	return req, nil
}

func agentTeamList(app string) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListAgentTeams(context.Background(), app)
	if err != nil {
		return printErr("Could not list the app's teams", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "The app's live release has no teams. Declare them under teams in gregale.yaml and deploy.")
		return 0
	}
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TEAM\tVERSION\tAGENTS\tTASKS\tTRIGGERS\tDELIVERS\tBUDGET")
	for _, t := range out.Items {
		names := make([]string, 0, len(t.Definition.Members))
		for _, m := range t.Definition.Members {
			name := m.Agent
			if m.Outside {
				name += " (outside)"
			}
			names = append(names, name)
		}
		_, _ = fmt.Fprintf(tw, "%s\tv%d\t%s\t%d\t%s\t%s\t%s\n", t.Name, t.Version, strings.Join(names, ", "), len(t.Definition.Tasks),
			listOrNone(teamTriggerKinds(t.Definition)), listOrNone(teamDeliveryTypes(t.Definition)), centsUSD(t.Definition.BudgetCents))
	}
	_ = tw.Flush()
	return 0
}

// teamTriggerKinds lists the kind of each of a team's triggers.
func teamTriggerKinds(def api.AgentTeamDefinition) []string {
	var out []string
	for _, t := range def.Triggers {
		out = append(out, t.Kind)
	}
	return out
}

// teamDeliveryTypes lists where a team sends its result.
func teamDeliveryTypes(def api.AgentTeamDefinition) []string {
	var out []string
	for _, d := range def.Deliver {
		out = append(out, d.Type)
	}
	return out
}

func listOrNone(kinds []string) string {
	if len(kinds) == 0 {
		return "none"
	}
	return strings.Join(kinds, ", ")
}

func agentTeamRun(app, team string, req api.StartAgentTeamRequest) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	m, err := client.StartAgentTeam(context.Background(), app, team, uuid.NewString(), req)
	if code := printMissionResult(m, err, "start the team"); code != 0 || jsonOutput {
		return code
	}
	_, _ = fmt.Fprintf(osStdout, "Follow it: gregale agent mission watch %s\n", m.ID)
	return 0
}

// printMissionTeam says which team started a mission, and its result.
func printMissionTeam(m api.AgentMission) {
	t := m.Team
	if t == nil {
		return
	}
	_, _ = fmt.Fprintf(osStdout, "  Team %s v%d of %s, result from #%d\n", terminalSafe(t.Name), t.Version, terminalSafe(t.App), t.ResultTask)
	if pr := t.PullRequest; pr != nil {
		_, _ = fmt.Fprintf(osStdout, "  Started by pull request %s#%d at %s\n", terminalSafe(pr.Repository), pr.Number, terminalSafe(pr.Commit))
	} else if t.Trigger != "" {
		_, _ = fmt.Fprintf(osStdout, "  Started by its %s trigger\n", terminalSafe(t.Trigger))
	}
	for _, part := range []struct {
		name string
		body json.RawMessage
	}{{"Inputs", t.Inputs}, {"Result", t.Result}} {
		if len(part.body) > 0 {
			_, _ = fmt.Fprintf(osStdout, "  %s: %s\n", part.name, terminalSafe(terminalSafeLine(string(part.body), 2000)))
		}
	}
	for _, d := range t.Deliveries {
		line := d.Type + ": " + d.State
		if d.URL != "" {
			line += " " + d.URL
		}
		if d.Outcome != nil {
			line += " (" + d.Outcome.Code + ") " + d.Outcome.Message
		}
		_, _ = fmt.Fprintf(osStdout, "  Delivery %s\n", terminalSafe(terminalSafeLine(strings.TrimSpace(line), 2000)))
	}
}

// printTeamTask says what a team set on a task.
func printTeamTask(t api.AgentMissionTask) {
	if t.AddedBy != 0 {
		_, _ = fmt.Fprintf(osStdout, "  Added by the plan of #%d\n", t.AddedBy)
	}
	for _, n := range t.NeedsPlans {
		_, _ = fmt.Fprintf(osStdout, "  Waits for every task #%d adds\n", n)
	}
	if t.Plan != nil {
		_, _ = fmt.Fprintf(osStdout, "  Can add up to %d tasks for %s\n", t.Plan.MaxTasks, terminalSafe(strings.Join(t.Plan.Agents, ", ")))
	}
	if t.Reviews != 0 {
		_, _ = fmt.Fprintf(osStdout, "  Checks #%d: sent it back %d of %d times\n", t.Reviews, min(t.Round, t.MaxRounds), t.MaxRounds)
		if t.State == "blocked" && t.Round > t.MaxRounds {
			_, _ = fmt.Fprintf(osStdout, "  Needs a decision: gregale agent mission task answer (send it back once more) or accept, with #%d\n", t.Number)
		}
	}
}
