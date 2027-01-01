package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
)

// The agent capability gateway (ADR-20261027090016, amendment 1): outboundd
// serves MCP at CapabilityMCPPath on an agent run's relay. The run's version
// policy decides which tools are listed; every call is counted against the
// run's tool-call budget before it executes; a refused call is a decision
// row. Tools execute here, outside the VM, so no credential enters the guest.

// CapabilityMCPPath is the gateway's MCP endpoint on the relay.
const CapabilityMCPPath = api.AgentCapabilityMCPPath

// Capability decisions, as agent_run_capability_decisions records them and
// outbound_capability_calls_total labels them.
const (
	CapabilityAllowed  = "allowed"
	CapabilityDenied   = "denied"
	CapabilityBudget   = "budget"
	CapabilityDisabled = "disabled"
	CapabilityFailed   = "failed"
)

// The sources outbound_capability_calls_total labels a call with: the
// built-in tools (ADR-20261027090016 §1), the agent tool catalog's tools
// that the owning daemon runs behind the gateway (amendment 4), and the MCP
// servers a version connects to (ADR-20261027090017).
const (
	capabilitySourceBuiltin    = "builtin"
	capabilitySourceAgentTools = "agent_tools"
	capabilitySourceConnection = "connection"
	capabilitySourceAgentCode  = "agent_code"
	capabilitySourceCaller     = "caller"
)

// CapabilityTool is one tool the gateway can execute.
type CapabilityTool interface {
	// Name is the tool's MCP name as used by the version policy.
	Name() string
	Description() string
	// InputSchema is the tool's JSON Schema for its arguments.
	InputSchema() map[string]any
	// Enabled reports whether the operator switched the tool on. A tool
	// that is off is never listed.
	Enabled() bool
	// Call runs the tool. A failure the agent should see is a result with
	// isError; err is reserved for the gateway's own faults.
	Call(ctx context.Context, run AgentRunIdentity, args json.RawMessage) (text string, isError bool, err error)
}

// CapabilityImage is a picture a tool's result carries beside its text.
type CapabilityImage struct {
	MIMEType string
	Data     []byte
}

// ImageCapabilityTool is a tool whose result may carry a picture, such as
// a desktop's screen (amendment 4, rollout step 5). The gateway calls
// CallImage in place of Call, and leaves out a picture over
// api.AgentCapabilityImageMaxBytes; the tool keeps its own to that.
type ImageCapabilityTool interface {
	CapabilityTool
	// CallImage is Call, with the result's picture or nil.
	CallImage(ctx context.Context, run AgentRunIdentity, args json.RawMessage) (text string, image *CapabilityImage, isError bool, err error)
}

// CatalogCapabilityTool is a tool of the agent tool catalog that another
// daemon runs behind the gateway (amendment 4). Its calls are labelled
// agent_tools, and it sets its own timeout: a session-backed tool is
// bounded by its session's limit for the plan, not by the gateway's minute.
type CatalogCapabilityTool interface {
	CapabilityTool
	// CallTimeout bounds one call for an account on plan.
	CallTimeout(plan api.Plan) time.Duration
}

// capabilitySource is the metric source of a tool, and of a refused call
// that names no tool the gateway has.
func capabilitySource(tool CapabilityTool) string {
	switch tool.(type) {
	case *callerTool: // sets its own timeout, as a catalog tool does
		return capabilitySourceCaller
	case CatalogCapabilityTool:
		return capabilitySourceAgentTools
	case *connectionTool:
		return capabilitySourceConnection
	case codeTool:
		return capabilitySourceAgentCode
	}
	return capabilitySourceBuiltin
}

// AgentRunCapabilities is what a running agent run may do over the gateway.
type AgentRunCapabilities struct {
	Policy *api.AgentCapabilityPolicy
	Plan   api.Plan
	// Taint is what first put content an outsider may have written in front
	// of the run (amendment 5): a tool's name, api.AgentRunTaintInput or
	// api.AgentRunTaintGitHub. Empty while the run is not tainted.
	Taint string
	// RecordContent: the run's version keeps its tool calls' arguments and
	// results (ADR-20261222121500 amendment 1).
	RecordContent bool
	// Memory: the run's version remembers (ADR-20261224201500).
	Memory bool
	// Conversation: the run is a turn of a conversation, so it has a user to
	// ask (ADR-20261224213000 amendment 5).
	Conversation bool
	// tenantID is a sandbox session's tenant. A run's comes with its lease.
	tenantID string
}

