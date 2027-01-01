package desktoprun

// Whether a run reached its goal (ADR-20261215080439 amendment 12): the model
// says so in the first line of its answer, which costs no call of its own.

import (
	"regexp"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const goalLinePrompt = "When you are done, or cannot go on, answer. The first line of the answer is exactly \"GOAL: reached\", or \"GOAL: not reached - \" " +
	"with the reason in one sentence. It is reached only when everything the goal asks for is done and you saw that it worked; " +
	"a question you answered is reached, whatever the answer is."

const retryPrompt = "Answer again with the GOAL line and then only the JSON value."

// GoalVerdict is what the model said of the goal: nothing when Reached is
// nil. Problem is why the goal is not reached.
type GoalVerdict struct {
	Reached *bool
	Problem string
}

// Answer stands in for an answer that was only the line.
func (v GoalVerdict) Answer() string {
	if v.Reached != nil && *v.Reached {
		return "The goal was reached."
	}
	return v.Problem
}

// goalLine takes the line with the markup and dashes models put around it.
var goalLine = regexp.MustCompile("(?i)^[\\s*_#>`\"]*GOAL[*_]*:[\\s*_`]*(not[ _]reached|reached)\\b[\\s*_`\"]*[-\u2013\u2014:.,]*[\\s*_`]*(.*)$")

// goalLineSearch is how many lines of text may come before the line: a model
// sometimes starts with a sentence.
const goalLineSearch = 3

// SplitGoal takes the goal line out of an answer. An answer without one
// stays as it is.
func SplitGoal(text string) (string, GoalVerdict) {
	lines := strings.Split(text, "\n")
	seen := 0
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if m := goalLine.FindStringSubmatch(line); m != nil {
			reached := strings.EqualFold(m[1], "reached")
			v := GoalVerdict{Reached: &reached}
			rest := strings.TrimSpace(strings.TrimRight(m[2], "*_`\" \t\r"))
			before, after := strings.Join(lines[:i], "\n"), strings.Join(lines[i+1:], "\n")
			if reached {
				// What follows on the line belongs to the answer.
				after = strings.TrimSpace(rest + "\n" + after)
			} else {
				v.Problem = cut(rest, api.SandboxDesktopRunGoalProblemMaxChars)
			}
			return strings.TrimSpace(strings.TrimSpace(before) + "\n" + after), v
		}
		if seen++; seen >= goalLineSearch {
			break
		}
	}
	return text, GoalVerdict{}
}
