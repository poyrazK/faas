package agentd

// adr: 20261224213000 — amendment 6: a turn is told where its files are, and
// may spend what its conversation has left.

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestConversationFilesNote(t *testing.T) {
	claim := agentstore.Claim{}
	if got := conversationFilesNote(claim); got != "" {
		t.Errorf("without files: %q", got)
	}
	claim.ConversationFiles = []agentstore.ConversationFile{{Seq: 3, Current: true, Name: `a".pdf`}, {Seq: 1, Name: "b.txt"}}
	want := "Files the user sent with this message: [\"/input/files/3/a\\\".pdf\"]" +
		"\n\nFiles the user sent earlier in this conversation: [\"/input/files/1/b.txt\"]"
	if got := conversationFilesNote(claim); got != want {
		t.Errorf("note = %q", got)
	}
	claim.ConversationFiles = claim.ConversationFiles[1:]
	if got := conversationFilesNote(claim); got != "Files the user sent earlier in this conversation: [\"/input/files/1/b.txt\"]" {
		t.Errorf("a message without files: %q", got)
	}
}

func TestTurnBudget(t *testing.T) {
	own := agentstore.Claim{Plan: "pro", AIBudgetMillicents: 500}
	for name, tc := range map[string]struct{ mission, conversation, want int64 }{
		"its own":          {0, 0, 500},
		"the conversation": {0, 20, 20},
		"more left":        {0, 900, 500},
		"the mission":      {10, 20, 10},
		"the lower of two": {30, 20, 20},
	} {
		claim := own
		claim.MissionBudgetMillicents, claim.ConversationBudgetMillicents = tc.mission, tc.conversation
		if got := aiBudget(claim); got != tc.want {
			t.Errorf("%s: %d, want %d", name, got, tc.want)
		}
	}
}

// A long list of files must not push a prompt over the longest argument.
func TestFilesNoteNeverFailsATurn(t *testing.T) {
	message := strings.Repeat("m", api.AgentRunPromptMaxBytes)
	for name, harness := range map[string]agentstore.Harness{"preset": {Preset: "claude-code"}, "own command": {Preset: "claude-code", Run: []string{"agent", "{prompt}"}}} {
		for _, template := range []int{100, api.AgentPromptTemplateMaxBytes - 30, api.AgentPromptTemplateMaxBytes - 2} {
			claim := agentstore.Claim{RunID: "run-1", Plan: "pro", TimeoutSec: 600, Harness: harness, Template: strings.Repeat("t", template), Prompt: &message}
			for i := range api.AgentConversationTurnFilesMax {
				claim.ConversationFiles = append(claim.ConversationFiles, agentstore.ConversationFile{Seq: int64(i + 1), Name: strings.Repeat("n", 200)})
			}
			_, req, err := prepare(claim)
			if err != nil {
				t.Errorf("%s, template of %d: %v", name, template, err)
				continue
			}
			if template == 100 && !strings.Contains(strings.Join(req.Command, " "), "/input/files/40/") {
				t.Errorf("%s: the files are not named", name)
			}
		}
	}
}
