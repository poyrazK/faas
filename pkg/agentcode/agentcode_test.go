package agentcode

import (
	"strings"
	"testing"
)

func TestValidFile(t *testing.T) {
	for _, file := range []string{"agent.ts", "agents/support.ts", "a/b.mjs"} {
		if err := ValidFile(file); err != nil {
			t.Errorf("%s: %v", file, err)
		}
	}
	for _, file := range []string{"", "/agent.ts", "../agent.ts", "./agent.ts", "a/../agent.ts", "agent.py", "agents", "a\\b.ts", "a\n.ts"} {
		if ValidFile(file) == nil {
			t.Errorf("%q was accepted", file)
		}
	}
}

func TestEntryQuotesTheFile(t *testing.T) {
	entry := Entry(`agents/it"s.ts`)
	if !strings.HasPrefix(entry, `import agent from "./agents/it\"s.ts";`+"\n") || !strings.Contains(entry, "hostAgent(agent);") {
		t.Fatalf("entry = %s", entry)
	}
}
