package market

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/market"
	"github.com/onebox-faas/faas/pkg/mcphosting"
	"github.com/onebox-faas/faas/pkg/state"
)

// An agent calls an MCP service with one request, so the server must keep no
// session. Publishing reads the sold tools' definitions from the server and
// notes the protocol version it speaks (ADR-20261224104108 amendment 3).

func toolsProblem(format string, args ...any) *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeMarketListingConflict, "The tools could not be read", "Nothing was published. "+fmt.Sprintf(format, args...))
}

// readTools fills in what the app's MCP server says about the sold tools.
func (h *Handler) readTools(ctx context.Context, acct state.Account, req *api.PublishMarketListingRequest) *api.Problem {
	req.Content.ToolDefinitions, req.Content.MCPVersion = nil, ""
	if h.Try == nil || req.Kind != market.KindMCP {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, api.MarketExampleWait)
	defer cancel()
	var problem *api.Problem
	for _, version := range []string{mcphosting.ProtocolVersion, mcphosting.LegacyProtocolVersion} {
		var found map[string]api.MarketTool
		if found, problem = h.listTools(ctx, acct, req, version); problem == nil {
			req.Content.MCPVersion = version
			return soldDefinitions(&req.Content, found)
		}
		if ctx.Err() != nil {
			break
		}
	}
	return problem
}

func soldDefinitions(c *api.MarketServiceContent, found map[string]api.MarketTool) *api.Problem {
	size := 0
	for _, name := range c.Tools {
		tool, ok := found[name]
		if !ok {
			return toolsProblem("The app's MCP server has no tool %q.", name)
		}
		schema, err := decodeObject(tool.InputSchema)
		if err == nil {
			_, _, err = mcphosting.EncodeRequest(c.MCPVersion, "check", "tools/call", map[string]any{"name": name}, schema)
		}
		if err != nil {
			return toolsProblem("The tool %q has an invalid inputSchema.", name)
		}
		size += len(tool.Name) + len(tool.Description) + len(tool.InputSchema)
		c.ToolDefinitions = append(c.ToolDefinitions, tool)
	}
	if size > api.MarketToolDefinitionsMaxBytes {
		return toolsProblem("The names, descriptions and input schemas of the sold tools have %d bytes; at most %d are allowed.", size, api.MarketToolDefinitionsMaxBytes)
	}
	return nil
}

// listTools reads the server's tool list until it has every sold tool.
func (h *Handler) listTools(ctx context.Context, acct state.Account, req *api.PublishMarketListingRequest, version string) (map[string]api.MarketTool, *api.Problem) {
	const id = "gregale-market"
	found := map[string]api.MarketTool{}
	params := map[string]any{}
	for range api.MarketToolListPages {
		body, headers, err := mcphosting.EncodeRequest(version, id, "tools/list", params, nil)
		if err != nil {
			return nil, toolsProblem("%v", err)
		}
		rawHeaders, err := json.Marshal(headers)
		if err != nil {
			return nil, toolsProblem("%v", err)
		}
		answer, problem := h.Try(ctx, acct, req.App, api.InvokeRequest{Method: http.MethodPost, Path: req.Content.Path, Payload: body, Headers: rawHeaders})
		if problem != nil {
			return nil, problem
		}
		// A stream of events is not JSON, so the platform keeps it as a string.
		var stream string
		if json.Unmarshal(answer, &stream) == nil {
			answer = []byte(stream)
		}
		result, refusal := market.MCPAnswer(answer, json.RawMessage(`"`+id+`"`))
		var page struct {
			Tools []api.MarketTool `json:"tools"`
			Next  string           `json:"nextCursor"`
		}
		if refusal != nil {
			return nil, toolsProblem("The app's MCP server refused tools/list: %.300s", refusal)
		}
		if result == nil || json.Unmarshal(result, &page) != nil {
			return nil, toolsProblem("The app did not answer tools/list on %s as an MCP server without sessions does.", req.Content.Path)
		}
		for _, tool := range page.Tools {
			found[tool.Name] = tool
		}
		if page.Next == "" || !slices.ContainsFunc(req.Content.Tools, func(name string) bool { _, ok := found[name]; return !ok }) {
			return found, nil
		}
		params["cursor"] = page.Next
	}
	return found, nil
}

// decodeObject keeps numbers exact. No input is an empty object.
func decodeObject(raw json.RawMessage) (map[string]any, error) {
	out := map[string]any{}
	if len(raw) == 0 {
		return out, nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&out); err != nil {
		return nil, err
	}
	if out == nil {
		return nil, fmt.Errorf("expected an object")
	}
	return out, nil
}

// soldTool checks the tool a call names against what the service sells.
func soldTool(kind, address, tool string, c api.MarketServiceContent) error {
	switch {
	case kind != market.KindMCP && tool != "":
		return refused("%s sells one route, not tools. Call it without tool.", address)
	case kind != market.KindMCP:
		return nil
	case !slices.Contains(c.Tools, tool):
		return refused("%s sells MCP tools: pass one of them as tool. gregale_market_search with this service lists them.", address)
	case !slices.ContainsFunc(c.ToolDefinitions, func(d api.MarketTool) bool { return d.Name == tool }):
		return refused("%s was published before agents could call MCP tools. Its publisher has to publish it again.", address)
	}
	return nil
}

// toolJob turns job into one tools/call request.
func toolJob(job *Job, c api.MarketServiceContent, tool string, input json.RawMessage) error {
	args, err := decodeObject(input)
	if err != nil {
		return refused("input must be an object with the tool's arguments.")
	}
	i := slices.IndexFunc(c.ToolDefinitions, func(d api.MarketTool) bool { return d.Name == tool })
	schema, err := decodeObject(c.ToolDefinitions[i].InputSchema)
	if err != nil {
		return fmt.Errorf("decode the schema of marketplace tool %s: %w", tool, err)
	}
	body, headers, err := mcphosting.EncodeRequest(c.MCPVersion, job.CallID, "tools/call", map[string]any{"name": tool, "arguments": args}, schema)
	if err != nil {
		return refused("The input does not match the tool's input schema: %v.", err)
	}
	job.Method, job.Payload = http.MethodPost, body
	for name, value := range headers {
		job.Headers[name] = value
	}
	return nil
}
