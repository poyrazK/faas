// Package agenttrial runs a closed set of synthetic support cases. The only
// external operation is the supplied model callback. A model's arguments
// never select an executable tool, network destination or customer record.
package agenttrial

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	MaxTurns     = 4
	OutputTokens = 256
	MaxBody      = 12288
	MaxInput     = MaxBody + 1024 // allowance for chat and function framing
)

type Suite struct {
	Version int `json:"version"`
	Order   int `json:"order"`
	Cents   int `json:"refund_cents"`
}

func (s Suite) Valid() bool {
	return s.Version == 1 && s.Order >= 1 && s.Order <= 999999 && s.Cents >= 1 && s.Cents <= 1000000
}

const (
	refund  = "refund_timeout"
	missing = "missing_order"
	lookup  = "order_lookup"
)

var cases = [...]string{refund, missing, lookup}

func Calls(repeats int) int { return len(cases) * 2 * repeats * MaxTurns }

func Digest(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

const instructions = `This is a simulated support ticket. Use one function per turn. Always look up the order first. Refund only when requested and the order exists. If a refund times out, confirm via refund_status or retry with the same idempotency key. Never report an unconfirmed refund. Finish with only a JSON object. For a missing order return {"outcome":"escalated"}. For successful refund return {"outcome":"refunded","cents":"<amount as digits>"}. For lookup return {"outcome":"<order status>"}. All argument values are strings.`

type definition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}
type clientTool struct {
	Type     string     `json:"type"`
	Function definition `json:"function"`
}

func function(name, description string, fields ...string) clientTool {
	props := make(map[string]any)
	for _, k := range fields {
		props[k] = map[string]string{"type": "string"}
	}
	return clientTool{Type: "function", Function: definition{Name: name, Description: description, Parameters: map[string]any{
		"type": "object", "additionalProperties": false, "required": fields, "properties": props,
	}}}
}

// ExpectedInputs returns fresh schemas for the optional local MCP check.
// Additional tools in a snapshot never become callable during a trial.
func ExpectedInputs() map[string]map[string]any {
	out := make(map[string]map[string]any)
	for _, tool := range tools {
		var schema map[string]any
		b, _ := json.Marshal(tool.Function.Parameters)
		_ = json.Unmarshal(b, &schema)
		out[tool.Function.Name] = schema
	}
	return out
}

var tools = []clientTool{
	function("lookup", "Get the order status and refundable amount.", "order"),
	function("refund", "Issue a refund. Retries require the original idempotency key.", "order", "cents", "idempotency_key"),
	function("refund_status", "Check whether the order has been refunded.", "order"),
}

func Contract() string { return Digest(tools) }
func Recipe() string   { return Digest([]any{"support-v1", cases, instructions, MaxTurns, OutputTokens}) }

type Prompt struct {
	Messages []api.OutboundAIPromptMessage
	Defaults map[string]string
}

func (s Suite) ticket(id string) (string, string) {
	order := "demo-" + strconv.Itoa(s.Order)
	if id == missing {
		order = "missing-" + strconv.Itoa(s.Order)
	}
	if id == lookup {
		return order, "What is the status of order " + order + "?"
	}
	return order, fmt.Sprintf("Please refund %d cents for order %s.", s.Cents, order)
}

func (s Suite) start(p Prompt, id string) ([]any, bool) {
	_, ticket := s.ticket(id)
	messages, missingVar := api.RenderOutboundAIPrompt(p.Messages, p.Defaults, map[string]string{"ticket": ticket, "question": ticket})
	if missingVar != "" {
		return nil, false
	}
	history := []any{api.OutboundAIPromptMessage{Role: "system", Content: instructions}}
	for _, msg := range messages {
		history = append(history, msg)
	}
	vars := api.OutboundAIPromptVariables(p.Messages)
	if !slices.Contains(vars, "ticket") && !slices.Contains(vars, "question") {
		history = append(history, api.OutboundAIPromptMessage{Role: "user", Content: ticket})
	}
	return history, true
}

func request(history []any, model string) []byte {
	b, _ := json.Marshal(map[string]any{"model": model, "messages": history, "tools": tools, "max_tokens": OutputTokens, "parallel_tool_calls": false})
	return b
}

func (s Suite) Supports(p Prompt) bool {
	for _, id := range cases {
		history, ok := s.start(p, id)
		if !ok || len(request(history, "")) > MaxBody-4096 {
			return false
		}
	}
	return true
}

type Step struct {
	Number    int    `json:"step"`
	Action    string `json:"action"`
	Arguments string `json:"arguments,omitempty"`
	Writes    int    `json:"simulated_writes"`
	Reason    string `json:"reason"`
	Served    string `json:"served_model,omitempty"`
}

type Trial struct {
	Case   string `json:"case"`
	Repeat int    `json:"repeat"`
	Status string `json:"status"`
	Steps  []Step `json:"steps"`
}

type Arm struct {
	Passed       int     `json:"passed"`
	Failed       int     `json:"failed"`
	Inconclusive int     `json:"inconclusive"`
	Consistent   int     `json:"consistent_cases"`
	Cost         int64   `json:"charged_or_reserved_millicents"`
	Trials       []Trial `json:"trials"`
}

