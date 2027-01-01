package agentcontent_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentcontent"
	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261224213000 amendment 5 — a question is short, and redacted like
// every reply.
func TestQuestion(t *testing.T) {
	got, err := agentcontent.Question(api.AgentConversationQuestion{Text: " Is " + awsKey + " yours? ", Choices: []string{"Yes,\n mine", "No"}})
	if err != nil || strings.Contains(got.Text, awsKey) || !strings.HasPrefix(got.Text, "Is ") || strings.Join(got.Choices, "|") != "Yes, mine|No" {
		t.Fatalf("%+v %v", got, err)
	}
	for name, q := range map[string]api.AgentConversationQuestion{
		"nothing asked":   {Text: " "},
		"a long question": {Text: strings.Repeat("a", api.AgentConversationQuestionMaxBytes+1)},
		"one choice":      {Text: "?", Choices: []string{"a"}},
		"many choices":    {Text: "?", Choices: strings.Split(strings.Repeat("a", api.AgentConversationChoicesMax+1), "")},
		"an empty choice": {Text: "?", Choices: []string{"a", " "}},
		"a long choice":   {Text: "?", Choices: []string{"a", strings.Repeat("b", api.AgentConversationChoiceMaxBytes+1)}},
	} {
		if _, err := agentcontent.Question(q); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
