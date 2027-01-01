// adr: 20261223120000
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const agentTestSuggestionsUsage = "usage: gregale agent test-suggestions <name> [--days N] [--score-below N] [--json]"

// cmdAgentTestSuggestions lists runs that went badly and could each become a
// test case. It saves nothing: gregale agent capture does.
func cmdAgentTestSuggestions(args []string) int {
	fs := newFlagSet("agents test-suggestions", flag.ContinueOnError)
	days := fs.Int("days", api.AgentStatsDaysDefault, "how many days to look back")
	var below *float64
	fs.Func("score-below", "the score under which a run went badly", func(raw string) error {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || !(v >= 0 && v <= 1) {
			return errors.New("give a number from 0 to 1")
		}
		below = &v
		return nil
	})
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 || fs.Arg(0) == "" || *days < 1 || *days > api.AgentStatsDaysMax {
		PrintUsage(os.Stderr, agentTestSuggestionsUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	list, err := client.SuggestAgentTests(context.Background(), fs.Arg(0), *days, below)
	if err != nil {
		return printErr("Could not look for test cases", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(list))
	}
	printAgentTestSuggestions(list, *days)
	return 0
}

func printAgentTestSuggestions(list api.AgentTestSuggestions, days int) {
	if len(list.Items) == 0 {
		_, _ = fmt.Fprintf(osStdout, "No run of %s from the last %d day(s) needs a new test case.\n", terminalSafe(list.Agent), days)
	}
	for _, s := range list.Items {
		_, _ = fmt.Fprintf(osStdout, "%s  version %d, %s: %s\n", terminalSafe(s.RunID), s.Version, s.FinishedAt.UTC().Format(time.RFC3339), agentTestSuggestionWhy(s))
		_, _ = fmt.Fprintf(osStdout, "    %s\n", terminalSafe(terminalSafeLine(s.Inputs, 160)))
	}
	if len(list.Items) > 0 {
		_, _ = fmt.Fprintf(osStdout, "\nSee what a run did:  gregale agent run trace %s\n", terminalSafe(list.Items[0].RunID))
		_, _ = fmt.Fprintf(osStdout, "Keep it as a test:   gregale agent capture %s --run %s --case NAME --expect POINTER=VALUE\n", terminalSafe(list.Agent), terminalSafe(list.Items[0].RunID))
		_, _ = fmt.Fprintln(osStdout, "Give --expect the right answer, not the run's. Once the case has run as a test, it is not suggested again.")
	}
	if list.NotTestable > 0 {
		_, _ = fmt.Fprintf(osStdout, "\n%d more run(s) went badly but cannot be a test case: they started from a conversation, an own prompt or another run.\n", list.NotTestable)
	}
}

func agentTestSuggestionWhy(s api.AgentTestSuggestion) string {
	var why []string
	for _, reason := range s.Reasons {
		switch {
		case reason == api.AgentTestSuggestionFailed && s.Outcome != "":
			why = append(why, "failed ("+terminalSafe(s.Outcome)+")")
		case reason == api.AgentTestSuggestionFailed:
			why = append(why, terminalSafe(strings.ReplaceAll(s.State, "_", " ")))
		case reason == api.AgentTestSuggestionLooped:
			why = append(why, "kept repeating "+terminalSafe(terminalSafeLine(s.LoopTool, 60)))
		case reason == api.AgentTestSuggestionLowScore && s.Score != nil:
			why = append(why, "scored "+scoreText(s.Score.Value)+" on "+terminalSafe(s.Score.Name))
		}
	}
	out := strings.Join(why, ", ")
	if s.Runs > 1 {
		out += fmt.Sprintf(" (%d runs with these inputs)", s.Runs)
	}
	return out
}
