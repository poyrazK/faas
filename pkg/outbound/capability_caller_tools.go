package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionworkflow"
)

// Caller tools (ADR-20261227160000 §2): a call to a tool the account's own
// code runs is written down, queued as a webhook, and held here until apid
// stores the answer. Like an approval, the held call is a silent relay
// connection, so the run's VM waits in the model-wait pause.

// CallerToolRequest is one call the account's code has to answer.
type CallerToolRequest struct {
	Tool      string
	Arguments json.RawMessage
	Timeout   time.Duration
}

// CallerToolCall is a written call.
type CallerToolCall struct {
	ID        string
	ExpiresAt time.Time
}

// CallerToolAnswer is what the account's code answered.
type CallerToolAnswer struct {
	Content string
	IsError bool
}

// ErrCallerToolRefused is RequestCallerTool's answer when the run may not
// call now: it no longer runs, it has AgentCallerToolCallsPendingMax calls
// waiting, or its deadline is too close.
var ErrCallerToolRefused = errors.New("caller tool call refused")

// AgentCallerToolStore keeps the calls of caller tools. outboundd writes
// the calls and takes the answers; apid writes the answers.
type AgentCallerToolStore interface {
	// RequestCallerTool writes the call and queues its webhook, or returns
	// ErrCallerToolRefused.
	RequestCallerTool(ctx context.Context, run AgentRunIdentity, req CallerToolRequest) (CallerToolCall, error)
	// TakeCallerToolAnswer returns the answer and removes it, or nil while
	// there is none.
	TakeCallerToolAnswer(ctx context.Context, run AgentRunIdentity, callID string) (*CallerToolAnswer, error)
	// CloseCallerTool ends a call that got no answer and removes what it held.
	CloseCallerTool(ctx context.Context, run AgentRunIdentity, callID string) error
}

const (
	// callerToolFastPolls polls come callerToolFastPoll apart, because most
	// answers take well under a second; later ones a second apart.
	callerToolFastPolls = 40
	callerToolFastPoll  = 250 * time.Millisecond
	callerToolSlowPoll  = time.Second
	// callerToolGrace is how long after its expiry a call still reads an
	// answer: apid accepts one by its own transaction clock.
	callerToolGrace = 5 * time.Second
)

// callerTool is one caller tool of the run's policy.
type callerTool struct {
	store AgentCallerToolStore
	tool  api.AgentCallerTool
	// poll replaces the poll intervals in tests.
	poll time.Duration
}

// callerTools are the policy's caller tools, whatever their mode. Without a
// store they are switched off, and a call to one is refused as such.
func callerTools(store AgentCallerToolStore, policy *api.AgentCapabilityPolicy, poll time.Duration) []CapabilityTool {
	if policy == nil {
		return nil
	}
	var out []CapabilityTool
	for _, t := range policy.CallerTools {
		out = append(out, &callerTool{store: store, tool: t, poll: poll})
	}
	return out
}

func (t *callerTool) Name() string        { return t.tool.Name }
func (t *callerTool) Enabled() bool       { return t.store != nil }
func (t *callerTool) Description() string { return t.tool.Description }

// InputSchema is the schema the version declares; apid checked that it is
// an object schema.
func (t *callerTool) InputSchema() map[string]any {
	var schema map[string]any
	if len(t.tool.InputSchema) == 0 || json.Unmarshal(t.tool.InputSchema, &schema) != nil || schema["type"] != "object" {
		return map[string]any{"type": "object"}
	}
	return schema
}

// CallTimeout leaves room past the wait for the store's writes.
func (t *callerTool) CallTimeout(api.Plan) time.Duration {
	return t.tool.Timeout() + callerToolGrace + 10*time.Second
}

func (t *callerTool) Call(ctx context.Context, run AgentRunIdentity, raw json.RawMessage) (string, bool, error) {
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	if problem := t.refuses(raw); problem != "" {
		return t.tool.Name + ": " + problem, true, nil
	}
	call, err := t.store.RequestCallerTool(ctx, run, CallerToolRequest{Tool: t.tool.Name, Arguments: raw, Timeout: t.tool.Timeout()})
	if errors.Is(err, ErrCallerToolRefused) {
		return fmt.Sprintf("%s cannot be called now: this run has %d such calls waiting or too little time left",
			t.tool.Name, api.AgentCallerToolCallsPendingMax), true, nil
	}
	if err != nil {
		return "", true, err
	}
	answer, err := t.await(ctx, run, call)
	if answer == nil {
		// Whatever ended the wait, nothing reads the answer any more.
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), approvalReleaseTimeout)
		defer cancel()
		_ = t.store.CloseCallerTool(cctx, run, call.ID)
	}
	switch {
	case err != nil:
		return "", true, err
	case answer == nil:
		return fmt.Sprintf("%s got no answer before %s. It may still have run.", t.tool.Name, call.ExpiresAt.UTC().Format(time.RFC3339)), true, nil
	}
	return answer.Content, answer.IsError, nil
}

// refuses says why the arguments are not sent, or "".
func (t *callerTool) refuses(raw json.RawMessage) string {
	if problem := argumentsProblem(raw); problem != "" {
		return problem
	}
	schema, err := executionworkflow.CompileResultSchema(t.tool.InputSchema)
	if err != nil {
		return "" // the version was stored with it; the account's code decides
	}
	if detail := executionworkflow.ValidateResult(raw, schema); detail != "" {
		return "the arguments do not match the input schema: " + strings.TrimPrefix(detail, "result ")
	}
	return ""
}

// argumentsProblem says why arguments cannot be kept or judged, or "".
func argumentsProblem(raw json.RawMessage) string {
	switch {
	case len(raw) > api.AgentCallerToolArgumentsMaxBytes:
		return fmt.Sprintf("the arguments are %d bytes; at most %d are allowed", len(raw), api.AgentCallerToolArgumentsMaxBytes)
	case !utf8.Valid(raw) || strings.Contains(string(raw), `\u0000`):
		return "the arguments must be valid text without NUL characters"
	}
	var arguments map[string]json.RawMessage
	if json.Unmarshal(raw, &arguments) != nil || arguments == nil {
		return "the arguments must be a JSON object"
	}
	return ""
}

// await polls for the answer until the call expires; nil without an error
// means that it did.
func (t *callerTool) await(ctx context.Context, run AgentRunIdentity, call CallerToolCall) (*CallerToolAnswer, error) {
	for i := 0; ; i++ {
		answer, err := t.store.TakeCallerToolAnswer(ctx, run, call.ID)
		if err != nil || answer != nil {
			return answer, err
		}
		if time.Now().After(call.ExpiresAt.Add(callerToolGrace)) {
			return nil, nil
		}
		wait := callerToolSlowPoll
		switch {
		case t.poll > 0:
			wait = t.poll
		case i < callerToolFastPolls:
			wait = callerToolFastPoll
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
}
