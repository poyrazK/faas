// adr: 20261222121500
package gregalemanifest

import (
	"errors"

	"github.com/onebox-faas/faas/pkg/api"
)

// AgentScoringConfig has a model grade a sample of the agent's succeeded runs.
// Provider is a key of Models, and may be left out when there is one.
type AgentScoringConfig struct {
	Provider string `yaml:"provider,omitempty"`
	Model    string `yaml:"model"`
	// Sample is the percent of succeeded runs to grade; 10 when left out.
	Sample int `yaml:"sample,omitempty"`
	// MonthlyBudgetUSD is the most that grading this agent's runs may spend in
	// a month. It keeps the text of the YAML value, like budget_usd.
	MonthlyBudgetUSD string `yaml:"monthly_budget_usd"`
	// Criteria are what the model grades; each becomes a score of its name.
	Criteria []AgentScoringCriterionConfig `yaml:"criteria"`
}

// AgentScoringCriterionConfig is one score and what it means.
type AgentScoringCriterionConfig struct {
	Name   string `yaml:"name"`
	Rubric string `yaml:"rubric"`
}

// AgentScoring checks the agent's scoring; nil when it has none.
func (a *AgentConfig) AgentScoring() (*api.AgentScoring, error) {
	c := a.Scoring
	if c == nil {
		return nil, nil
	}
	budget, err := AgentUSDMillicents("scoring.monthly_budget_usd", c.MonthlyBudgetUSD)
	if err != nil {
		return nil, err
	}
	if budget == 0 {
		return nil, errors.New("scoring.monthly_budget_usd is required: the most that grading may spend in a month, such as 5.00")
	}
	out := &api.AgentScoring{Provider: c.Provider, Model: c.Model, Sample: c.Sample, MonthlyBudgetMillicents: budget}
	for _, criterion := range c.Criteria {
		out.Criteria = append(out.Criteria, api.AgentScoringCriterion(criterion))
	}
	return out, api.ValidateAgentScoring(*out)
}
