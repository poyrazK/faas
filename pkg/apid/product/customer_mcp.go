// The product's customer MCP server (ADR-20261223083954): a customer's AI
// agent starts the workspace's features and follows their runs as MCP tools.
// Every tool calls the customer API route a person or key would call, with
// the caller's own credential, so permissions, key feature lists, caps,
// quotes and idempotency are decided there and nowhere else.
package product

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/productcontrol"
	"github.com/onebox-faas/faas/pkg/state"
)

// errCustomerMCPUnavailable refuses a catalog with an mcp block until its
// release gate is on: a previous apid release would drop the block when it
// republishes the catalog.
var errCustomerMCPUnavailable = fmt.Errorf("%w: the customer MCP server is not enabled", state.ErrConflict)

func (s *Service) customerMCPOn() bool { return s.CustomerMCPEnabled != nil && s.CustomerMCPEnabled() }

// CustomerMCP serves stateless Streamable HTTP MCP to a customer key or
// session. It answers like a missing route unless the release gate is on
// and the product's current catalog turns the server on.
func (s *Service) CustomerMCP(w http.ResponseWriter, r *http.Request, _ state.Account) {
	realm, ok := s.customerMCPRealm(w, r)
	if !ok {
		return
	}
	id, _ := authmw.ProductCustomerFromContext(r.Context())
	call := &customerMCPCall{s: s, r: r, slug: r.PathValue("slug"), id: id, realm: realm}
	if caller, ok := r.Context().Value(mcpOAuthCallerKey{}).(mcpOAuthCaller); ok {
		call.oauth = &caller
	}
	// The tools follow the plan as it is now. When that cannot be read the
	// request fails with the read's own answer: a list without the start
	// tools would look like a plan with no features.
	srv, status, body := call.server(r.Context())
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(status)
		_, _ = w.Write(body)
		return
	}
	// apid listens on loopback behind the edge, so the SDK's localhost Host
	// check does not apply; the caller is authenticated before this runs.
	mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, PropagateRequestCancellation: true, DisableLocalhostProtection: true}).ServeHTTP(w, r)
}

type customerMCPCall struct {
	s    *Service
	r    *http.Request
	slug string
	id   authmw.ProductCustomerIdentity
	// oauth is the member an OAuth token signed in; nil for a key or session.
	oauth *mcpOAuthCaller
	realm customerRealm
}

// mcpRecorder collects a customer route's answer.
type mcpRecorder struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func (m *mcpRecorder) Header() http.Header { return m.header }
func (m *mcpRecorder) WriteHeader(status int) {
	if m.status == 0 {
		m.status = status
	}
}
func (m *mcpRecorder) Write(p []byte) (int, error) {
	m.WriteHeader(http.StatusOK)
	return m.body.Write(p)
}

// do calls one of the product's customer routes as the MCP caller: the same
// credential (or signed-in member), client address and request id, through
// the same router.
func (c *customerMCPCall) do(ctx context.Context, method, path string, body []byte, idempotencyKey string) (int, []byte) {
	req, err := http.NewRequestWithContext(ctx, method, "/v1/product-control/customer/"+url.PathEscape(c.slug)+path, bytes.NewReader(body))
	if err != nil {
		return http.StatusInternalServerError, nil
	}
	req.Host, req.RemoteAddr, req.TLS = c.r.Host, c.r.RemoteAddr, c.r.TLS
	credentials := []string{"Authorization", "Cookie", "X-Product-Organization"}
	if c.oauth != nil {
		// The customer routes take no OAuth token; they take the member
		// this request already verified.
		credentials = nil
		req = req.WithContext(context.WithValue(ctx, mcpOAuthCallerKey{}, *c.oauth))
	}
	for _, name := range append(credentials, "Origin", "X-Forwarded-For", "X-Forwarded-Proto", api.RequestIDHeader) {
		if values := c.r.Header.Values(name); len(values) > 0 {
			req.Header[http.CanonicalHeaderKey(name)] = values
		}
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	rec := &mcpRecorder{header: http.Header{}}
	c.s.Dispatch.ServeHTTP(rec, req)
	if rec.status == 0 {
		rec.status = http.StatusOK
	}
	return rec.status, rec.body.Bytes()
}

func (c *customerMCPCall) portal(ctx context.Context) (api.ProductPortal, int, []byte) {
	var view api.ProductPortal
	status, body := c.do(ctx, http.MethodGet, "/product", nil, "")
	if status == http.StatusOK && json.Unmarshal(body, &view) != nil {
		status = http.StatusBadGateway
	}
	return view, status, body
}

func mcpText(text string, failed bool) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}, IsError: failed}
}

