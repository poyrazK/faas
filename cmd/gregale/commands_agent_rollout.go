// adr: 20261223120000
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/onebox-faas/faas/pkg/api"
)

const agentRolloutUsage = "usage: gregale agent rollout <get|promote|rollback> <name> [--json]"

// cmdAgentRollout shows or ends the gradual rollout of an agent's new version
// (ADR-20261223120000 §11).
func cmdAgentRollout(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, agentRolloutUsage, "agents")
		return 1
	}
	action := args[0]
	if action != "get" && action != api.AgentRolloutPromote && action != api.AgentRolloutRollback {
		return printUnknownSubcommand(os.Stderr, "agents rollout", nestedCliCommand("agents", "rollout"), action)
	}
	fs := newFlagSet("agents rollout "+action, flag.ContinueOnError)
	if err := parseInterspersed(fs, args[1:]); err != nil || fs.NArg() != 1 || fs.Arg(0) == "" {
		PrintUsage(os.Stderr, agentRolloutUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var out api.AgentRollout
	if action == "get" {
		out, err = client.GetAgentRollout(context.Background(), fs.Arg(0))
	} else {
		out, err = client.ChangeAgentRollout(context.Background(), fs.Arg(0), action)
	}
	if err != nil {
		return printErr("Could not "+action+" the rollout", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printAgentRollout(out)
	return 0
}

func printAgentRollout(r api.AgentRollout) {
	_, _ = fmt.Fprintln(osStdout, agentRolloutSummary(r))
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "VERSION\tFINISHED\tFAILED\tSPEND PER RUN")
	for _, side := range []api.AgentRolloutSide{r.New, r.Old} {
		var each int64
		if side.Finished > 0 {
			each = side.ModelSpendMillicents / int64(side.Finished)
		}
		_, _ = fmt.Fprintf(tw, "%d\t%d\t%d\t%s\n", side.Version, side.Finished, side.Failed, financialMoney(each))
	}
	_ = tw.Flush()
	printRolloutScores(r)
}

// printRolloutScores compares the grades of both versions, by criterion.
func printRolloutScores(r api.AgentRollout) {
	if len(r.New.Scores)+len(r.Old.Scores) == 0 {
		return
	}
	_, _ = fmt.Fprintln(osStdout)
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "VERSION\tSCORE\tAVERAGE\tGRADED RUNS")
	for _, side := range []api.AgentRolloutSide{r.New, r.Old} {
		for _, score := range side.Scores {
			_, _ = fmt.Fprintf(tw, "%d\t%s\t%.2f\t%d\n", side.Version, terminalSafe(score.Name), score.Average, score.Runs)
		}
	}
	_ = tw.Flush()
}

func agentRolloutSummary(r api.AgentRollout) string {
	name := terminalSafe(r.Agent)
	switch r.State {
	case api.AgentRolloutRunning:
		return fmt.Sprintf("Version %d of %s takes %d%% of runs until %d have finished; version %d takes the rest", r.New.Version, name, r.Settings.Share, r.Settings.Runs, r.Old.Version)
	case api.AgentRolloutCompleted:
		return fmt.Sprintf("Version %d of %s takes all runs", r.New.Version, name)
	case api.AgentRolloutReverted:
		why := "a person rolled it back"
		switch r.Reason {
		case api.AgentRolloutReasonFailures:
			why = "more of its runs failed"
		case api.AgentRolloutReasonSpend:
			why = fmt.Sprintf("its runs spent over %d%% more", r.Settings.MaxSpendIncrease)
		case api.AgentRolloutReasonScore:
			name, before, after, _ := api.WorstAgentRolloutDrop(r)
			why = fmt.Sprintf("its runs scored lower on %s (average %.2f, was %.2f)", terminalSafe(name), after, before)
		}
		return fmt.Sprintf("%s went back to version %d from version %d: %s", name, r.Old.Version, r.New.Version, why)
	}
	return fmt.Sprintf("The rollout of version %d of %s ended when the app released another version", r.New.Version, name)
}
