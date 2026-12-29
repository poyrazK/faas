package agentfanout

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/agenttests"
	"github.com/onebox-faas/faas/pkg/api"
)

// Run is what a decision needs to know of a member run.
type Run struct {
	ID       string
	Finished bool
	// Succeeded, ExitCode and Outcome say how a finished run ended.
	Succeeded bool
	ExitCode  *int
	Outcome   string
	Result    json.RawMessage
}

// Candidate is one candidate so far. Verdict is empty until it is scored.
type Candidate struct {
	Run
	Ordinal         int
	Verdict, Reason string
	SpentMillicents int64
	Took            time.Duration
	FinishedAt      time.Time
	Test            *Run
	// NoFiles is why there are no files to run the test on; empty when there
	// are.
	NoFiles string
}

// Verdict is a new verdict on a candidate.
type Verdict struct {
	Ordinal        int
	Passed         bool
	Stopped        bool
	Reason         string
	CandidateRunID string
}

// Winner is the candidate that won, and how it was picked.
type Winner struct {
	Ordinal          int
	RunID            string
	PickedBy, Reason string
}

// Step is what to do next. Without Winner and Lost the fan-out waits.
type Step struct {
	Verdicts []Verdict
	// Test lists the candidates to start a test run for.
	Test []int
	// Judge starts the judge.
	Judge bool
	// Start is the ordinal of the next candidate to start; 0: none.
	Start int
	// Stop lists the candidates to cancel, which can no longer win. Their
	// verdicts are in Verdicts.
	Stop []int
	// Winner ends the fan-out; Lost ends it without one, and LostReason is
	// why no further candidate was started, if one was left.
	Winner     *Winner
	Lost       bool
	LostReason string
}

// Next scores the candidates that finished and says what to do next. Calling
// it again with the step applied goes on from there, so an interrupted
// worker repeats nothing.
func Next(spec api.AgentFanout, candidates []Candidate, judge *Run) Step {
	var step Step
	scored := slices.Clone(candidates)
	for i := range scored {
		c := &scored[i]
		if c.Verdict != "" || !c.Finished {
			continue
		}
		passed, reason, wait := score(spec, *c)
		switch {
		case wait && c.Test == nil:
			step.Test = append(step.Test, c.Ordinal)
		case !wait:
			c.Verdict, c.Reason = api.AgentFanoutFailed, reason
			if passed {
				c.Verdict = api.AgentFanoutPassed
			}
			step.Verdicts = append(step.Verdicts, Verdict{Ordinal: c.Ordinal, Passed: passed, Reason: reason, CandidateRunID: c.ID})
		}
	}
	stopped := stopDearer(spec, scored, &step)
	var passed []Candidate
	open := false
	for _, c := range scored {
		open = open || c.Verdict == ""
		if c.Verdict == api.AgentFanoutPassed {
			passed = append(passed, c)
		}
	}
	if spec.Pick == api.AgentFanoutPickFirst && len(passed) > 0 {
		first := slices.MinFunc(passed, func(a, b Candidate) int {
			return cmp.Or(a.FinishedAt.Compare(b.FinishedAt), cmp.Compare(a.Ordinal, b.Ordinal))
		})
		step.Test = nil
		step.Winner = winner(first, api.AgentFanoutPickFirst, "")
		return step
	}
	switch {
	case open:
	case len(passed) == 0 && spec.Pick == api.AgentFanoutPickEscalate && len(scored) < spec.Count:
		if step.LostReason = noRoom(spec, scored); step.LostReason != "" {
			step.Lost = true
		} else {
			step.Start = len(scored) + 1
		}
	case len(passed) == 0:
		step.Lost = true
	case len(passed) == 1 && !stopped:
		step.Winner = winner(passed[0], api.AgentFanoutPickedOnly, "")
	case spec.Pick != api.AgentFanoutPickJudge:
		step.Winner = winner(cheapest(passed), api.AgentFanoutPickCheapest, "")
	case judge == nil:
		step.Judge = true
	case judge.Finished:
		step.Winner = judged(passed, *judge)
	}
	return step
}

// stopDearer gives up, under cheapest, on the candidates that have already
// spent more than one that passed, whether they or their tests still run:
// spend only grows, so they cannot win. It reports whether any candidate
// ended that way, now or before.
func stopDearer(spec api.AgentFanout, scored []Candidate, step *Step) bool {
	if spec.Pick != api.AgentFanoutPickCheapest {
		return false
	}
	least, found := Candidate{}, false
	for _, c := range scored {
		if c.Verdict == api.AgentFanoutPassed && (!found || c.SpentMillicents < least.SpentMillicents) {
			least, found = c, true
		}
	}
	stopped := false
	for i := range scored {
		c := &scored[i]
		if found && c.Verdict == "" && c.SpentMillicents > least.SpentMillicents {
			c.Verdict, c.Reason = api.AgentFanoutStopped, fmt.Sprintf("it had already cost more than candidate %d, which passed", least.Ordinal)
			step.Verdicts = append(step.Verdicts, Verdict{Ordinal: c.Ordinal, Stopped: true, Reason: c.Reason, CandidateRunID: c.ID})
			step.Stop = append(step.Stop, c.Ordinal)
			step.Test = slices.DeleteFunc(step.Test, func(ordinal int) bool { return ordinal == c.Ordinal })
		}
		stopped = stopped || c.Verdict == api.AgentFanoutStopped
	}
	return stopped
}

