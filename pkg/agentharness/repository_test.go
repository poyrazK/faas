package agentharness

import (
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentpresets"
)

func TestWirePermissions(t *testing.T) {
	for _, preset := range agentpresets.All() {
		for _, command := range [][]string{preset.Run, preset.Continue} {
			env := map[string]string{}
			got := WirePermissions(env, command, preset, true)
			if len(got) == len(command) && len(env) == 0 {
				t.Errorf("%s: no permissions for %q", preset.Name, command)
			}
			if got[0] != command[0] || !slices.Equal(got[len(got)-len(command)+1:], command[1:]) {
				t.Errorf("%s: %q lost part of %q", preset.Name, got, command)
			}
			// A variadic flag would take a following positional argument.
			if preset.Name == "claude-code" && !strings.HasPrefix(command[1], "-") {
				t.Errorf("claude-code: %q starts with a positional argument", command)
			}
		}
		env, own := map[string]string{}, []string{preset.Run[0], "mine"}
		if got := WirePermissions(env, own, preset, false); !slices.Equal(got, own) || len(env) != 0 {
			t.Errorf("%s: a seller's command became %q %v", preset.Name, got, env)
		}
	}
}

func TestStartInRepositoryKeepsArguments(t *testing.T) {
	command := []string{"codex", "exec", `$(touch /tmp/x) "quoted"`}
	got := StartInRepository(command)
	if got[0] != "sh" || !slices.Equal(got[len(got)-3:], command) || strings.Contains(got[2], "touch") {
		t.Errorf("%q", got)
	}
}