// AgentCapabilityStore authorizes a run for the gateway and keeps its
// capability ledger. Implementations must fail closed on store errors.
type AgentCapabilityStore interface {
	// AgentRunCapabilities returns the run's policy and plan when the run is
	// running under the identity's lease and has not been cancelled.
	AgentRunCapabilities(ctx context.Context, run AgentRunIdentity) (AgentRunCapabilities, bool, error)
	// ReserveToolCall counts one call against the run's budget, unless the
	// run has already made budget calls. readsOnly: the call cannot act
	// outside the run (ADR-20261224110000). It fails once the run no longer
	// runs under the identity's lease, so a call held over a restart never
	// happens.
	ReserveToolCall(ctx context.Context, run AgentRunIdentity, budget int, readsOnly bool) (bool, error)
	// RecordDecision records a refused call: denied, budget or disabled.
	RecordDecision(ctx context.Context, run AgentRunIdentity, tool, decision string) error
	// MarkTainted records that the run is about to read a result of tool
	// that an outsider may have written; first reports a new mark.
	MarkTainted(ctx context.Context, run AgentRunIdentity, tool string) (first bool, err error)
}

// CapabilityMetrics are the gateway's §12 metrics.
type CapabilityMetrics struct {
	calls     *prometheus.CounterVec
	seconds   *prometheus.HistogramVec
	exhausted *prometheus.CounterVec
	approvals *prometheus.CounterVec
	tainted   prometheus.Counter
}

// NewCapabilityMetrics registers the gateway's metrics on reg.
func NewCapabilityMetrics(reg prometheus.Registerer) (*CapabilityMetrics, error) {
	m := &CapabilityMetrics{
		calls: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "outbound_capability_calls_total",
			Help: "Capability gateway tool calls by source and decision (ADR-20261027090016)."}, []string{"source", "decision"}),
		seconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "outbound_capability_call_seconds",
			Help:    "Capability gateway tool call latency by source, including the budget reservation.",
			Buckets: []float64{0.005, 0.01, 0.02, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 20, 30}}, []string{"source"}),
		exhausted: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "agent_budget_exhausted_total",
			Help: "Agent run capability calls refused by an exhausted budget, by budget kind."}, []string{"kind"}),
		approvals: newApprovalCounter(),
		tainted: prometheus.NewCounter(prometheus.CounterOpts{Name: "agent_run_tainted_total",
			Help: "Agent runs tainted by a tool result an outsider may have written (ADR-20261027090016 amendment 5)."}),
	}
	for _, c := range []prometheus.Collector{m.calls, m.seconds, m.exhausted, m.approvals, m.tainted} {
		if err := reg.Register(c); err != nil {
			return nil, fmt.Errorf("register capability metrics: %w", err)
		}
	}
	return m, nil
}

func (m *CapabilityMetrics) observe(source, decision string, began time.Time) {
	if m == nil {
		return
	}
	m.calls.WithLabelValues(source, decision).Inc()
	if decision == CapabilityAllowed || decision == CapabilityFailed {
		m.seconds.WithLabelValues(source).Observe(time.Since(began).Seconds())
	}
	if decision == CapabilityBudget {
		m.exhausted.WithLabelValues("tool_calls").Inc()
	}
}

