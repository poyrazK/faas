// Package agentcard checks hosted agent cards (ADR-20261218143724 §2.1) and
// renders them for the directory and as A2A agent cards. Schemas compile
// with the Run validator, so a card that deploys can be enforced.
package agentcard

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executioncontract"
	"github.com/onebox-faas/faas/pkg/executionworkflow"
)

var (
	skillID    = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	outputName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	// Accepts are the ways an agent takes work.
	Accepts = []string{"handoffs", "a2a"}
)

func text(field, v string, max int, required bool) error {
	switch {
	case required && strings.TrimSpace(v) == "":
		return fmt.Errorf("%s is required", field)
	case len(v) > max:
		return fmt.Errorf("%s is %d bytes; at most %d", field, len(v), max)
	case !utf8.ValidString(v) || strings.ContainsRune(v, 0):
		return fmt.Errorf("%s must be text", field)
	}
	return nil
}

// Validate checks a card and returns it encoded, the form stored with the
// deployment.
func Validate(c api.AgentCard) ([]byte, error) {
	if err := text("agent.card.name", c.Name, api.AgentCardNameMaxBytes, true); err != nil {
		return nil, err
	}
	if err := text("agent.card.description", c.Description, api.AgentCardDescriptionMaxBytes, true); err != nil {
		return nil, err
	}
	for _, a := range c.Accepts {
		if !slices.Contains(Accepts, a) {
			return nil, fmt.Errorf("agent.card.accepts: unknown %q; use %s", a, strings.Join(Accepts, ", "))
		}
	}
	if len(c.Skills) == 0 || len(c.Skills) > api.AgentCardMaxSkills {
		return nil, fmt.Errorf("agent.card.skills must list 1-%d skills", api.AgentCardMaxSkills)
	}
	seen := map[string]bool{}
	for i, s := range c.Skills {
		field := fmt.Sprintf("agent.card.skills[%d]", i)
		if len(s.ID) > api.AgentSkillIDMaxBytes || !skillID.MatchString(s.ID) {
			return nil, fmt.Errorf("%s.id must be lowercase letters, digits and '-', starting with a letter, up to %d bytes", field, api.AgentSkillIDMaxBytes)
		}
		if seen[s.ID] {
			return nil, fmt.Errorf("%s.id %q is declared twice", field, s.ID)
		}
		seen[s.ID] = true
		if err := validateSkill(field, s); err != nil {
			return nil, err
		}
	}
	body, err := json.Marshal(c)
	if err != nil {
		return nil, fmt.Errorf("agent.card: %w", err)
	}
	if len(body) > api.AgentCardMaxBytes {
		return nil, fmt.Errorf("agent.card is %d bytes encoded; at most %d", len(body), api.AgentCardMaxBytes)
	}
	return body, nil
}

func validateSkill(field string, s api.AgentCardSkill) error {
	if err := text(field+".name", s.Name, api.AgentCardNameMaxBytes, false); err != nil {
		return err
	}
	if err := text(field+".description", s.Description, api.AgentCardDescriptionMaxBytes, true); err != nil {
		return err
	}
	if len(s.Tags) > api.AgentSkillTagsMax {
		return fmt.Errorf("%s.tags lists at most %d tags", field, api.AgentSkillTagsMax)
	}
	for _, t := range s.Tags {
		if err := text(field+".tags", t, api.AgentSkillTagMaxBytes, true); err != nil {
			return err
		}
	}
	if s.PriceCents < 0 || s.PriceCents > api.AgentSkillMaxPriceCents {
		return fmt.Errorf("%s.price_cents must be 0-%d", field, api.AgentSkillMaxPriceCents)
	}
	if len(s.InputSchema) > 0 {
		if _, err := executioncontract.Compile(s.InputSchema); err != nil {
			return fmt.Errorf("%s.input_schema: %w", field, err)
		}
	}
	if s.Output == nil {
		return nil
	}
	if len(s.Output.ResultSchema) == 0 && len(s.Output.Publications) == 0 {
		return fmt.Errorf("%s.output needs result_schema, publications or both", field)
	}
	if len(s.Output.ResultSchema) > 0 {
		if len(s.Output.ResultSchema) > api.AgentWorkSchemaBytes {
			return fmt.Errorf("%s.output.result_schema is over %d bytes", field, api.AgentWorkSchemaBytes)
		}
		if _, err := executioncontract.Compile(s.Output.ResultSchema); err != nil {
			return fmt.Errorf("%s.output.result_schema: %w", field, err)
		}
	}
	if len(s.Output.Publications) > api.AgentWorkMaxPublications {
		return fmt.Errorf("%s.output.publications names at most %d files", field, api.AgentWorkMaxPublications)
	}
	for _, name := range s.Output.Publications {
		if len(name) > api.AgentWorkOutputNameBytes || !outputName.MatchString(name) {
			return fmt.Errorf("%s.output.publications: %q is not a valid output name", field, name)
		}
	}
	return nil
}

