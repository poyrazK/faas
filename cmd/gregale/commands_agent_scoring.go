// adr: 20261222121500
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/onebox-faas/faas/pkg/api"
)

const agentScoringUsage = "usage: gregale agent scoring get <name> [--json]"

// cmdAgentScoring shows how a model grades an agent's runs
// (ADR-20261222121500 amendment 8).
func cmdAgentScoring(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, agentScoringUsage, "agents")
		return 1
	}
	if args[0] != "get" {
		return printUnknownSubcommand(os.Stderr, "agents scoring", nestedCliCommand("agents", "scoring"), args[0])
	}
	fs := newFlagSet("agents scoring get", flag.ContinueOnError)
	if err := parseInterspersed(fs, args[1:]); err != nil || fs.NArg() != 1 || fs.Arg(0) == "" {
		PrintUsage(os.Stderr, agentScoringUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.GetAgentScoring(context.Background(), fs.Arg(0))
	if err != nil {
		return printErr("Could not read the agent's scoring", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printAgentScoring(out)
	return 0
}

func printAgentScoring(s api.AgentScoringStatus) {
	if s.Settings == nil {
		_, _ = fmt.Fprintf(osStdout, "Version %d of %s has no scoring, so no model grades its runs\n", s.Version, terminalSafe(s.Agent))
	} else {
		var names []string
		for _, c := range s.Settings.Criteria {
			names = append(names, terminalSafe(c.Name))
		}
		_, _ = fmt.Fprintf(osStdout, "%s grades %d%% of the succeeded runs of %s on %s\n", terminalSafe(s.Settings.Model), s.Settings.Sample,
			terminalSafe(s.Agent), strings.Join(names, ", "))
		_, _ = fmt.Fprintf(osStdout, "Spent this month: %s of %s\n", financialMoney(s.SpentMillicents), financialMoney(s.Settings.MonthlyBudgetMillicents))
	}
	_, _ = fmt.Fprintf(osStdout, "Graded today, all agents: %d of %d\n", s.GradedToday, s.DailyLimit)
	printAgentGradingCounts("RUNS", s.Runs)
	printAgentGradeCheck(s.AgentGradeCheck)
}

// printAgentGradingCounts shows what became of the runs, or traces, queued for
// grading.
func printAgentGradingCounts(what string, counts []api.AgentGradingCount) {
	if len(counts) == 0 {
		return
	}
	_, _ = fmt.Fprintf(osStdout, "\nLast %d days\n", api.AgentScoringStatusDays)
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, what+"\tOUTCOME")
	for _, c := range counts {
		outcome := c.State
		if c.Reason != "" {
			outcome += ": " + strings.ReplaceAll(c.Reason, "_", " ")
		}
		_, _ = fmt.Fprintf(tw, "%d\t%s\n", c.Runs, terminalSafe(outcome))
	}
	_ = tw.Flush()
}

// printAgentGradeCheck shows how near the model's grades are to people's
// (amendment 10).
func printAgentGradeCheck(c api.AgentGradeCheck) {
	if len(c.Agreement) > 0 {
		_, _ = fmt.Fprintf(osStdout, "\nThe model beside people, last %d days\n", api.AgentGradeAgreementDays)
		tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "SCORE\tBOTH GRADED\tAGREE\tMODEL\tPEOPLE\tAPART\tFURTHEST APART")
		for _, a := range c.Agreement {
			furthest := "-"
			if len(a.Furthest) > 0 {
				f := a.Furthest[0]
				furthest = fmt.Sprintf("%s (model %s, people %s)", terminalSafe(f.ID), scoreText(f.Model), scoreText(f.People))
			}
			_, _ = fmt.Fprintf(tw, "%s\t%d\t%d\t%s\t%s\t%s\t%s\n", terminalSafe(a.Name), a.Runs, a.Near, scoreText(a.ModelAverage), scoreText(a.PeopleAverage), scoreText(a.Difference), furthest)
		}
		_ = tw.Flush()
		_, _ = fmt.Fprintf(osStdout, "AGREE counts grades at most %.1f apart. If they are often further apart, make the rubric clearer.\n", api.AgentGradeNear)
	}
	if len(c.Unchecked) > 0 {
		_, _ = fmt.Fprintln(osStdout, "\nTo check the model, score some that it graded, under the same score name:")
		for _, id := range c.Unchecked {
			_, _ = fmt.Fprintf(osStdout, "  gregale agent score set %s --name NAME --value 0..1\n", terminalSafe(id))
		}
	}
}