func mcpValue(value any) *mcp.CallToolResult {
	raw, err := json.Marshal(value)
	if err != nil {
		return mcpText("the answer could not be encoded", true)
	}
	return mcpText(string(raw), false)
}

// mcpAnswer turns a customer route's answer into a tool result: its JSON on
// success, its problem's code and detail otherwise.
func mcpAnswer(status int, body []byte) *mcp.CallToolResult {
	if status/100 == 2 {
		return mcpText(string(body), false)
	}
	var problem struct {
		Code   string `json:"code"`
		Title  string `json:"title"`
		Detail string `json:"detail"`
	}
	if json.Unmarshal(body, &problem) != nil || problem.Code == "" {
		return mcpText(fmt.Sprintf("the product answered %d", status), true)
	}
	text := problem.Code + ": " + problem.Title
	if problem.Detail != "" {
		text += ". " + problem.Detail
	}
	return mcpText(text, true)
}

func mcpProblemCode(body []byte) string {
	var problem struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(body, &problem)
	return problem.Code
}

var mcpRunIDSchema = map[string]any{"type": "object", "additionalProperties": false, "required": []string{"run_id"},
	"properties": map[string]any{"run_id": map[string]any{"type": "string", "description": "The run id a start tool returned."}}}

var mcpNoInputSchema = map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{}}

// server builds the caller's tools from their permissions and their
// workspace's plan as it is now: a start tool for each feature they may
// start, and the tools to follow a run.
// server builds the caller's tools. A status other than 200 is the answer
// of the plan read that failed, with its body.
func (c *customerMCPCall) server(ctx context.Context) (*mcp.Server, int, []byte) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "product-" + c.slug, Version: "1"}, nil)
	permissions := c.id.Access.Permissions
	srv.AddTool(&mcp.Tool{Name: "get_product", InputSchema: mcpNoInputSchema,
		Description: "Show this workspace's plan: each feature, the price of its next run, and the starts and units left this month. Amounts are millicents (100000 = 1.00 of the currency)."},
		func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			view, status, body := c.portal(ctx)
			if status != http.StatusOK {
				return mcpAnswer(status, body), nil
			}
			return mcpValue(productcontrol.MCPProductSummary(view, c.id.KeyFeatures, time.Now())), nil
		})
	if permissions.ViewWork {
		srv.AddTool(&mcp.Tool{Name: "get_run", InputSchema: mcpRunIDSchema,
			Description: "Show one run: its state (accepted, running, succeeded, failed, cancelled), progress and, once it has succeeded, its result."},
			c.runTool(http.MethodGet, ""))
		srv.AddTool(&mcp.Tool{Name: "list_runs", InputSchema: mcpNoInputSchema,
			Description: "List this workspace's recent runs, newest first."},
			func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return mcpAnswer(c.do(ctx, http.MethodGet, "/work-history", nil, "")), nil
			})
	}
	if !permissions.RunWork {
		return srv, http.StatusOK, nil
	}
	srv.AddTool(&mcp.Tool{Name: "cancel_run", InputSchema: mcpRunIDSchema,
		Description: "Ask to cancel a run that has not finished. A run that already succeeded stays charged."},
		c.runTool(http.MethodPost, "/cancel"))
	view, status, body := c.portal(ctx)
	if status != http.StatusOK {
		return nil, status, body
	}
	for _, tool := range productcontrol.MCPFeatureTools(view, c.id.KeyFeatures, time.Now()) {
		srv.AddTool(&mcp.Tool{Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema}, c.startTool(tool.Feature))
	}
	return srv, http.StatusOK, nil
}

func (c *customerMCPCall) runTool(method, suffix string) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var in struct {
			RunID string `json:"run_id"`
		}
		if json.Unmarshal(req.Params.Arguments, &in) != nil || uuid.Validate(in.RunID) != nil {
			return mcpText("run_id must be the id a start tool returned", true), nil //nolint:nilerr // Bad arguments are the tool's answer to the agent, not a server error.
		}
		return mcpAnswer(c.do(ctx, method, "/operations/"+in.RunID+suffix, nil, "")), nil
	}
}

