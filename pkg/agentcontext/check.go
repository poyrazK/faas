package agentcontext

import (
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// CheckText is a pull request check's title and Markdown summary. Checks on
// public repositories are public, so neither holds a task's name, prompt or
// output.
type CheckText struct{ Title, Summary string }

func checkText(name, title, format string, args ...any) CheckText {
	return CheckText{Title: title, Summary: fmt.Sprintf("Agent context package %s\n\n", code(name)) + fmt.Sprintf(format, args...)}
}

// CheckStarted is a check whose suite runs.
func CheckStarted(name string, tasks, trials int) CheckText {
	return checkText(name, "Running", "%d tasks run %d times with the package before this pull request, and as often with the package it changes to.", tasks, trials)
}

// CheckEnded is a check that ended without a verdict, and why.
func CheckEnded(name, title, why string) CheckText {
	return checkText(name, title, "%s", why)
}

// CheckInvalid is a check of a package that merging would not store.
func CheckInvalid(name string, p *Problem) CheckText {
	return checkText(name, "The package is not valid", "Merging this would not store a version: %s", code(p.Message))
}

// CheckResult is a check whose suite reached a verdict.
func CheckResult(name string, s api.AgentContextSuite) CheckText {
	live, candidate := s.Live, s.Candidate
	title := fmt.Sprintf("%d%% passed, %d%% before", candidate.SuccessRate, live.SuccessRate)
	var b strings.Builder
	b.WriteString("| | Passed | Success rate | Input tokens per trial | Model cost |\n|---|---:|---:|---:|---:|\n")
	for _, row := range []struct {
		label string
		arm   *api.AgentContextSuiteArm
	}{{"Before", live}, {"This pull request", candidate}} {
		fmt.Fprintf(&b, "| %s | %d of %d | %d%% | %d | %s |\n", row.label, row.arm.Passed, row.arm.Passed+row.arm.Failed,
			row.arm.SuccessRate, row.arm.InputTokens/int64(max(row.arm.Trials, 1)), dollars(row.arm.CostMillicents))
	}
	fmt.Fprintf(&b, "\nThe success rate may drop by at most %d points. ", s.MaxSuccessRateDrop)
	if n := live.Errors + candidate.Errors; n > 0 {
		fmt.Fprintf(&b, "%d trials could not run and are not counted. ", n)
	}
	if live.CostMillicents+candidate.CostMillicents == 0 {
		b.WriteString("Tokens and cost are known only for model calls through the Gregale AI gateway. ")
	}
	return checkText(name, title, "%s", strings.TrimSpace(b.String()))
}

// WithCheckID adds how to read a check's trials.
func (t CheckText) WithCheckID(name, id string) CheckText {
	t.Summary += fmt.Sprintf("\n\nSee every trial with the Gregale CLI:\n\n```\ngregale agent package git checks show %s %s\n```\n", name, id)
	return t
}

// dollars shows millicents (1/1000 of a cent) as dollars.
func dollars(millicents int64) string {
	return fmt.Sprintf("$%d.%04d", millicents/100_000, millicents%100_000/10)
}