// CapabilityGateway serves CapabilityMCPPath for agent runs.
type CapabilityGateway struct {
	Store AgentCapabilityStore
	Tools []CapabilityTool
	// Connections are the MCP servers versions connect to. Nil is off.
	Connections *AgentConnections
	// CallerTools keeps the calls the account's own code answers. Nil is off.
	CallerTools AgentCallerToolStore
	// Results keeps large results out of the answers (amendment 6). Nil
	// returns every result whole.
	Results *AgentToolResults
	// Memory lets runs of versions with memory search it. Nil is off.
	Memory AgentMemorySearcher
	// Questions lets conversations' turns ask their user. Nil is off.
	Questions AgentConversationQuestions
	Metrics   *CapabilityMetrics
	// ToolTimeout bounds one built-in tool call; zero means a minute. A
	// catalog tool sets its own (CatalogCapabilityTool).
	ToolTimeout time.Duration
	// ApprovalPoll is how often a held call reads its decision; zero means
	// AgentRunApprovalPollMillis.
	ApprovalPoll time.Duration
	// Now is the clock; nil means time.Now.
	Now func() time.Time

	mcp http.Handler
	// sandboxes: the callers are sandbox sessions, not agent runs.
	sandboxes bool
}

// NewCapabilityGateway returns the gateway. The relay authenticates every
// connection by vmmd's assertion, and no browser can reach it, so the SDK's
// localhost Host check (a DNS-rebinding defense) does not apply: requests
// carry the guest's loopback Host to a listener that is not loopback.
func NewCapabilityGateway(store AgentCapabilityStore, tools []CapabilityTool, metrics *CapabilityMetrics) (*CapabilityGateway, error) {
	if store == nil {
		return nil, errors.New("capability gateway: a store is required")
	}
	g := &CapabilityGateway{Store: store, Tools: tools, Metrics: metrics}
	g.mcp = mcp.NewStreamableHTTPHandler(g.server, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true,
		PropagateRequestCancellation: true, DisableLocalhostProtection: true})
	return g, nil
}

type capabilityRunKey struct{}

type capabilityRun struct {
	run  AgentRunIdentity
	caps AgentRunCapabilities
}

// ServeHTTP answers only its own callers' relay requests: every other gets
// 404, as if the path did not exist. Each request re-checks the run's lease,
// so a finished or cancelled run loses its tools at once.
func (g *CapabilityGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	run, ok := g.caller(r.Context())
	if !ok {
		writeProblem(w, http.StatusNotFound, "outbound_integration_not_found", "Outbound integration not found", "")
		return
	}
	caps, allowed, err := g.Store.AgentRunCapabilities(r.Context(), run)
	if err != nil {
		writeProblem(w, http.StatusServiceUnavailable, "outbound_agent_run_authorization_unavailable", "Agent run outbound authorization is unavailable", "1")
		return
	}
	if !allowed && g.sandboxes {
		writeProblem(w, http.StatusForbidden, "outbound_sandbox_not_authorized", "This sandbox session may not use MCP servers", "")
		return
	}
	if !allowed {
		writeProblem(w, http.StatusForbidden, "outbound_agent_run_not_authorized", "This agent run is not running under its lease", "")
		return
	}
	if wait := g.longestCall(caps); wait > 0 {
		// A held call (amendment 2) or a session-backed tool (amendment 4)
		// can outlive the relay's write timeout. A writer that cannot move
		// its deadline keeps the server's.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(wait))
	}
	if g.sandboxes {
		run.TenantID = caps.tenantID
	}
	ctx := context.WithValue(r.Context(), capabilityRunKey{}, capabilityRun{run: run, caps: caps})
	g.mcp.ServeHTTP(w, r.WithContext(ctx))
}

// caller is the relay connection's agent run, or its session on the
// sandboxes' gateway.
func (g *CapabilityGateway) caller(ctx context.Context) (AgentRunIdentity, bool) {
	if !g.sandboxes {
		return relayAgentRunFromContext(ctx)
	}
	session, ok := relaySandboxFromContext(ctx)
	return AgentRunIdentity{AccountID: session.AccountID, SandboxID: session.SandboxID, InstanceID: session.InstanceID}, ok
}

// preflightTool validates the model's input before requesting approval.
// Prepare runs after approval, before reserving budget, so it never holds
// credentials across a human decision.
type preflightTool interface {
	available(context.Context, AgentRunIdentity, AgentRunCapabilities) error
	inputSchemaFor(AgentRunCapabilities) map[string]any
	validateInput(AgentRunCapabilities, json.RawMessage) error
	prepare(context.Context, AgentRunIdentity, json.RawMessage) (capabilityCall, error)
	preparationTimeout() time.Duration
}

