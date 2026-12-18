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

const agentMissionsUsage = "usage: gregale agent mission list [--state STATE] [--before ID] | get <mission-id> | events <mission-id> [--after SEQ] | cancel <mission-id> [--json]"

func cmdAgentMissions(args []string) int {
	if len(args) == 0 || !slices.Contains([]string{"list", "get", "events", "cancel"}, args[0]) {
		PrintUsage(os.Stderr, agentMissionsUsage, "agents")
		return 1
	}
	fs := newFlagSet("agent mission "+args[0], flag.ContinueOnError)
	state := fs.String("state", "", "only missions in this state")
	before := fs.String("before", "", "continue after this mission ID")
	after := fs.Int64("after", 0, "continue after this event seq")
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	wantArgs := 1
	if args[0] == "list" {
		wantArgs = 0
	}
	if fs.NArg() != wantArgs || (*state != "" && !slices.Contains(api.AgentMissionStates, *state)) ||
		(args[0] != "list" && (flagWasSet(fs, "state") || flagWasSet(fs, "before"))) || (args[0] != "events" && flagWasSet(fs, "after")) {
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
	_, _ = fmt.Fprintf(osStdout, "  Root: %s thread %s\n", terminalSafe(m.RootApp), terminalSafe(m.RootThread))
	_, _ = fmt.Fprintf(osStdout, "  Live threads %d/%d  handoffs %d/%d  jobs %d/%d  max depth %d\n",
		m.LiveThreads, l.MaxThreads, m.Handoffs, l.MaxHandoffs, m.Jobs, l.MaxJobs, l.MaxDepth)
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
