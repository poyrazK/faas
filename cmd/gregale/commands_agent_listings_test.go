package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func captureAgentListings(t *testing.T, asJSON bool, run func() int) string {
	t.Helper()
	var out bytes.Buffer
	oldOut, oldJSON := osStdout, jsonOutput
	osStdout, jsonOutput = &out, asJSON
	defer func() { osStdout, jsonOutput = oldOut, oldJSON }()
	if code := run(); code != 0 {
		t.Fatalf("exit %d", code)
	}
	return out.String()
}

// `agent listing list --json` has one shape for any number of listings.
func TestAgentListingListJSONShape(t *testing.T) {
	for n := range 3 {
		items := make([]api.AgentListing, n)
		var got struct{ Items *[]api.AgentListing }
		text := captureAgentListings(t, true, func() int { return printAgentListings("list", items) })
		if err := json.Unmarshal([]byte(text), &got); err != nil || got.Items == nil || len(*got.Items) != n {
			t.Errorf("%d listings: %v %s", n, err, text)
		}
	}
}

// Held offers carry another account's text: it cannot send terminal escapes.
func TestAgentHeldHandoffsTerminalSafe(t *testing.T) {
	held := []api.AgentHeldHandoff{{ID: "h\x1b[2J", From: "a\x1b[31m", Agent: "b\x1b]0;x\x07", Skill: "c\x9b2J", Holds: []string{"caller\x1b[1A"}, Task: "Review\n\x1b[2Kthe NDA\r"}}
	text := captureAgentListings(t, false, func() int { return printAgentHeldHandoffs(held, "none") })
	if strings.ContainsAny(text, "\x1b\x07\x9b\r") || strings.Count(text, "\n") != 2 || !strings.Contains(text, "NDA") {
		t.Fatalf("unsafe output: %q", text)
	}
}
