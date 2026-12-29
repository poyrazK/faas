package agentcontent

import (
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// Question checks what an agent asks its user (ADR-20261224213000 amendment
// 5), and returns it redacted. Its error is worded for the agent.
func Question(q api.AgentConversationQuestion) (api.AgentConversationQuestion, error) {
	text := strings.TrimSpace(q.Text)
	if text == "" || len(text) > api.AgentConversationQuestionMaxBytes {
		return q, fmt.Errorf("question must be 1 to %d bytes of text", api.AgentConversationQuestionMaxBytes)
	}
	if n := len(q.Choices); n == 1 || n > api.AgentConversationChoicesMax {
		return q, fmt.Errorf("give 2 to %d choices, or none", api.AgentConversationChoicesMax)
	}
	out := api.AgentConversationQuestion{Text: cleanWithin(text, api.AgentConversationQuestionMaxBytes)}
	for _, choice := range q.Choices {
		choice = strings.Join(strings.Fields(choice), " ")
		if choice == "" || len(choice) > api.AgentConversationChoiceMaxBytes {
			return q, fmt.Errorf("a choice must be 1 to %d bytes of text", api.AgentConversationChoiceMaxBytes)
		}
		out.Choices = append(out.Choices, cleanWithin(choice, api.AgentConversationChoiceMaxBytes))
	}
	return out, nil
}

// cleanWithin redacts text; what replaces a secret may be longer than it.
func cleanWithin(text string, limit int) string { return safetext.Truncate(Clean(text), limit) }
