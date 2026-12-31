// Package agentfanout holds the rules of a fan-out of an agent run
// (ADR-20261224162000): what a declaration may ask for, what to do next with
// the candidates so far, and what the judge reads. It does no I/O.
package agentfanout

import (
	"cmp"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/verifycontract"
)

var picks = []string{api.AgentFanoutPickCheapest, api.AgentFanoutPickFirst, api.AgentFanoutPickEscalate, api.AgentFanoutPickJudge}

var retries = []string{api.AgentFanoutRetryFeedback, api.AgentFanoutRetryFresh}

// LimitError is a fan-out with more candidates than the plan allows.
type LimitError struct{ Max, Observed int }

func (e *LimitError) Error() string {
	return fmt.Sprintf("fanout: %d runs exceed the plan's limit of %d", e.Observed, e.Max)
}

// Extend completes a run's fan-out from its version's own: what f leaves out
// comes from own, so raising count does not drop the agent's checks, test
// and budget. A count of 1 stays as it is.
func Extend(f api.AgentFanout, own *api.AgentFanout) api.AgentFanout {
	f.Extend = false
	if own == nil || f.Count == 1 {
		return f
	}
	if len(f.Variants) == 0 {
		if f.Count == 0 {
			f.Count = own.Count
		}
		f.Variants = own.Variants[:min(max(f.Count, 0), len(own.Variants))]
	}
	if len(f.Checks) == 0 {
		f.Checks = own.Checks
	}
	f.Test = cmp.Or(f.Test, own.Test)
	f.Pick = cmp.Or(f.Pick, own.Pick)
	f.AIBudgetMillicents = cmp.Or(f.AIBudgetMillicents, own.AIBudgetMillicents)
	if f.Pick == api.AgentFanoutPickEscalate {
		f.Retry = cmp.Or(f.Retry, own.Retry)
	}
	if own.Judge == nil || f.Pick != api.AgentFanoutPickJudge {
		return f
	}
	judge := *own.Judge
	if f.Judge != nil {
		judge.Preset = cmp.Or(f.Judge.Preset, judge.Preset)
		judge.Instructions = cmp.Or(f.Judge.Instructions, judge.Instructions)
	}
	f.Judge = &judge
	return f
}

// Normalize checks f on its own and fills in its defaults; limit is the
// plan's most candidates. A fan-out of one is kept, so that a run can turn
// its version's off, but it may say nothing else: the task would run once on
// the agent's own harness, without the variant, test or checks it names.
func Normalize(f api.AgentFanout, limit int) (api.AgentFanout, error) {
	if f.Count == 0 {
		f.Count = len(f.Variants)
	}
	if f.Extend {
		return f, errors.New("fanout.extend is only for a run, which it completes from its agent's fan-out")
	}
	// An empty list says no more than one left out.
	if len(f.Variants) == 0 {
		f.Variants = nil
	}
	if len(f.Checks) == 0 {
		f.Checks = nil
	}
	if f.Count == 1 && len(f.Variants) < 2 {
		if !reflect.DeepEqual(f, api.AgentFanout{Count: 1}) {
			return f, errors.New("fanout: one run is not a fan-out and takes no variants, checks, test, pick, retry, budget or judge; raise count, or set count: 1 alone to run once")
		}
		return f, nil
	}
	if f.Pick == "" {
		f.Pick = api.AgentFanoutPickCheapest
	}
	switch {
	case f.Count < 1:
		return f, errors.New("fanout: set count, variants or both")
	case f.Count < len(f.Variants):
		return f, fmt.Errorf("fanout.count %d is less than the %d variants", f.Count, len(f.Variants))
	case !slices.Contains(picks, f.Pick):
		return f, fmt.Errorf("fanout.pick must be one of %s", strings.Join(picks, ", "))
	case f.Retry != "" && !slices.Contains(retries, f.Retry):
		return f, fmt.Errorf("fanout.retry must be one of %s", strings.Join(retries, ", "))
	case f.Retry != "" && f.Pick != api.AgentFanoutPickEscalate:
		return f, fmt.Errorf("fanout.retry needs pick: %s", api.AgentFanoutPickEscalate)
	case f.Judge != nil && f.Pick != api.AgentFanoutPickJudge:
		return f, fmt.Errorf("fanout.judge needs pick: %s", api.AgentFanoutPickJudge)
	case f.AIBudgetMillicents < 0 || f.AIBudgetMillicents > api.MaxOutboundAICostMillicents:
		return f, fmt.Errorf("the fan-out's budget must be between 1 and %d millicents, or omitted", api.MaxOutboundAICostMillicents)
	case len(f.Test) > api.AgentFanoutTestMaxBytes || !text(f.Test):
		return f, fmt.Errorf("fanout.test must be UTF-8 text of at most %d bytes", api.AgentFanoutTestMaxBytes)
	case f.Test != "" && strings.TrimSpace(f.Test) == "":
		return f, errors.New("fanout.test is blank")
	}
	seen := map[string]bool{}
	for i, name := range f.Variants {
		if err := knownPreset(fmt.Sprintf("fanout.variants[%d]", i), name); err != nil {
			return f, err
		}
		if seen[name] {
			return f, fmt.Errorf("fanout.variants: %s is listed twice; raise count to run it more often", name)
		}
		seen[name] = true
	}
	if f.Judge != nil {
		if f.Judge.Preset != "" {
			if err := knownPreset("fanout.judge.preset", f.Judge.Preset); err != nil {
				return f, err
			}
		}
		if len(f.Judge.Instructions) > api.AgentFanoutJudgeInstructionsMaxBytes || !text(f.Judge.Instructions) {
			return f, fmt.Errorf("fanout.judge.instructions must be UTF-8 text of at most %d bytes", api.AgentFanoutJudgeInstructionsMaxBytes)
		}
	}
	if err := validChecks(f.Checks); err != nil {
		return f, err
	}
	if f.Count > max(limit, 1) {
		return f, &LimitError{Max: limit, Observed: f.Count}
	}
	return f, nil
}

