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
	if v.Reached != nil && v.Problem == "" {
		return "The goal was not reached."
	}
	return v.Problem
}

// goalLine takes the line with the list marker, markup and dashes models put
// around it: the markup that opens it, the words that deny the goal, and what
// follows. A goal reached in part is not reached.
var goalLine = regexp.MustCompile("(?i)^\\s*(?:(?:[-+*\u2022#>]+|\\d+[.)])\\s+)*([*_`\"]*)GOAL[*_`]*\\s*:[\\s*_`]*" +
	"((?:not|partially|partly)[\\s*_`-]+(?:(?:fully|completely|entirely|yet)[\\s*_`-]+)?)?reached([^a-z0-9].*)?$")

var (
	// goalMarkup closes the markup of the word before it.
	goalMarkup = regexp.MustCompile("^[*_`\"]+")
	// goalSeparator needs a space after it: the dash of -12 is the answer's.
	goalSeparator = regexp.MustCompile("^\\s*[-\u2013\u2014:.,]+\\s+")
	goalNothing   = regexp.MustCompile("^[-\\s*_`\"\u2013\u2014:.,]*$")
)

// goalLineAnswer is the answer a reached goal's line goes on with, as the
// model wrote it: only the line's own markup and separator are taken off.
func goalLineAnswer(opening, rest string) string {
	if goalNothing.MatchString(rest) {
		return ""
	}
	if closed := goalMarkup.ReplaceAllString(rest, ""); closed != rest {
		rest = closed
	} else if opening != "" {
		rest = strings.TrimSuffix(strings.TrimSpace(rest), opening)
	}
	return strings.TrimSpace(goalSeparator.ReplaceAllString(rest, ""))
}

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
			reached := m[2] == ""
			v := GoalVerdict{Reached: &reached}
			before, after := strings.Join(lines[:i], "\n"), strings.Join(lines[i+1:], "\n")
			if reached {
				after = strings.TrimSpace(goalLineAnswer(m[1], m[3]) + "\n" + after)
			} else {
				reason := strings.TrimLeft(m[3], "-\u2013\u2014:., *_`\"\t")
				v.Problem = cut(strings.TrimRight(reason, "*_`\" \t\r"), api.SandboxDesktopRunGoalProblemMaxChars)
			}
			return strings.TrimSpace(strings.TrimSpace(before) + "\n" + after), v
		}
		if seen++; seen >= goalLineSearch {
			break
		}
	}
	return text, GoalVerdict{}
}