// Keep the policy and plan used to prepare the call with it. An approval
// wait can span a plan change, so reserve using this refreshed snapshot.
type capabilityCall struct {
	caps   AgentRunCapabilities
	invoke func(context.Context) (string, bool, error)
	// picture, when set, returns the picture invoke's result carried.
	picture func() *CapabilityImage
}

// capabilityRefusal is a refusal worded for the run.
type capabilityRefusal string

func (r capabilityRefusal) Error() string { return string(r) }

var errCapabilityConfiguration = errors.New("integration or credential unavailable")

func capabilityErrorResult(name string, err error) (*mcp.CallToolResult, error) {
	return errorResult(capabilityFailure(name, err)), nil
}

func capabilityFailure(name string, err error) string {
	var refusal capabilityRefusal
	if errors.As(err, &refusal) {
		return name + ": " + string(refusal)
	}
	if errors.Is(err, errCapabilityConfiguration) {
		return name + ": check the integration and its credential"
	}
	if errors.Is(err, ErrUnauthorized) {
		return name + " is not authorized"
	}
	return name + " is temporarily unavailable"
}

// tools are the gateway's tools, those of the policy's connections, and the
// policy's caller tools.
func (g *CapabilityGateway) tools(policy *api.AgentCapabilityPolicy) []CapabilityTool {
	out := append(slices.Clone(g.Tools), g.Connections.tools(policy)...)
	return append(out, callerTools(g.CallerTools, policy, g.ApprovalPoll)...)
}

// listed are the tools the run may call: switched on, and allowed or
// approve-mode by policy.
func (g *CapabilityGateway) listed(caps AgentRunCapabilities) []CapabilityTool {
	var out []CapabilityTool
	for _, tool := range g.tools(caps.Policy) {
		if tool.Enabled() && caps.Policy.Lists(tool.Name()) {
			out = append(out, tool)
		}
	}
	return out
}

// Build the stateless server from the grant alone. Only tools/list and
// calls to the relevant tool should wait for integration metadata.
func (g *CapabilityGateway) server(r *http.Request) *mcp.Server {
	cr, _ := r.Context().Value(capabilityRunKey{}).(capabilityRun)
	s := mcp.NewServer(&mcp.Implementation{Name: "gregale-capabilities", Version: "1"}, nil)
	registered := make(map[string]CapabilityTool)
	for _, tool := range g.listed(cr.caps) {
		registered[tool.Name()] = tool
		description := tool.Description()
		if cr.caps.Policy.Mode(tool.Name()) == api.AgentCapabilityApprove {
			description += fmt.Sprintf(" Each call waits for the seller's approval, for at most %d minutes; a denied or expired call returns an error.",
				api.AgentRunApprovalTimeoutSec/60)
		}
		description += taintNote(cr.caps.Policy, tool.Name()) + rulesNote(cr.caps.Policy, tool.Name())
		schema := tool.InputSchema()
		if t, ok := tool.(preflightTool); ok {
			schema = t.inputSchemaFor(cr.caps)
		}
		s.AddTool(&mcp.Tool{Name: tool.Name(), Description: description, InputSchema: schema},
			g.handler(cr, tool))
	}
	if g.Results != nil && slices.ContainsFunc(slices.Collect(maps.Keys(registered)), keepsLargeResults) {
		registered[readResultTool.Name] = nil // the gateway's own, in no policy
		s.AddTool(readResultTool, g.Results.handler(cr.run))
	}
	if g.Memory != nil && cr.caps.Memory {
		registered[searchMemoryTool.Name] = nil // the gateway's own, in no policy
		s.AddTool(searchMemoryTool, searchMemory(g.Memory, cr.run))
	}
	if g.Questions != nil && cr.caps.Conversation {
		registered[askUserTool.Name] = nil // the gateway's own, in no policy
		s.AddTool(askUserTool, askUser(g.Questions, cr.run))
	}
	if cr.caps.Policy != nil && len(cr.caps.Policy.CodeTools) > 0 {
		registered[api.AgentAdmitTool], registered[api.AgentReportTool] = nil, nil
		s.AddTool(admitTool, g.admitCodeTool(cr))
		s.AddTool(reportTool, g.reportCodeTool(cr))
	}
	s.AddReceivingMiddleware(g.filterTools(cr, registered))
	return s
}