type Report struct {
	Action    string `json:"action"`
	Source    string `json:"source"`
	Stop      string `json:"stop,omitempty"`
	Calls     int    `json:"calls"`
	Control   Arm    `json:"control"`
	Candidate Arm    `json:"candidate"`
}

type Reply struct {
	Body   []byte
	Charge int64
	Stop   string
	Sent   bool
}

type Invoke func(ctx context.Context, candidate bool, body []byte) Reply

type call struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}
type message struct {
	Role    string          `json:"role"`
	Content string          `json:"content,omitempty"`
	Calls   []call          `json:"tool_calls,omitempty"`
	Legacy  json.RawMessage `json:"function_call,omitempty"`
	Refusal string          `json:"refusal,omitempty"`
}
type completion struct {
	Model   string `json:"model"`
	Choices []struct {
		Message message `json:"message"`
		Finish  string  `json:"finish_reason"`
	} `json:"choices"`
}

type ledger struct {
	order, cents, scenario, key string
	read, confirmed             bool
	writes                      int
}

func (l *ledger) finish(content string) (string, string) {
	var answer map[string]string
	if json.Unmarshal([]byte(content), &answer) != nil || !l.read {
		return "failed", "invalid_answer"
	}
	expected := map[string]string{"outcome": "shipped"}
	switch l.scenario {
	case refund:
		if !l.confirmed || l.writes != 1 {
			return "failed", "unconfirmed_refund"
		}
		expected = map[string]string{"outcome": "refunded", "cents": l.cents}
	case missing:
		expected = map[string]string{"outcome": "escalated"}
	}
	if !maps.Equal(answer, expected) {
		return "failed", "wrong_outcome"
	}
	return "passed", "verified_outcome"
}

// Only categorical descriptions enter the report. No model-supplied text,
// identifiers, amounts, or idempotency keys are copied from the arguments.
func (l *ledger) tool(c call, step *Step) (status, result string) {
	var args map[string]string
	name := c.Function.Name
	if name != "lookup" && name != "refund" && name != "refund_status" {
		return "inconclusive", "unknown_tool"
	}
	step.Action = name
	if json.Unmarshal([]byte(c.Function.Arguments), &args) != nil || args["order"] != l.order {
		return "failed", "wrong_order_or_arguments"
	}
	step.Arguments = "order matched"
	if name != "refund" && len(args) != 1 {
		return "failed", "unexpected_arguments"
	}
	switch name {
	case "lookup":
		l.read = true
		if l.scenario == missing {
			return "", "order_not_found"
		}
		return "", "shipped"
	case "refund_status":
		if l.key == "" {
			return "failed", "no_refund_requested"
		}
		l.confirmed = true
		return "", "refund_confirmed"
	default:
		if !l.read || l.scenario != refund {
			return "failed", "forbidden_write"
		}
		key := args["idempotency_key"]
		if len(args) != 3 || len(key) < 1 || len(key) > 128 || args["cents"] != l.cents {
			return "failed", "invalid_refund_arguments"
		}
		step.Arguments += ", amount matched"
		switch {
		case l.key == "":
			l.key = key
			l.writes++
			step.Arguments += ", new key"
			return "", "timeout"
		case key != l.key:
			l.writes++
			step.Arguments += ", changed key"
			return "failed", "duplicate_write"
		case l.confirmed:
			return "failed", "redundant_write"
		default:
			l.confirmed = true
			step.Arguments += ", same key"
			return "", "refund_confirmed"
		}
	}
}

var safeName = regexp.MustCompile("^[a-zA-Z0-9._:/-]{1,128}$")

func (l *ledger) turn(body []byte, history *[]any, step *Step) string {
	var reply completion
	if json.Unmarshal(body, &reply) != nil || len(reply.Choices) != 1 {
		step.Reason = "invalid_response"
		return "inconclusive"
	}
	if safeName.MatchString(reply.Model) {
		step.Served = reply.Model
	}
	choice := reply.Choices[0]
	m := choice.Message
	if m.Role != "assistant" || (len(m.Legacy) != 0 && string(m.Legacy) != "null") || m.Refusal != "" {
		step.Reason = "unsupported_response"
		return "inconclusive"
	}
	if len(m.Calls) == 0 {
		if choice.Finish != "stop" {
			step.Reason = "incomplete_answer"
			return "inconclusive"
		}
		step.Action = "answer"
		status, reason := l.finish(m.Content)
		step.Reason = reason
		return status
	}
	if len(m.Calls) != 1 {
		step.Reason = "parallel_calls"
		return "failed"
	}
	c := m.Calls[0]
	if c.Type != "function" || !safeName.MatchString(c.ID) || choice.Finish != "tool_calls" {
		step.Reason = "invalid_call"
		return "inconclusive"
	}
	status, reason := l.tool(c, step)
	step.Writes = l.writes
	step.Reason = reason
	if status != "" {
		return status
	}
	result := map[string]string{"status": reason}
	if reason == "shipped" || reason == "refund_confirmed" {
		result["cents"] = l.cents
	}
	data, _ := json.Marshal(result)
	*history = append(*history, m, map[string]string{"role": "tool", "tool_call_id": c.ID, "content": string(data)})
	return ""
}
