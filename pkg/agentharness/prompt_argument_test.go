package agentharness

import (
	"strings"
	"testing"
)

func TestPromptArgument(t *testing.T) {
	if got := PromptArgument("go"); got != "go" {
		t.Errorf("without notes: %q", got)
	}
	if got := PromptArgument("go", "one", "two"); got != "go\n\none\n\ntwo" {
		t.Errorf("with notes: %q", got)
	}
	fits := strings.Repeat("p", promptArgMaxBytes-len("\n\nnote"))
	if got := PromptArgument(fits, "note"); got != fits+"\n\nnote" || len(got) != promptArgMaxBytes {
		t.Errorf("a prompt that just fits became %d bytes", len(got))
	}
	// The longest prompt a run may have still starts, and keeps its notes.
	for _, prompt := range []string{fits + "p", strings.Repeat("p", 128<<10)} {
		if got := PromptArgument(prompt, "note"); got != longPrompt+"\n\nnote" {
			t.Errorf("a %d byte prompt became %d bytes", len(prompt), len(got))
		}
	}
	// One over the limit is still refused, not replaced.
	if over := strings.Repeat("p", 128<<10+1); !strings.HasPrefix(PromptArgument(over, "note"), over) {
		t.Error("a prompt over the limit was replaced")
	}
}