// Availability checks are metadata only. Bound discovery and pre-approval
// checks separately from the provider request and any human wait.
func (g *CapabilityGateway) available(ctx context.Context, cr capabilityRun, tool preflightTool) error {
	ctx, cancel := context.WithTimeout(ctx, min(g.toolTimeout(), 2*time.Second))
	defer cancel()
	return tool.available(ctx, cr.run, cr.caps)
}

// filterTools hides unavailable integrations from discovery and records
// decisions for calls outside the run's grant.
func (g *CapabilityGateway) filterTools(cr capabilityRun, registered map[string]CapabilityTool) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/list" {
				result, err := next(ctx, method, req)
				if list, ok := result.(*mcp.ListToolsResult); ok && err == nil {
					list.Tools = g.Connections.describe(ctx, cr, list.Tools)
					list.Tools = slices.DeleteFunc(list.Tools, func(tool *mcp.Tool) bool {
						if tool.Name == api.AgentAdmitTool || tool.Name == api.AgentReportTool {
							return true // for the program around the agent, not for its model
						}
						if _, ok := registered[tool.Name].(*connectionTool); ok {
							return false // describe has checked it
						}
						t, checked := registered[tool.Name].(preflightTool)
						// Hide only a missing or misconfigured integration. Harnesses
						// list tools once per session, so a transient lookup error
						// must not drop the tool for the run; calls report it.
						return checked && errors.Is(g.available(ctx, cr, t), errCapabilityConfiguration)
					})
				}
				return result, err
			}
			call, ok := req.(*mcp.CallToolRequest)
			if method != "tools/call" || !ok || call.Params == nil {
				return next(ctx, method, req)
			}
			name := call.Params.Name
			if _, ok := registered[name]; ok {
				return next(ctx, method, req)
			}
			decision, why := CapabilityDenied, fmt.Sprintf("%s is not allowed by this agent version's capability policy", name)
			if g.sandboxes {
				why = name + " is not one of the tools this session may call"
			}
			named := g.named(cr.caps.Policy, name)
			if named != nil && !named.Enabled() {
				decision, why = CapabilityDisabled, fmt.Sprintf("%s is switched off on this Gregale region", name)
			}
			g.Metrics.observe(capabilitySource(named), decision, time.Now())
			if named != nil {
				g.record(ctx, cr.run, name, decision)
			}
			return errorResult(why), nil
		}
	}
}

// named is the tool the policy's runs know by name, switched on or not, or
// nil when there is none.
func (g *CapabilityGateway) named(policy *api.AgentCapabilityPolicy, name string) CapabilityTool {
	for _, t := range g.tools(policy) {
		if t.Name() == name {
			return t
		}
	}
	if t, ok := policy.CodeTool(name); ok {
		return codeTool{t}
	}
	return nil
}

