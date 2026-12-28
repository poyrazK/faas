package agentcard

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestHandoffContract(t *testing.T) {
	schema := json.RawMessage(`{"type": "object"}`)
	skill := &api.AgentCardSkill{ID: "review", Output: &api.AgentSkillOutput{ResultSchema: schema, Publications: []string{"report", "log"}}}
	bare := &api.AgentCardSkill{ID: "chat"}
	for _, tc := range []struct {
		name   string
		skill  *api.AgentCardSkill
		schema json.RawMessage
		files  []string
		want   []string
		ok     bool
	}{
		{"skill default", skill, nil, nil, []string{"report", "log"}, true},
		{"narrowed files", skill, nil, []string{"log"}, []string{"log"}, true},
		{"no files", skill, nil, []string{}, []string{}, true},
		{"same schema", skill, json.RawMessage(`{"type":"object"}`), nil, []string{"report", "log"}, true},
		{"widened files", skill, nil, []string{"secrets"}, nil, false},
		{"other schema", skill, json.RawMessage(`{"type":"string"}`), nil, nil, false},
		{"skill without output", bare, nil, []string{"report"}, nil, false},
		{"schema on bare skill", bare, schema, nil, nil, true},
		{"no skill", nil, schema, []string{"a.txt"}, []string{"a.txt"}, true},
		{"bad name", nil, nil, []string{"../x"}, nil, false},
		{"duplicate", nil, nil, []string{"a", "a"}, nil, false},
		{"too many", nil, nil, []string{"a", "b", "c", "d", "e"}, nil, false},
		{"bad schema", nil, json.RawMessage(`{"type":7}`), nil, nil, false},
	} {
		got, err := HandoffContract(tc.skill, tc.schema, tc.files)
		if (err == nil) != tc.ok || err != nil && !errors.Is(err, ErrContract) {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if tc.ok && tc.want != nil && len(got.Publications) != len(tc.want) {
			t.Fatalf("%s: %v", tc.name, got.Publications)
		}
	}
	if msg := CheckResult(json.RawMessage(`{"type":"object","required":["n"]}`), json.RawMessage(`{"m":1}`)); msg == "" {
		t.Fatal("missing property passed")
	}
	if msg := CheckResult(json.RawMessage(`{"type":"object"}`), json.RawMessage(`{"m":1}`)); msg != "" {
		t.Fatal(msg)
	}
}
