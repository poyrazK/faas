package outbound

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

// The tools of an agent written in code (ADR-20261226200000 §5). They run in
// the agent's own microVM, so the gateway does not call them: the program
// around the agent asks here before each call, and reports how it ended. A
// call gets the budget, rules, approvals, taint and timeline of the
// gateway's own tools. This stops a model that was talked into something,
// and not a program that skips the question.

// codeTool names a tool of the agent's own in metrics and decisions. No
// client can call it through the gateway.
type codeTool struct{ tool api.AgentCodeTool }

func (t codeTool) Name() string              { return t.tool.Name }
func (codeTool) Description() string         { return "" }
func (codeTool) InputSchema() map[string]any { return map[string]any{"type": "object"} }
func (codeTool) Enabled() bool               { return true }
func (t codeTool) Call(context.Context, AgentRunIdentity, json.RawMessage) (string, bool, error) {
	return "", true, fmt.Errorf("%s runs in the agent's microVM", t.tool.Name)
}

var admitTool = &mcp.Tool{Name: api.AgentAdmitTool, Description: "Asks whether a tool of the agent's own may run.",
	InputSchema: map[string]any{"type": "object", "required": []string{"tool", "input"},
		"properties": map[string]any{"tool": map[string]any{"type": "string"}, "input": map[string]any{"type": "object"}}}}

var reportTool = &mcp.Tool{Name: api.AgentReportTool, Description: "Says how a tool of the agent's own ended.",
	InputSchema: map[string]any{"type": "object", "required": []string{"tool", "call_id", "status"},
		"properties": map[string]any{"tool": map[string]any{"type": "string"}, "call_id": map[string]any{"type": "string"},
			"status": map[string]any{"enum": []string{toolCallOK, toolCallError}}, "duration_ms": map[string]any{"type": "integer"},
			"result": map[string]any{"type": "string"}}}}

// admitCodeTool answers {"call_id": …} when the call may run now, after a
// person agreed when one had to. Any other answer means that it must not.
func (g *CapabilityGateway) admitCodeTool(cr capabilityRun) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var in struct {
			Tool  string          `json:"tool"`
			Input json.RawMessage `json:"input"`
		}
		if json.Unmarshal(req.Params.Arguments, &in) != nil {
			return errorResult(api.AgentAdmitTool + " takes tool and input"), nil //nolint:nilerr // the refusal is the tool's answer.
		}
		tool, known := cr.caps.Policy.CodeTool(in.Tool)
		if !known || !cr.caps.Policy.Lists(tool.Name) {
			// A test or dev run's policy leaves out the tools it may not use.
			g.Metrics.observe(capabilitySourceAgentCode, CapabilityDenied, time.Now())
			if known {
				g.record(ctx, cr.run, tool.Name, CapabilityDenied)
			}
			return errorResult("this run may not call that tool; a test or a dev run allows tools that act by name"), nil
		}
		if problem := argumentsProblem(in.Input); problem != "" {
			return errorResult(tool.Name + ": " + problem), nil
		}
		return g.admit(ctx, cr, tool.Name, in.Input)
	}
}

func (g *CapabilityGateway) admit(ctx context.Context, cr capabilityRun, tool string, args json.RawMessage) (*mcp.CallToolResult, error) {
	arrived := ctx
	fail := func(what string, err error) (*mcp.CallToolResult, error) {
		g.Metrics.observe(capabilitySourceAgentCode, CapabilityFailed, time.Now())
		return nil, fmt.Errorf("capability gateway: %s: %w", what, err)
	}
	decision, err := func() (decided, error) {
		short, cancel := context.WithTimeout(ctx, codeToolStoreTimeout())
		defer cancel()
		return g.decide(short, cr, tool, args)
	}()
	if err != nil {
		return fail("decide", err)
	}
	switch decision.Mode {
	case api.AgentCapabilityDeny:
		g.Metrics.observe(capabilitySourceAgentCode, CapabilityDenied, time.Now())
		return g.refuse(ctx, cr, tool, decision.CallDecision), nil
	case api.AgentCapabilityApprove:
		refused, approvalID, err := g.awaitApproval(ctx, cr, tool, decision.CallDecision, args)
		if err != nil || refused != nil {
			return refused, err
		}
		if decision.use != nil {
			decision.use.Approved = decision.use.Over
		}
		ctx = withRunToolApproval(ctx, approvalID)
	}
	began := time.Now()
	short, cancel := context.WithTimeout(ctx, codeToolStoreTimeout())
	defer cancel()
	budget := cr.caps.Policy.ToolCallBudget(cr.caps.Plan)
	reserved, err := g.reserve(short, cr, tool, budget, args, decision.use)
	if err != nil {
		return fail("budget unavailable", err)
	}
	switch reserved {
	case CallOverBudget:
		return g.budgetExhausted(ctx, cr, tool, budget, began), nil
	case CallOverLimit:
		// As in handler: deciding again finds the limit reached.
		return g.admit(arrived, cr, tool, args)
	}
	// The mark comes before the call and not after its report: a run whose
	// report is lost must not pass for one that read nothing.
	if err := g.taint(ctx, cr, tool, args); err != nil {
		return fail("record outside content", err)
	}
	callID := g.noteToolStarted(ctx, cr, tool, args)
	g.Metrics.observe(capabilitySourceAgentCode, CapabilityAllowed, began)
	answer, err := json.Marshal(map[string]string{"call_id": callID})
	if err != nil {
		return nil, err
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(answer)}}}, nil
}

func codeToolStoreTimeout() time.Duration {
	return time.Duration(api.AgentToolAdmitTimeoutSec) * time.Second
}

// reportCodeTool puts the end of a call on the run's timeline. The guest
// says it, so nothing but the timeline depends on it.
func (g *CapabilityGateway) reportCodeTool(cr capabilityRun) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var in struct {
			Tool       string `json:"tool"`
			CallID     string `json:"call_id"`
			Status     string `json:"status"`
			DurationMS int64  `json:"duration_ms"`
			Result     string `json:"result"`
		}
		err := json.Unmarshal(req.Params.Arguments, &in)
		_, known := cr.caps.Policy.CodeTool(in.Tool)
		callID, idErr := uuid.Parse(in.CallID)
		if err != nil || !known || idErr != nil || (in.Status != toolCallOK && in.Status != toolCallError) {
			return errorResult(api.AgentReportTool + " takes the tool and call_id of an admitted call, and status ok or error"), nil //nolint:nilerr // the refusal is the tool's answer.
		}
		g.noteToolFinished(ctx, cr, in.Tool, callID.String(), in.Status, in.Result, max(in.DurationMS, 0))
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
	}
}
