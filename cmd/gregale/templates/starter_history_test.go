package templates

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

// TestWebAgentHistory — a version missing from the history looks like the
// developer's own change to `gregale agent update`, which then refuses it.
func TestWebAgentHistory(t *testing.T) {
	files, err := WebAgentFiles()
	if err != nil {
		t.Fatal(err)
	}
	history := map[string][]string{}
	if err := json.Unmarshal(webAgentHistory, &history); err != nil {
		t.Fatal(err)
	}
	missing := false
	for _, f := range files {
		if print := Fingerprint(f.Content); !slices.Contains(f.known, print) {
			history[f.Path] = append(history[f.Path], print)
			missing = true
			t.Logf("%s is not in the history", f.Path)
		}
	}
	if !missing {
		return
	}
	if os.Getenv("UPDATE_STARTER_HISTORY") == "" {
		t.Fatal("the web-agent starter changed: run UPDATE_STARTER_HISTORY=1 go test ./cmd/gregale/templates -run TestWebAgentHistory")
	}
	out, err := json.MarshalIndent(history, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("web_agent_history.json", append(out, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestStarterFileShipped(t *testing.T) {
	f := StarterFile{Path: "a.js", Content: []byte("new\n"), known: []string{Fingerprint([]byte("old\n"))}}
	for _, tt := range []struct {
		content          string
		current, shipped bool
	}{
		{"new\n", true, true}, {"new\r\n", true, true}, {"old\n", false, true}, {"old\r\n", false, true}, {"mine\n", false, false},
	} {
		if got := f.Current([]byte(tt.content)); got != tt.current {
			t.Errorf("Current(%q) = %t", tt.content, got)
		}
		if got := f.Shipped([]byte(tt.content)); got != tt.shipped {
			t.Errorf("Shipped(%q) = %t", tt.content, got)
		}
	}
}