// handler holds an approve-mode call for its decision, counts the call
// against the run's budget, then runs the tool. A denied or expired call is
// not counted.
func (g *CapabilityGateway) handler(cr capabilityRun, tool CapabilityTool) mcp.ToolHandler {
	source := capabilitySource(tool)
	var handle mcp.ToolHandler
	handle = func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		arrived := ctx
		preflight, checked := tool.(preflightTool)
		if checked {
			if problem := preflight.validateInput(cr.caps, req.Params.Arguments); problem != nil {
				return errorResult(problem.Error()), nil
			}
		}
		decision, err := g.decide(ctx, cr, tool.Name(), req.Params.Arguments)
		if err != nil {
			g.Metrics.observe(source, CapabilityFailed, time.Now())
			return nil, err
		}
		if decision.Mode == api.AgentCapabilityDeny {
			g.Metrics.observe(source, CapabilityDenied, time.Now())
			return g.refuse(ctx, cr, tool.Name(), decision.CallDecision), nil
		}
		if decision.Mode == api.AgentCapabilityApprove {
			if checked {
				if err := g.available(ctx, cr, preflight); err != nil {
					return g.chargeFailedCall(ctx, cr, tool.Name(), time.Now(), err)
				}
			}
			refused, approvalID, err := g.awaitApproval(ctx, cr, tool.Name(), decision.CallDecision, req.Params.Arguments)
			if err != nil || refused != nil {
				return refused, err
			}
			if decision.use != nil {
				decision.use.Approved = decision.use.Over
			}
			ctx = withRunToolApproval(ctx, approvalID)
		}
		began := time.Now()
		reserveCtx := ctx
		// A preflight tool prepares its own call; any other runs as listed,
		// bounded by its own timeout, with its picture when it has one.
		var image *CapabilityImage
		call := capabilityCall{caps: cr.caps, invoke: func(ctx context.Context) (string, bool, error) {
			ctx, cancel := context.WithTimeout(ctx, g.callTimeout(tool, cr.caps.Plan))
			defer cancel()
			text, picture, isError, err := callCapabilityTool(ctx, tool, cr.run, req.Params.Arguments)
			image = picture
			return text, isError, err
		}}
		if checked {
			var cancel, stop context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, g.toolTimeout())
			defer cancel()
			reserveCtx, stop = context.WithTimeout(ctx, preflight.preparationTimeout())
			defer stop()
			var err error
			call, err = preflight.prepare(reserveCtx, cr.run, req.Params.Arguments)
			if err != nil {
				return g.chargeFailedCall(ctx, cr, tool.Name(), began, err)
			}
			// Preparation may have used its whole window; the budget write
			// gets its own short deadline rather than the leftover.
			var done context.CancelFunc
			reserveCtx, done = context.WithTimeout(context.WithoutCancel(ctx), capabilityChargeTimeout)
			defer done()
		}
		budget := call.caps.Policy.ToolCallBudget(call.caps.Plan)
		reserved, err := g.reserve(reserveCtx, cr, tool.Name(), budget, req.Params.Arguments, decision.use)
		if err != nil {
			g.Metrics.observe(source, CapabilityFailed, began)
			if checked {
				return errorResult(tool.Name() + " is temporarily unavailable; try again later"), nil
			}
			return nil, fmt.Errorf("capability gateway: budget unavailable: %w", err)
		}
		switch reserved {
		case CallOverBudget:
			return g.budgetExhausted(ctx, cr, tool.Name(), budget, began), nil
		case CallOverLimit:
			// Another call took the room since this one was decided. The
			// count never goes down, so deciding again finds it over: the call
			// is refused, or a person is asked about it.
			return handle(arrived, req)
		}
		callCtx, finished := g.noteToolCall(ctx, cr, tool.Name(), req.Params.Arguments)
		text, isError, err := call.invoke(callCtx)
		if err != nil {
			finished(toolCallFailed, "")
			g.Metrics.observe(source, CapabilityFailed, began)
			return errorResult(tool.Name() + " is unavailable; try again later"), nil
		}
		if call.picture != nil {
			image = call.picture()
		}
		if err := g.taint(ctx, cr, tool.Name(), req.Params.Arguments); err != nil {
			finished(toolCallWithheld, "")
			g.Metrics.observe(source, CapabilityFailed, began)
			return errorResult(tool.Name() + " ran, but its result is withheld: Gregale could not record that this run read outside content; try again later"), nil
		}
		status := toolCallOK
		if isError {
			status = toolCallError
		}
		finished(status, text)
		g.Metrics.observe(source, CapabilityAllowed, began)
		// The timeline above has the whole result; the run gets the short one.
		text = g.Results.shorten(cr.run, tool.Name(), text)
		res := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}, IsError: isError}
		if image != nil && len(image.Data) > 0 && len(image.Data) <= api.AgentCapabilityImageMaxBytes {
			res.Content = append(res.Content, &mcp.ImageContent{MIMEType: image.MIMEType, Data: image.Data})
		}
		return res, nil
	}
	return handle
}

