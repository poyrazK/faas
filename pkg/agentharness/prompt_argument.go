package agentharness

import (
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// promptArgMaxBytes is the longest prompt argument: the largest template and
// prompt a run may have, less the NUL that Linux counts toward its limit for
// one argument (128 KiB).
const promptArgMaxBytes = api.AgentPromptTemplateMaxBytes + api.AgentRunPromptMaxBytes - 1

// longPrompt stands in for a prompt that its notes would push over the limit.
const longPrompt = "Read all of /input/prompt.txt before you start: it holds your instructions."

// PromptArgument is a preset run's prompt argument: the prompt and the notes
// Gregale adds to it. The whole prompt is also in /input/prompt.txt.
func PromptArgument(prompt string, notes ...string) string {
	if len(notes) == 0 {
		return prompt
	}
	tail := "\n\n" + strings.Join(notes, "\n\n")
	if len(prompt) <= promptArgMaxBytes+1 && len(prompt)+len(tail) > promptArgMaxBytes {
		prompt = longPrompt
	}
	return prompt + tail
}
