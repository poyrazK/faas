package agents

// adr: 20261224201500 — memory needs recorded content and a model of the
// version's own.

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestMemoryNeedsContentAndAModel(t *testing.T) {
	one := map[string]string{"openai": "i-1"}
	two := map[string]string{"openai": "i-1", "anthropic": "i-2"}
	for _, tc := range []struct {
		name         string
		in           *api.AgentMemory
		record       bool
		integrations map[string]string
		want         string // provider, or empty for a refusal
	}{
		{"only provider is implied", &api.AgentMemory{Model: "m"}, true, one, "openai"},
		{"named provider", &api.AgentMemory{Model: "m", Provider: "anthropic"}, true, two, "anthropic"},
		{"ambiguous provider", &api.AgentMemory{Model: "m"}, true, two, ""},
		{"unknown provider", &api.AgentMemory{Model: "m", Provider: "gemini"}, true, one, ""},
		{"no recorded content", &api.AgentMemory{Model: "m"}, false, one, ""},
		{"no integration", &api.AgentMemory{Model: "m"}, true, nil, ""},
		{"no model", &api.AgentMemory{}, true, one, ""},
	} {
		got, prob := validMemory(tc.in, tc.record, tc.integrations)
		if (prob == nil) != (tc.want != "") || (prob == nil && got.Provider != tc.want) {
			t.Errorf("%s: %+v %v", tc.name, got, prob)
		}
	}
	if got, prob := validMemory(nil, false, nil); got != nil || prob != nil {
		t.Errorf("no memory: %+v %v", got, prob)
	}
}
