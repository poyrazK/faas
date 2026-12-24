package agentharness

import (
	"encoding/json"
	"regexp"
	"strings"
)

var placeholder = regexp.MustCompile(`\{\{\s*(prompt|(?:inputs|event)\.[A-Za-z0-9_]+)\s*\}\}`)

// RenderPrompt fills {{prompt}} with the run's prompt and {{inputs.KEY}} or
// {{event.KEY}} with an input: a string as is, anything else as JSON, a
// missing key as nothing. A run prompt the template never places is
// appended after a blank line.
func RenderPrompt(template string, prompt *string, inputs json.RawMessage) string {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(inputs, &fields)
	placedPrompt := false
	out := placeholder.ReplaceAllStringFunc(template, func(match string) string {
		name := strings.TrimSpace(match[2 : len(match)-2])
		if name == "prompt" {
			placedPrompt = true
			if prompt == nil {
				return ""
			}
			return *prompt
		}
		_, key, _ := strings.Cut(name, ".")
		raw, ok := fields[key]
		if !ok {
			return ""
		}
		var text string
		if json.Unmarshal(raw, &text) == nil {
			return text
		}
		return string(raw)
	})
	if !placedPrompt && prompt != nil && *prompt != "" {
		out += "\n\n" + *prompt
	}
	return out
}
