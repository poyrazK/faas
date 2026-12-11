// adr: 20261124075005 amendment 26
package mcpmanagement

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// TestDesktopEvalNoChooseFile: the no-choose-file variant neither lists nor
// runs choose_file (ADR-20261124075005 amendment 26); the tree variant runs
// it as gregale-desktop choose-file.
func TestDesktopEvalNoChooseFile(t *testing.T) {
	fake := &fakeEvalDesktop{}
	cs := connectDesktopEvalOpts(t, DesktopEvalOptions{Exec: fake.exec})
	choose := map[string]any{"sandbox_id": "gde-1", "action": "choose_file", "target": "~/a.pdf", "screenshot": false}
	if res, text := evalCall(t, cs, "gregale_act_sandbox_desktop", choose); res.IsError {
		t.Fatalf("choose_file: %s", text)
	}
	if want := []string{"choose-file", "--", "~/a.pdf"}; !slices.ContainsFunc(fake.runs, func(r []string) bool { return slices.Equal(r, want) }) {
		t.Fatalf("runs = %v", fake.runs)
	}
	fake = &fakeEvalDesktop{}
	cs = connectDesktopEvalOpts(t, DesktopEvalOptions{Exec: fake.exec, NoChooseFile: true})
	list, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Tools {
		raw, _ := json.Marshal(tool.InputSchema)
		if strings.Contains(string(raw)+tool.Description, "choose_file") {
			t.Errorf("%s offers choose_file: %s %s", tool.Name, tool.Description, raw)
		}
	}
	if res, _ := evalCall(t, cs, "gregale_act_sandbox_desktop", choose); !res.IsError {
		t.Fatal("no-choose-file variant ran choose_file")
	}
	steps := map[string]any{"sandbox_id": "gde-1", "action": "steps", "screenshot": false,
		"steps": []any{map[string]any{"action": "choose_file", "target": "~/a.pdf"}}}
	if res, _ := evalCall(t, cs, "gregale_act_sandbox_desktop", steps); !res.IsError {
		t.Fatal("no-choose-file variant ran choose_file as a step")
	}
	if len(fake.runs) != 0 {
		t.Fatalf("runs = %v", fake.runs)
	}
}
