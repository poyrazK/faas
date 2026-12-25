// adr: 20261224162000
package gregalemanifest

import (
	"slices"

	"github.com/onebox-faas/faas/pkg/agentfanout"
	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/api"
)

// AgentFanoutConfig is the fanout section of an agent: how often a run tries
// its task, and how the best result is found.
type AgentFanoutConfig struct {
	Count    int                     `yaml:"count,omitempty"`
	Variants []string                `yaml:"variants,omitempty"`
	Checks   []AgentTestExpectConfig `yaml:"checks,omitempty"`
	Test     string                  `yaml:"test,omitempty"`
	Pick     string                  `yaml:"pick,omitempty"`
	// BudgetUSD caps the model spend of all the runs together. It keeps the
	// text of the YAML value, as the agent's own budget does.
	BudgetUSD string                  `yaml:"budget_usd,omitempty"`
	Judge     *AgentFanoutJudgeConfig `yaml:"judge,omitempty"`
}

// AgentFanoutJudgeConfig is the run that compares candidates.
type AgentFanoutJudgeConfig struct {
	Preset       string `yaml:"preset,omitempty"`
	Instructions string `yaml:"instructions,omitempty"`
}

// AgentFanout is the section as the API takes it; nil without one.
func (a *AgentConfig) AgentFanout() (*api.AgentFanout, error) {
	f := a.Fanout
	if f == nil {
		return nil, nil
	}
	checks, err := agentExpectations("fanout.checks", f.Checks)
	if err != nil {
		return nil, err
	}
	budget, err := AgentUSDMillicents("fanout.budget_usd", f.BudgetUSD)
	if err != nil {
		return nil, err
	}
	out := &api.AgentFanout{Count: f.Count, Variants: f.Variants, Checks: checks, Test: f.Test, Pick: f.Pick, AIBudgetMillicents: budget}
	if f.Judge != nil {
		out.Judge = &api.AgentFanoutJudge{Preset: f.Judge.Preset, Instructions: f.Judge.Instructions}
	}
	return out, nil
}

func (a *AgentConfig) validFanout(plan api.Plan) (*api.AgentFanout, error) {
	f, err := a.AgentFanout()
	if f == nil || err != nil {
		return nil, err
	}
	normal, err := agentfanout.Normalize(*f, plan)
	if err != nil {
		return nil, err
	}
	return &normal, agentfanout.Fits(normal, a.Harness.Preset, a.Models)
}

// fanoutReads reports whether a preset the fan-out runs calls provider.
func fanoutReads(f *api.AgentFanout, provider string) bool {
	return f != nil && slices.ContainsFunc(agentfanout.Presets(*f), func(name string) bool {
		preset, _ := agentpresets.Lookup(name)
		return preset.Models[provider] != ""
	})
}