// callCapabilityTool runs tool, with its picture when it has one.
func callCapabilityTool(ctx context.Context, tool CapabilityTool, run AgentRunIdentity, args json.RawMessage) (string, *CapabilityImage, bool, error) {
	if pictured, ok := tool.(ImageCapabilityTool); ok {
		return pictured.CallImage(ctx, run, args)
	}
	text, isError, err := tool.Call(ctx, run, args)
	return text, nil, isError, err
}

const capabilityChargeTimeout = 2 * time.Second

// chargeFailedCall counts a call that failed its availability check or
// preparation against the run's budget, so a model retrying a broken or
// changing integration cannot loop without limit.
func (g *CapabilityGateway) chargeFailedCall(ctx context.Context, cr capabilityRun, tool string, began time.Time, cause error) (*mcp.CallToolResult, error) {
	budget := cr.caps.Policy.ToolCallBudget(cr.caps.Plan)
	charge, done := context.WithTimeout(context.WithoutCancel(ctx), capabilityChargeTimeout)
	ok, err := g.Store.ReserveToolCall(charge, cr.run, budget, true) // it never ran
	done()
	if err == nil && !ok {
		return g.budgetExhausted(ctx, cr, tool, budget, began), nil
	}
	g.Metrics.observe(capabilitySource(g.named(cr.caps.Policy, tool)), CapabilityFailed, began)
	g.note(ctx, cr.run, api.AgentRunEventToolRefused, runEvent{Tool: tool, Reason: refusedUnavailable})
	return capabilityErrorResult(tool, cause)
}

func (g *CapabilityGateway) budgetExhausted(ctx context.Context, cr capabilityRun, tool string, budget int, began time.Time) *mcp.CallToolResult {
	g.Metrics.observe(capabilitySource(g.named(cr.caps.Policy, tool)), CapabilityBudget, began)
	g.record(ctx, cr.run, tool, CapabilityBudget)
	if g.sandboxes {
		return errorResult(fmt.Sprintf("this session has used its %d tool calls for today, UTC (SandboxMCPCallsPerDayMax)", budget))
	}
	return errorResult(fmt.Sprintf("this run has used its %d tool calls (AgentToolCallsPerRunMax)", budget))
}

func (g *CapabilityGateway) toolTimeout() time.Duration {
	if g.ToolTimeout <= 0 {
		return time.Minute
	}
	return g.ToolTimeout
}

// callTimeout bounds one call of tool for an account on plan.
func (g *CapabilityGateway) callTimeout(tool CapabilityTool, plan api.Plan) time.Duration {
	if catalog, ok := tool.(CatalogCapabilityTool); ok {
		if timeout := catalog.CallTimeout(plan); timeout > 0 {
			return timeout
		}
	}
	return g.toolTimeout()
}

// longestCall is how long one of the run's requests may take when that is
// more than the relay allows by default: an approval wait, or a listed tool
// whose own timeout passes the gateway's. Zero keeps the relay's deadline.
func (g *CapabilityGateway) longestCall(caps AgentRunCapabilities) time.Duration {
	longest := g.toolTimeout()
	for _, tool := range g.listed(caps) {
		longest = max(longest, g.callTimeout(tool, caps.Plan))
	}
	switch {
	case agenttools.HoldsApprovals(caps.Policy):
		return g.approvalWait() - g.toolTimeout() + longest
	case longest > g.toolTimeout():
		return longest + time.Minute
	}
	return 0
}

// record writes a decision row. A store error does not change the answer:
// the call was refused either way.
func (g *CapabilityGateway) record(ctx context.Context, run AgentRunIdentity, tool, decision string) {
	_ = g.Store.RecordDecision(context.WithoutCancel(ctx), run, tool, decision)
	g.note(ctx, run, api.AgentRunEventToolRefused, runEvent{Tool: tool, Reason: decision})
}

func errorResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}, IsError: true}
}