func text(s string) bool { return utf8.ValidString(s) && !strings.ContainsRune(s, 0) }

func knownPreset(field, name string) error {
	if _, ok := agentpresets.Lookup(name); !ok {
		return fmt.Errorf("%s %q is not one of %s", field, name, strings.Join(agentpresets.Names(), ", "))
	}
	return nil
}

func validChecks(checks []api.AgentTestExpect) error {
	if len(checks) > api.AgentTestExpectMax {
		return fmt.Errorf("fanout.checks: %d checks exceed the limit of %d", len(checks), api.AgentTestExpectMax)
	}
	for i, c := range checks {
		if _, err := verifycontract.ParsePointer(c.Pointer); err != nil {
			return fmt.Errorf("fanout.checks[%d].pointer: %w", i, err)
		}
		set := 0
		for _, given := range []bool{len(c.Equals) > 0, c.Contains != "", c.Exists != nil} {
			if given {
				set++
			}
		}
		if set != 1 {
			return fmt.Errorf("fanout.checks[%d]: set exactly one of equals, contains and exists", i)
		}
	}
	return nil
}

// Fits checks f against the agent it belongs to: basePreset is the agent's
// preset, empty for an image of its own, and integrations its model
// providers.
func Fits(f api.AgentFanout, basePreset string, integrations map[string]string) error {
	if basePreset == "" {
		switch {
		case len(f.Variants) > 0:
			return errors.New("fanout.variants needs an agent with harness.preset")
		case f.Pick == api.AgentFanoutPickJudge:
			return errors.New("fanout.pick: judge needs an agent with harness.preset")
		}
	}
	names := slices.DeleteFunc(slices.Clone(f.Variants), func(name string) bool { return name == basePreset })
	if f.Pick == api.AgentFanoutPickJudge {
		// The judge has only the models: without one it cannot answer.
		judge := basePreset
		if f.Judge != nil && f.Judge.Preset != "" {
			judge = f.Judge.Preset
		}
		names = append(names, judge)
	}
	for _, name := range names {
		preset, _ := agentpresets.Lookup(name)
		if !slices.ContainsFunc(providers(preset), func(p string) bool { return integrations[p] != "" }) {
			return fmt.Errorf("fanout: %s needs a model integration of the agent for %s", name, strings.Join(providers(preset), " or "))
		}
	}
	return nil
}

func providers(p agentpresets.Preset) []string {
	out := make([]string, 0, len(p.Models))
	for name := range p.Models {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// Variant is the preset of candidate i, counted from 0; empty for the
// agent's own harness.
func Variant(f api.AgentFanout, i int) string {
	if len(f.Variants) == 0 {
		return ""
	}
	return f.Variants[i%len(f.Variants)]
}