// Search is the lowercase text the directory matches a query against: the
// card's name, description, and each skill's id, name, description and tags.
func Search(c api.AgentCard) string {
	parts := []string{c.Name, c.Description}
	for _, s := range c.Skills {
		parts = append(parts, s.ID, s.Name, s.Description, strings.Join(s.Tags, " "))
	}
	return strings.ToLower(strings.Join(parts, "\n"))
}

// Decode reads a stored card.
func Decode(body []byte) (api.AgentCard, error) {
	var c api.AgentCard
	if err := json.Unmarshal(body, &c); err != nil {
		return c, fmt.Errorf("agent card: %w", err)
	}
	return c, nil
}

// Skill finds a skill by ID.
func Skill(c api.AgentCard, id string) (api.AgentCardSkill, bool) {
	i := slices.IndexFunc(c.Skills, func(s api.AgentCardSkill) bool { return s.ID == id })
	if i < 0 {
		return api.AgentCardSkill{}, false
	}
	return c.Skills[i], true
}

// ErrInput is a handoff context that does not match the skill's input
// schema.
var ErrInput = errors.New("the handoff context does not match the skill's input_schema")

// CheckInput validates a handoff's context object against the skill's
// input schema. A skill without one accepts any context.
func CheckInput(s api.AgentCardSkill, context json.RawMessage) error {
	if len(s.InputSchema) == 0 {
		return nil
	}
	schema, err := executioncontract.Compile(s.InputSchema)
	if err != nil {
		return fmt.Errorf("skill %s input_schema: %w", s.ID, err)
	}
	if len(context) == 0 {
		context = json.RawMessage("{}")
	}
	if msg := executionworkflow.ValidateResult(context, schema); msg != "" {
		return fmt.Errorf("%w: %s", ErrInput, msg)
	}
	return nil
}

// ExtensionURI names the A2A extension that carries Gregale's skill fields.
const ExtensionURI = "https://gregale.dev/a2a/extensions/agent-skills/v1"

// A2A renders the card in the A2A AgentCard data model. Gregale's fields
// (input_schema, output, price_cents) ride in the declared extension, keyed
// by skill ID. The service URL arrives with A2A serving (slice 5).
func A2A(c api.AgentCard, version string) map[string]any {
	skills := make([]map[string]any, 0, len(c.Skills))
	ext := map[string]any{}
	for _, s := range c.Skills {
		skill := map[string]any{"id": s.ID, "name": s.Name, "description": s.Description, "tags": s.Tags}
		if s.Name == "" {
			skill["name"] = s.ID
		}
		if s.Tags == nil {
			skill["tags"] = []string{}
		}
		skills = append(skills, skill)
		fields := map[string]any{}
		if len(s.InputSchema) > 0 {
			fields["input_schema"] = s.InputSchema
		}
		if s.Output != nil {
			fields["output"] = s.Output
		}
		if s.PriceCents > 0 {
			fields["price_cents"] = s.PriceCents
		}
		if len(fields) > 0 {
			ext[s.ID] = fields
		}
	}
	return map[string]any{
		"name": c.Name, "description": c.Description, "version": version,
		"defaultInputModes": []string{"application/json", "text/plain"}, "defaultOutputModes": []string{"application/json", "text/plain"},
		"capabilities": map[string]any{"extensions": []map[string]any{{"uri": ExtensionURI, "required": false, "params": map[string]any{"skills": ext}}}},
		"skills":       skills,
	}
}
