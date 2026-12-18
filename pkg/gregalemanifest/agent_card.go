package gregalemanifest

// ADR-20261218143724 §2.1: an agent app's card, declared in gregale.yaml.
// Schemas are written as YAML (or TOML) and stored as JSON.
import (
	"encoding/json"
	"fmt"

	"github.com/onebox-faas/faas/pkg/agentcard"
	"github.com/onebox-faas/faas/pkg/api"
)

// AgentSpec is the agent block.
type AgentSpec struct {
	Card *AgentCardSpec `yaml:"card,omitempty" toml:"card,omitempty"`
}

// AgentCardSpec is agent.card.
type AgentCardSpec struct {
	Name        string           `yaml:"name" toml:"name"`
	Description string           `yaml:"description" toml:"description"`
	Skills      []AgentSkillSpec `yaml:"skills" toml:"skills"`
	Accepts     []string         `yaml:"accepts,omitempty" toml:"accepts,omitempty"`
}

// AgentSkillSpec is one skill of agent.card.
type AgentSkillSpec struct {
	ID          string           `yaml:"id" toml:"id"`
	Name        string           `yaml:"name,omitempty" toml:"name,omitempty"`
	Description string           `yaml:"description" toml:"description"`
	Tags        []string         `yaml:"tags,omitempty" toml:"tags,omitempty"`
	InputSchema any              `yaml:"input_schema,omitempty" toml:"input_schema,omitempty"`
	Output      *AgentOutputSpec `yaml:"output,omitempty" toml:"output,omitempty"`
	PriceCents  int64            `yaml:"price_cents,omitempty" toml:"price_cents,omitempty"`
}

// AgentOutputSpec is a skill's output contract.
type AgentOutputSpec struct {
	ResultSchema any      `yaml:"result_schema,omitempty" toml:"result_schema,omitempty"`
	Publications []string `yaml:"publications,omitempty" toml:"publications,omitempty"`
}

// AgentCard returns the declared card checked and encoded, or nil when the
// manifest declares none.
func (m *Manifest) AgentCard() ([]byte, error) {
	if m == nil || m.Agent == nil || m.Agent.Card == nil {
		return nil, nil
	}
	c := m.Agent.Card
	card := api.AgentCard{Name: c.Name, Description: c.Description, Accepts: c.Accepts, Skills: make([]api.AgentCardSkill, 0, len(c.Skills))}
	for i, s := range c.Skills {
		skill := api.AgentCardSkill{ID: s.ID, Name: s.Name, Description: s.Description, Tags: s.Tags, PriceCents: s.PriceCents}
		var err error
		if skill.InputSchema, err = schemaJSON(s.InputSchema); err != nil {
			return nil, fmt.Errorf("agent.card.skills[%d].input_schema: %w", i, err)
		}
		if s.Output != nil {
			skill.Output = &api.AgentSkillOutput{Publications: s.Output.Publications}
			if skill.Output.ResultSchema, err = schemaJSON(s.Output.ResultSchema); err != nil {
				return nil, fmt.Errorf("agent.card.skills[%d].output.result_schema: %w", i, err)
			}
		}
		card.Skills = append(card.Skills, skill)
	}
	return agentcard.Validate(card)
}

func schemaJSON(v any) (json.RawMessage, error) {
	if v == nil {
		return nil, nil
	}
	body, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("must be a JSON Schema object: %w", err)
	}
	return body, nil
}
