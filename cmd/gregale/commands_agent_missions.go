package main

// `gregale agent mission` (dispatched as `agents missions`;
// ADR-20261218143724 slice 1b): list, read and cancel the account's hosted
// agent missions.
import (
	"context"
	"flag"
	"fmt"
	"os"
	"slices"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const agentMissionsUsage = "usage: gregale agent mission list [--state STATE] [--before ID] | get <mission-id> | events <mission-id> [--after SEQ] | read <mission-id> [--topic TOPIC] [--after SEQ] | cancel <mission-id> | budget <mission-id> --set USD | start | finish | participants | join | invite | worker | revoke | watch | feed | task [--json]"

func cmdAgentMissions(args []string) int {
	if len(args) > 0 && slices.Contains(missionVerbs, args[0]) {
		return cmdAgentMissionTasks(args)
	}
	if len(args) == 0 || !slices.Contains([]string{"list", "get", "events", "read", "cancel", "budget"}, args[0]) {
		PrintUsage(os.Stderr, agentMissionsUsage, "agents")
		return 1
	}
	fs := newFlagSet("agent mission "+args[0], flag.ContinueOnError)
	state := fs.String("state", "", "only missions in this state")
	before := fs.String("before", "", "continue after this mission ID")
	after := fs.Int64("after", 0, "continue after this event seq")
	set := fs.String("set", "", "new budget in US dollars")
	topic := fs.String("topic", "", "only posts on this topic")
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	wantArgs := 1
	if args[0] == "list" {
		wantArgs = 0
	}
	if fs.NArg() != wantArgs || (*state != "" && !slices.Contains(api.AgentMissionStates, *state)) ||
		(args[0] != "list" && (flagWasSet(fs, "state") || flagWasSet(fs, "before"))) || (args[0] != "events" && args[0] != "read" && flagWasSet(fs, "after")) || (args[0] != "read" && flagWasSet(fs, "topic")) ||
		(args[0] == "budget") != flagWasSet(fs, "set") {
		PrintUsage(os.Stderr, agentMissionsUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	switch args[0] {
	case "list":
		out, err := client.ListAgentMissions(ctx, *state, *before)
		if err != nil {
			return printErr("Could not list missions", err)
		}
		return printAgentMissions(out)
	case "budget":
		cents, err := parseUSDCents(*set)
		if err != nil || cents < 1 || cents > api.AgentMissionMaxBudgetCents {
			_, _ = fmt.Fprintf(os.Stderr, "--set must be a dollar amount from 0.01 to %.2f\n", float64(api.AgentMissionMaxBudgetCents)/100)
			return 1
		}
		m, err := client.RaiseAgentMissionBudget(ctx, fs.Arg(0), cents)
		if err != nil {
			return printErr("Could not raise the mission's budget", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(m))
		}
		printAgentMission(m)
		return 0
	case "read":
		out, err := client.ListAgentMissionPosts(ctx, fs.Arg(0), *topic, *after)
		if err != nil {
			return printErr("Could not read the mission's posts", err)
		}
		return printAgentMissionPosts(out)
	case "events":
		out, err := client.ListAgentMissionEvents(ctx, fs.Arg(0), *after)
		if err != nil {
			return printErr("Could not read the mission's timeline", err)
		}
		return printAgentMissionEvents(out)
	}
	call, verb := client.GetAgentMission, "read"
	if args[0] == "cancel" {
		call, verb = client.CancelAgentMission, "cancel"
	}
	m, err := call(ctx, fs.Arg(0))
	if err != nil {
		return printErr("Could not "+verb+" the mission", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(m))
	}
	printAgentMission(m)
	return 0
}

func printAgentMissions(out api.AgentMissionList) int {
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No missions.")
		return 0
	}
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tSTATE\tROOT APP\tTHREADS\tHANDOFFS\tJOBS\tCREATED\tTITLE")
	for _, m := range out.Items {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%d\t%s\t%s\n", m.ID, m.State, terminalSafe(m.RootApp), m.LiveThreads, m.Handoffs, m.Jobs,
			m.CreatedAt.UTC().Format(time.RFC3339), terminalSafe(terminalSafeLine(m.Title, api.AgentMissionTitleMaxBytes)))
	}
	_ = tw.Flush()
	if out.NextBefore != "" {
		_, _ = fmt.Fprintf(osStdout, "More: gregale agent mission list --before %s\n", out.NextBefore)
	}
	return 0
}

func printAgentMission(m api.AgentMission) {
	l := m.Limits
	_, _ = fmt.Fprintf(osStdout, "Mission %s  %s\n  %s\n", m.ID, m.State, terminalSafe(terminalSafeLine(m.Title, api.AgentMissionTitleMaxBytes)))
	if m.StartedBy != "" {
		_, _ = fmt.Fprintf(osStdout, "  Started by %s\n", terminalSafe(m.StartedBy))
	} else {
		_, _ = fmt.Fprintf(osStdout, "  Root: %s thread %s\n", terminalSafe(m.RootApp), terminalSafe(m.RootThread))
	}
	printMissionTeam(m)
	_, _ = fmt.Fprintf(osStdout, "  Live threads %d/%d  handoffs %d/%d  jobs %d/%d  max depth %d\n",
		m.LiveThreads, l.MaxThreads, m.Handoffs, l.MaxHandoffs, m.Jobs, l.MaxJobs, l.MaxDepth)
	_, _ = fmt.Fprintf(osStdout, "  Budget %s  spent %s", centsUSD(m.BudgetCents), centsUSD(m.SpentMillicents/api.MillicentsPerCent))
	if m.ReportedMillicents > 0 || m.UnreportedClaims > 0 {
		_, _ = fmt.Fprintf(osStdout, " (%s reported by agents, not billed; %d claims reported no cost)", centsUSD(m.ReportedMillicents/api.MillicentsPerCent), m.UnreportedClaims)
	}
	if m.BudgetReached {
		_, _ = fmt.Fprint(osStdout, "  REACHED: new work waits; raise it with gregale agent mission budget "+m.ID+" --set USD")
	}
	_, _ = fmt.Fprintf(osStdout, "\n  Model calls count when tagged %s (X-Gregale-AI-Tags)\n", m.AITag)
	if m.Cost != nil {
		_, _ = fmt.Fprintf(osStdout, "  Cost now %s\n", centsUSD(m.Cost.TotalMillicents/api.MillicentsPerCent))
		for _, c := range m.Cost.Items {
			app := c.App
			if app == "" {
				app = "(tagged calls)"
			}
			_, _ = fmt.Fprintf(osStdout, "    %-24s %-12s %s\n", terminalSafe(app), c.Source, centsUSD(c.Millicents/api.MillicentsPerCent))
		}
	}
	if m.PageURL != "" {
		_, _ = fmt.Fprintf(osStdout, "  Page %s\n", terminalSafe(m.PageURL))
	}
	_, _ = fmt.Fprintf(osStdout, "  Created %s  deadline %s", m.CreatedAt.UTC().Format(time.RFC3339), m.DeadlineAt.UTC().Format(time.RFC3339))
	if !m.FinishedAt.IsZero() {
		_, _ = fmt.Fprintf(osStdout, "  ended %s", m.FinishedAt.UTC().Format(time.RFC3339))
	}
	_, _ = fmt.Fprintln(osStdout)
}

func printAgentMissionEvents(out api.AgentMissionEventList) int {
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "SEQ\tAT\tKIND\tAPP\tDEPTH\tPEER\tREASON\tREF")
	for _, e := range out.Events {
		_, _ = fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%d\t%s\t%s\t%s\n", e.Seq, e.At.UTC().Format(time.RFC3339), e.Kind, terminalSafe(e.App), e.Depth,
			terminalSafe(e.PeerApp), terminalSafe(e.Reason), terminalSafe(e.Ref))
	}
	_ = tw.Flush()
	if out.NextAfter != 0 {
		_, _ = fmt.Fprintf(osStdout, "More: gregale agent mission events <mission-id> --after %d\n", out.NextAfter)
	}
	return 0
}

func printAgentMissionPosts(out api.AgentMissionPostList) int {
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Posts) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No posts.")
		return 0
	}
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "SEQ\tAT\tTOPIC\tAPP\tBODY")
	for _, p := range out.Posts {
		_, _ = fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\n", p.Seq, p.At.UTC().Format(time.RFC3339), p.Topic, terminalSafe(p.App),
			terminalSafe(terminalSafeLine(string(p.Body), 120)))
	}
	_ = tw.Flush()
	if out.NextAfter != 0 {
		_, _ = fmt.Fprintf(osStdout, "More: gregale agent mission read <mission-id> --after %d\n", out.NextAfter)
	}
	return 0
}
