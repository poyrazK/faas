// adr: 20261228150000
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// `gregale agent trace scoring` (amendment 1): a model grades the traces of an
// agent that runs outside Gregale.

const (
	agentTraceScoringUsage       = "usage: gregale agent trace scoring <get|set|delete> [args]"
	agentTraceScoringGetUsage    = "usage: gregale agent trace scoring get [agent] [--json]"
	agentTraceScoringSetUsage    = "usage: gregale agent trace scoring set <agent> --integration NAME --model MODEL --criterion NAME=RUBRIC ... --monthly-budget USD [--sample PERCENT] [--json]"
	agentTraceScoringDeleteUsage = "usage: gregale agent trace scoring delete <agent>"
)

func cmdAgentTraceScoring(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case subGet:
			return cmdAgentTraceScoringGet(args[1:])
		case "set":
			return cmdAgentTraceScoringSet(args[1:])
		case "delete":
			return cmdAgentTraceScoringDelete(args[1:])
		}
	}
	PrintUsage(os.Stderr, agentTraceScoringUsage, "agents")
	return 1
}

func cmdAgentTraceScoringGet(args []string) int {
	fs := newFlagSet("agents trace scoring get", flag.ContinueOnError)
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() > 1 {
		PrintUsage(os.Stderr, agentTraceScoringGetUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	list, err := client.ListAgentTraceScoring(context.Background())
	if err != nil {
		return printErr("Could not read how traces are graded", err)
	}
	return showAgentTraceScoring(list, fs.Arg(0))
}

// showAgentTraceScoring prints the settings of one agent, or of all.
func showAgentTraceScoring(list api.AgentTraceScoringList, agent string) int {
	if agent != "" {
		kept := []api.AgentTraceScoring{}
		for _, s := range list.Items {
			if s.Agent == agent {
				kept = append(kept, s)
			}
		}
		list.Items = kept
	}
	if jsonOutput {
		return jsonOut(writeJSON(list))
	}
	if len(list.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No model grades these traces. Start with gregale agent trace scoring set.")
	}
	for _, s := range list.Items {
		var names []string
		for _, c := range s.Scoring.Criteria {
			names = append(names, terminalSafe(c.Name))
		}
		_, _ = fmt.Fprintf(osStdout, "%s grades %d%% of the traces of %s on %s\n", terminalSafe(s.Scoring.Model), s.Scoring.Sample, terminalSafe(s.Agent), strings.Join(names, ", "))
		if s.Integration == "" {
			PrintWarn(osStdout, "Its model integration is gone, so nothing is graded; set the scoring again")
		}
		_, _ = fmt.Fprintf(osStdout, "Spent this month: %s of %s\n", financialMoney(s.SpentMillicents), financialMoney(s.Scoring.MonthlyBudgetMillicents))
		printAgentGradingCounts("TRACES", s.Traces)
		printAgentGradeCheck(s.AgentGradeCheck)
		_, _ = fmt.Fprintln(osStdout)
	}
	_, _ = fmt.Fprintf(osStdout, "Graded today, all agents: %d of %d\n", list.GradedToday, list.DailyLimit)
	return 0
}

func cmdAgentTraceScoringSet(args []string) int {
	var in api.PutAgentTraceScoringRequest
	var criteria repeatedFlag
	fs := newFlagSet("agents trace scoring set", flag.ContinueOnError)
	fs.StringVar(&in.Integration, "integration", "", "ID or name of the AI integration that runs and is billed for the model")
	fs.StringVar(&in.Scoring.Model, "model", "", "the model that grades")
	fs.Var(&criteria, "criterion", "what to grade, as NAME=RUBRIC (repeatable)")
	fs.IntVar(&in.Scoring.Sample, "sample", 0, "percent of the traces to grade")
	budget := fs.String("monthly-budget", "", "US dollars a month that grading this agent may spend")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 || fs.Arg(0) == "" || in.Integration == "" || in.Scoring.Model == "" || len(criteria) == 0 || *budget == "" {
		PrintUsage(os.Stderr, agentTraceScoringSetUsage, "agents")
		return 1
	}
	in.Agent = fs.Arg(0)
	for _, raw := range criteria {
		name, rubric, _ := strings.Cut(raw, "=")
		in.Scoring.Criteria = append(in.Scoring.Criteria, api.AgentScoringCriterion{Name: name, Rubric: rubric})
	}
	var err error
	if in.Scoring.MonthlyBudgetMillicents, err = parseUSDMillicents(*budget); err != nil {
		return printErr("Could not read --monthly-budget", err)
	}
	if err := api.ValidateAgentScoring(in.Scoring); err != nil {
		return printErr("Could not use these settings", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	list, err := client.PutAgentTraceScoring(context.Background(), in)
	if err != nil {
		return printErr("Could not set how traces are graded", err)
	}
	if !jsonOutput {
		PrintOK(osStdout, "The recorded text of graded traces goes to your own model through the integration %s", terminalSafe(in.Integration))
	}
	return showAgentTraceScoring(list, in.Agent)
}

func cmdAgentTraceScoringDelete(args []string) int {
	if len(args) != 1 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		PrintUsage(os.Stderr, agentTraceScoringDeleteUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteAgentTraceScoring(context.Background(), args[0]); err != nil {
		return printErr("Could not stop grading", err)
	}
	if !jsonOutput {
		PrintOK(osStdout, "No model grades the traces of %s any more; its scores stay", terminalSafe(args[0]))
	}
	return 0
}
