// adr: 20261224162000

package agentfanout_test

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/agentfanout"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestFeedbackIsForEscalations(t *testing.T) {
	for _, tc := range []struct {
		f    api.AgentFanout
		want bool
	}{
		{api.AgentFanout{Pick: "escalate"}, true},
		{api.AgentFanout{Pick: "escalate", Retry: "feedback"}, true},
		{api.AgentFanout{Pick: "escalate", Retry: "fresh"}, false},
		{api.AgentFanout{Pick: "cheapest"}, false},
	} {
		if got := agentfanout.Feedback(tc.f); got != tc.want {
			t.Errorf("%+v: %v", tc.f, got)
		}
	}
}

func TestFeedbackFiles(t *testing.T) {
	most := api.AgentFanoutFeedbackFileMaxBytes
	files := map[string]string{}
	for _, f := range agentfanout.FeedbackFiles([]agentfanout.EarlierTry{
		{Ordinal: 1, Reason: "the test command exited with code 1", Result: json.RawMessage(`{"ok":true}`), TestCommand: "npm test",
			TestOutput: strings.Repeat("é", most) + "FAIL"},
		{Ordinal: 2, Reason: "the run did not succeed: timed_out", Detail: "stopped after 60 s", Result: json.RawMessage(`"` + strings.Repeat("x", most) + `"`), RunOutput: "still working"},
	}) {
		files[f.Path] = string(f.Content)
	}
	output := files["earlier-tries/1/test-output.txt"]
	if len(output) > most || !utf8.ValidString(output) || !strings.HasSuffix(output, "éFAIL") {
		t.Errorf("a long output has %d bytes", len(output))
	}
	delete(files, "earlier-tries/1/test-output.txt")
	want := map[string]string{
		"earlier-tries/1/why.txt": "the test command exited with code 1\n", "earlier-tries/1/result.json": `{"ok":true}`, "earlier-tries/1/test-command.txt": "npm test",
		"earlier-tries/2/why.txt": "the run did not succeed: timed_out\nstopped after 60 s\n", "earlier-tries/2/run-output.txt": "still working",
	}
	for path, content := range want {
		if files[path] != content {
			t.Errorf("%s is %q", path, files[path])
		}
	}
	if len(files) != len(want) {
		t.Errorf("%d files, want %d", len(files), len(want))
	}
}

// A run's flags keep its agent's retry, but not when they pick another rule.
func TestExtendKeepsRetryOfAnEscalation(t *testing.T) {
	own := &api.AgentFanout{Count: 2, Pick: "escalate", Retry: "fresh"}
	if f := agentfanout.Extend(api.AgentFanout{Extend: true, Count: 3}, own); f.Retry != "fresh" {
		t.Errorf("kept %q", f.Retry)
	}
	if f := agentfanout.Extend(api.AgentFanout{Extend: true, Pick: "first"}, own); f.Retry != "" {
		t.Errorf("first with retry %q", f.Retry)
	}
}

// The newest tries stay when not all fit, and none is no reason to fail.
func TestFitTriesDropsTheOldest(t *testing.T) {
	tries := []agentfanout.EarlierTry{{Ordinal: 1, Reason: "a", RunOutput: strings.Repeat("x", 100)}, {Ordinal: 2, Reason: "b", RunOutput: strings.Repeat("x", 100)}}
	for _, tc := range []struct{ files, bytes, want int }{{9, 999, 2}, {3, 999, 1}, {9, 150, 1}, {9, 50, 0}, {-1, 999, 0}} {
		got := agentfanout.FitTries(tries, tc.files, tc.bytes)
		if len(got) != tc.want || tc.want == 1 && got[0].Ordinal != 2 {
			t.Errorf("%d files of %d bytes: %+v", tc.files, tc.bytes, got)
		}
	}
	if note := agentfanout.FeedbackNote(nil); note != "" {
		t.Errorf("a note without tries: %q", note)
	}
	if note := agentfanout.FeedbackNote(tries); !strings.Contains(note, "/input/earlier-tries/1, /input/earlier-tries/2.") {
		t.Errorf("note %q", note)
	}
}
