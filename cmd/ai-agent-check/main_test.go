package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckDarkAndRehearsal(t *testing.T) {
	t.Setenv("GREGALE_AI_AGENT_REHEARSALS", "")
	var out bytes.Buffer
	base := "../../examples/ai-agent-check/"
	args := []string{"check", base + "fixture.json", base + "traces.json"}
	dst := filepath.Join(t.TempDir(), "behavior.json")
	t.Setenv("GREGALE_TEST_BEHAVIOR_OUTPUT", dst)
	if err := run(args, &out); err == nil || out.Len() != 0 {
		t.Fatal("available without opt-in")
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("dark side effect")
	}
	t.Setenv("GREGALE_AI_AGENT_REHEARSALS", "true")
	if err := run(args, &out); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(dst)
	if err != nil || !strings.Contains(string(b), `"value":"passed"`) {
		t.Fatal(string(b), err)
	}
	args[2] = base + "duplicate.json"
	if err := run(args, &out); err == nil || !strings.Contains(out.String(), "duplicate_write") {
		t.Fatal(out.String(), err)
	}
}