// startTool starts one run of a feature if its highest possible charge is
// within the caller's max_price_millicents. It confirms the workspace's
// current quote itself; when the terms change between its read and its
// start it prices the run again, once.
// startedRun is the run a caller's idempotency key already started for a
// feature in its workspace, or "". It is the read the start route itself
// makes first for a repeated key, and never starts work. The caller holds
// work:run, which the start tool needs; the customer API's lookup route
// would also ask for work:read, which a retry of one's own start does not
// need.
func (c *customerMCPCall) startedRun(ctx context.Context, feature, key string, retry bool) string {
	if !retry || c.id.TenantID == "" {
		return ""
	}
	found, err := c.realm.store.LookupProductSubmission(ctx, state.ProductFeatureRequest{AccountID: c.realm.account.ID, AppID: c.realm.app.ID,
		TenantID: c.id.TenantID, Feature: feature, IdempotencyKey: key})
	if err != nil || found.Receipt == nil {
		return ""
	}
	return found.Receipt.ID
}

func (c *customerMCPCall) startTool(feature string) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var in struct {
			Input          json.RawMessage `json:"input"`
			MaxPrice       *int64          `json:"max_price_millicents"`
			MaxUnits       int64           `json:"max_units"`
			IdempotencyKey string          `json:"idempotency_key"`
		}
		if err := json.Unmarshal(req.Params.Arguments, &in); err != nil || in.MaxPrice == nil || *in.MaxPrice < 0 || len(in.Input) == 0 || len(in.IdempotencyKey) > api.ProductControlMCPIdempotencyKeyMaxBytes {
			return mcpText(fmt.Sprintf("input and max_price_millicents (0 or more) are required; idempotency_key is at most %d bytes", api.ProductControlMCPIdempotencyKeyMaxBytes), true), nil //nolint:nilerr // Bad arguments are the tool's answer to the agent, not a server error.
		}
		retry := in.IdempotencyKey != ""
		if !retry {
			in.IdempotencyKey = uuid.NewString()
		}
		for attempt := 0; ; attempt++ {
			view, status, body := c.portal(ctx)
			if status != http.StatusOK {
				return mcpAnswer(status, body), nil
			}
			charge, err := productcontrol.MCPMaxCharge(view, feature, in.MaxUnits, time.Now())
			if err != nil {
				return mcpText(err.Error(), true), nil
			}
			currency := view.Catalog.Spec.Currency
			if charge > *in.MaxPrice {
				// A retry is priced as the next start; the run its key
				// already started is the answer, not a refusal.
				if run := c.startedRun(ctx, feature, in.IdempotencyKey, retry); run != "" {
					return mcpValue(map[string]any{"run_id": run, "feature": feature, "idempotency_key": in.IdempotencyKey, "retried": true,
						"next": "this key already started this run and nothing more was charged; call get_run with run_id until state is succeeded, failed or cancelled"}), nil
				}
				return mcpText(fmt.Sprintf("Not started: this run can charge up to %d millicents (%s %s), above max_price_millicents %d. Nothing was charged. To accept the price, call again with max_price_millicents of at least %d.",
					charge, productcontrol.MCPMoney(charge), currency, *in.MaxPrice, charge), true), nil
			}
			start, _ := json.Marshal(api.ProductStartRequest{Feature: feature, ExpectedQuote: view.Quotes[feature], Input: in.Input, MaxUnits: in.MaxUnits})
			status, body = c.do(ctx, http.MethodPost, "/start", start, in.IdempotencyKey)
			if status == http.StatusConflict && mcpProblemCode(body) == "product_quote_changed" && attempt == 0 {
				continue
			}
			var accepted api.OperationAcceptedResponse
			if status/100 != 2 || json.Unmarshal(body, &accepted) != nil || accepted.ID == "" {
				if status/100 == 2 {
					status = http.StatusBadGateway
				}
				return mcpAnswer(status, body), nil
			}
			return mcpValue(map[string]any{"run_id": accepted.ID, "feature": feature, "max_charge_millicents": charge, "currency": currency,
				"idempotency_key": in.IdempotencyKey, "next": "call get_run with run_id until state is succeeded, failed or cancelled"}), nil
		}
	}
}
