package agentcard

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func card() api.AgentCard {
	return api.AgentCard{Name: "Reviewer", Description: "Reviews diffs.", Accepts: []string{"handoffs"}, Skills: []api.AgentCardSkill{{
		ID: "review-diff", Description: "Review a diff.", Tags: []string{"PCI"},
		InputSchema: json.RawMessage(`{"type":"object","required":["diff"]}`),
		Output:      &api.AgentSkillOutput{ResultSchema: json.RawMessage(`{"type":"object"}`), Publications: []string{"report"}},
	}}}
}

func TestValidate(t *testing.T) {
	if _, err := Validate(card()); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*api.AgentCard){
		"no name":      func(c *api.AgentCard) { c.Name = " " },
		"no skills":    func(c *api.AgentCard) { c.Skills = nil },
		"bad id":       func(c *api.AgentCard) { c.Skills[0].ID = "Review" },
		"dup id":       func(c *api.AgentCard) { c.Skills = append(c.Skills, c.Skills[0]) },
		"accepts":      func(c *api.AgentCard) { c.Accepts = []string{"email"} },
		"bad schema":   func(c *api.AgentCard) { c.Skills[0].InputSchema = json.RawMessage(`{"type":7}`) },
		"empty output": func(c *api.AgentCard) { c.Skills[0].Output = &api.AgentSkillOutput{} },
		"bad name":     func(c *api.AgentCard) { c.Skills[0].Output.Publications = []string{"../x"} },
		"price":        func(c *api.AgentCard) { c.Skills[0].PriceCents = -1 },
		"too big":      func(c *api.AgentCard) { c.Description = strings.Repeat("x", api.AgentCardDescriptionMaxBytes+1) },
	}
	for name, mutate := range cases {
		c := card()
		mutate(&c)
		if _, err := Validate(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCheckInputSearchAndA2A(t *testing.T) {
	c := card()
	s, ok := Skill(c, "review-diff")
	if !ok {
		t.Fatal("skill")
	}
	if err := CheckInput(s, json.RawMessage(`{"diff":"+1"}`)); err != nil {
		t.Fatal(err)
	}
	if err := CheckInput(s, nil); err == nil {
		t.Fatal("missing required diff accepted")
	}
	if !strings.Contains(Search(c), "pci") {
		t.Fatal("search is lowercase and includes tags")
	}
	body, err := json.Marshal(A2A(c, "dep"))
	if err != nil || !strings.Contains(string(body), `"uri":"`+ExtensionURI+`"`) || !strings.Contains(string(body), `"name":"review-diff"`) {
		t.Fatalf("a2a: %s %v", body, err)
	}
}
