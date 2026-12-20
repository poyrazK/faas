package outbound

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// Only normalized text crosses providers. A recorded tool result may be
// supplied as plain text, but never forward tool declarations or executable
// references, file handles, system IDs, or provider-side conversation state.
func ComparisonMessages(path string, raw []byte) ([]api.AIComparisonMessage, string) {
	return textMessages(path, raw, api.AIComparisonMaxText)
}

// textMessages applies the comparison text rules. maxText bounds the
// normalized text; zero leaves size to the caller's own body limit.
func textMessages(path string, raw []byte, maxText int) ([]api.AIComparisonMessage, string) {
	var root map[string]any
	if json.Unmarshal(raw, &root) != nil {
		return nil, "invalid_json"
	}
	for _, key := range []string{"tools", "tool_choice", "functions", "function_call", "toolConfig", "previous_response_id", "conversation", "cachedContent", "attachments", "audio"} {
		if root[key] != nil {
			return nil, "tools_or_state"
		}
	}
	var messages []api.AIComparisonMessage
	add := func(role string, content any) bool {
		if role == "model" {
			role = "assistant"
		}
		switch role {
		case "user", "assistant", "system", "developer":
		default:
			return false
		}
		text, ok := content.(string)
		if !ok {
			parts, valid := content.([]any)
			if !valid {
				return false
			}
			for _, part := range parts {
				m, valid := part.(map[string]any)
				if !valid {
					return false
				}
				if m["type"] != nil && m["type"] != "text" && m["type"] != "input_text" && m["type"] != "output_text" {
					return false
				}
				t, valid := m["text"].(string)
				if !valid || m["thought"] == true {
					return false
				}
				text += t
			}
		}
		if strings.TrimSpace(text) == "" || strings.ContainsRune(text, 0) {
			return false
		}
		messages = append(messages, api.AIComparisonMessage{Role: role, Content: text})
		return true
	}
	var turns any
	switch {
	case strings.HasSuffix(path, "/chat/completions"):
		turns = root["messages"]
	case strings.HasSuffix(path, "/messages"):
		if root["system"] != nil && !add("system", root["system"]) {
			return nil, "unsupported_system"
		}
		turns = root["messages"]
	case strings.HasSuffix(path, "/responses"):
		if root["instructions"] != nil && !add("system", root["instructions"]) {
			return nil, "unsupported_system"
		}
		turns = root["input"]
		if text, ok := turns.(string); ok {
			turns = []any{map[string]any{"role": "user", "content": text}}
		}
	case strings.Contains(path, ":generateContent") || strings.Contains(path, ":streamGenerateContent"):
		sys := root["systemInstruction"]
		if sys == nil {
			sys = root["system_instruction"]
		}
		if sys != nil {
			m, ok := sys.(map[string]any)
			if !ok || !add("system", m["parts"]) {
				return nil, "unsupported_system"
			}
		}
		turns = root["contents"]
	default:
		return nil, "unsupported_endpoint"
	}
	items, ok := turns.([]any)
	if !ok || len(items) == 0 {
		return nil, "no_text"
	}
	for _, v := range items {
		m, ok := v.(map[string]any)
		if !ok || m["tool_calls"] != nil || m["function_call"] != nil {
			return nil, "tools_or_media"
		}
		role, _ := m["role"].(string)
		content := m["content"]
		if m["parts"] != nil {
			content = m["parts"]
			if role == "" {
				role = "user"
			}
		}
		if !add(role, content) {
			return nil, "tools_or_media"
		}
	}
	if maxText > 0 {
		if encoded, _ := json.Marshal(messages); len(encoded) > maxText {
			return nil, "too_large"
		}
	}
	return messages, ""
}

func ComparisonRecorded(body []byte, contentType string) string {
	if contentType == "" {
		contentType = "application/json"
	}
	return redactedOutputText(body, contentType)
}

// Estimate against the customer's effective price list and the same output
// limit that the runner sends. The admission path rechecks actual reservations.
func ComparisonEstimate(target api.AIComparisonTarget, prices []api.OutboundAIPriceEntry, cases []api.AIComparisonCase, judge bool) (int64, bool) {
	integration := Integration{AIProvider: target.Provider, AIPrices: ResolveAIPrices(prices)}
	if _, ok := aiPriceFor(integration, target.Model); !ok {
		return 0, false
	}
	var total int64
	for _, c := range cases {
		body, _ := json.Marshal(c.Messages)
		tokens := int64(len(body))/api.OutboundAIReserveBytesPerToken + 1
		output := int64(api.AIComparisonOutputTokens)
		if judge {
			tokens += 2*output + int64(len(judgePrompt))
			output = judgeMaxOutputTokens
		}
		cost := aiCallCostMillicents(integration, AIUsage{Known: true, Model: target.Model, InputTokens: tokens, OutputTokens: output})
		if cost < 0 || cost > api.AIComparisonMaxCost-total {
			return 0, false
		}
		total += cost
	}
	return total, true
}

func comparisonValid(text string, r api.AIComparisonRequest) *bool {
	if !r.RequireJSON && len(r.Expected) == 0 {
		return nil
	}
	var actual map[string]json.RawMessage
	ok := json.Unmarshal([]byte(text), &actual) == nil && actual != nil
	for key, want := range r.Expected {
		var a, b bytes.Buffer
		if json.Compact(&a, actual[key]) != nil || json.Compact(&b, want) != nil || !bytes.Equal(a.Bytes(), b.Bytes()) {
			ok = false
		}
	}
	return &ok
}
