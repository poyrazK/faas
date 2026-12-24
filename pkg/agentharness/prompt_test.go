package agentharness

import (
	"encoding/json"
	"testing"
)

func TestRenderPrompt(t *testing.T) {
	prompt := "be brief"
	inputs := json.RawMessage(`{"title":"PR 7","n":3,"labels":["a"]}`)
	for _, tc := range []struct {
		template string
		prompt   *string
		want     string
	}{
		{"Triage {{inputs.title}}: {{prompt}}", &prompt, "Triage PR 7: be brief"},
		{"{{ event.title }} has {{inputs.n}} files, {{inputs.labels}}", nil, "PR 7 has 3 files, [\"a\"]"},
		{"Missing {{inputs.nope}}.", nil, "Missing ."},
		{"No placeholder", &prompt, "No placeholder\n\nbe brief"},
		{"{{other}} stays", nil, "{{other}} stays"},
	} {
		if got := RenderPrompt(tc.template, tc.prompt, inputs); got != tc.want {
			t.Errorf("%q: %q, want %q", tc.template, got, tc.want)
		}
	}
}