// noRoom says why the shared budget leaves no room for one more candidate:
// nothing is left, or the last one ran out of money and less is left than it
// spent. Empty when there is room.
func noRoom(spec api.AgentFanout, scored []Candidate) string {
	if spec.AIBudgetMillicents == 0 || len(scored) == 0 {
		return ""
	}
	left := spec.AIBudgetMillicents
	for _, c := range scored {
		left -= c.SpentMillicents
	}
	last := slices.MaxFunc(scored, func(a, b Candidate) int { return cmp.Compare(a.Ordinal, b.Ordinal) })
	if left <= 0 || last.Outcome == api.AgentOutcomeBudgetExhausted && left < last.SpentMillicents {
		return "the shared budget left too little for another run"
	}
	return ""
}

// AtSpendCap is Next for an account at its spend cap, which starts neither a
// test, a judge nor another candidate: a candidate without its test did not
// pass, and the cheapest wins in place of the judge's pick.
func AtSpendCap(spec api.AgentFanout, candidates []Candidate) Step {
	untested := slices.Clone(candidates)
	var failed []Verdict
	for _, ordinal := range Next(spec, candidates, nil).Test {
		i := slices.IndexFunc(untested, func(c Candidate) bool { return c.Ordinal == ordinal })
		v := Verdict{Ordinal: ordinal, Reason: "the account reached its spend cap before the test could start", CandidateRunID: untested[i].ID}
		untested[i].Verdict, untested[i].Reason = api.AgentFanoutFailed, v.Reason
		failed = append(failed, v)
	}
	judged := spec.Pick == api.AgentFanoutPickJudge
	if judged {
		spec.Pick = api.AgentFanoutPickCheapest
	}
	step := Next(spec, untested, nil)
	step.Verdicts = append(failed, step.Verdicts...)
	if step.Start > 0 {
		step.Start, step.Lost, step.LostReason = 0, true, "the account reached its spend cap before the next run could start"
	}
	if judged && step.Winner != nil && step.Winner.PickedBy == api.AgentFanoutPickCheapest {
		step.Winner.Reason = "the account reached its spend cap before the judge could start"
	}
	return step
}

// score applies the checks and then the test. wait: the test has not ended.
func score(spec api.AgentFanout, c Candidate) (passed bool, reason string, wait bool) {
	if !c.Succeeded {
		return false, "the run did not succeed: " + cmp.Or(c.Outcome, "unknown"), false
	}
	if failures := agenttests.Evaluate(spec.Checks, c.Result); len(failures) > 0 {
		return false, clip(strings.Join(failures, "; ")), false
	}
	switch t := c.Test; {
	case spec.Test == "":
		return true, "", false
	case t == nil && c.NoFiles != "":
		return false, "the run's files could not be kept for the test: " + c.NoFiles, false
	case t == nil || !t.Finished:
		return false, "", true
	case t.Succeeded:
		return true, "", false
	case t.ExitCode != nil && *t.ExitCode != 0 && t.Outcome == "":
		return false, fmt.Sprintf("the test command exited with code %d", *t.ExitCode), false
	default:
		return false, "the test command did not finish: " + cmp.Or(t.Outcome, "unknown"), false
	}
}

func winner(c Candidate, by, reason string) *Winner {
	return &Winner{Ordinal: c.Ordinal, RunID: c.ID, PickedBy: by, Reason: clip(reason)}
}

func cheapest(passed []Candidate) Candidate {
	return slices.MinFunc(passed, func(a, b Candidate) int {
		return cmp.Or(cmp.Compare(a.SpentMillicents, b.SpentMillicents), cmp.Compare(a.Took, b.Took), cmp.Compare(a.Ordinal, b.Ordinal))
	})
}

// judged reads the judge's answer. A judge that failed or named a run that
// did not pass costs the caller no result: the cheapest candidate wins.
func judged(passed []Candidate, judge Run) *Winner {
	var answer struct {
		Winner int    `json:"winner"`
		Reason string `json:"reason"`
	}
	if judge.Succeeded && json.Unmarshal(judge.Result, &answer) == nil {
		for _, c := range passed {
			if c.Ordinal == answer.Winner {
				return winner(c, api.AgentFanoutPickJudge, answer.Reason)
			}
		}
	}
	return winner(cheapest(passed), api.AgentFanoutPickCheapest, "the judge gave no usable answer")
}

// clip fits a reason in its column, and drops NULs Postgres refuses.
func clip(s string) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "")
	const limit = 1024
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
