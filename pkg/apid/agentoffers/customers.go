package agentoffers

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/edgevalidate"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// The customer's side of the agents a seller offers (ADR-20261222164500
// slice 4). A customer calls with its tenant token, which names the tenant:
// no request can name another. Anything it may not see answers 404.

// CustomerStore is the state behind the customer's routes.
type CustomerStore interface {
	CustomerAgents(ctx context.Context, accountID, tenantID string) ([]agentstore.CustomerAgent, error)
	CustomerUsage(ctx context.Context, accountID, tenantID string) (agentstore.CustomerUsage, error)
	AdmitCustomerRun(ctx context.Context, accountID, tenantID string, in agentstore.NewCustomerRun, plan api.Plan) (agentstore.CustomerRun, bool, error)
	RecordCustomerLimit(ctx context.Context, accountID, tenantID, agent string, refusal error) error
	PruneCustomerLimits(ctx context.Context) error
	CustomerRun(ctx context.Context, accountID, tenantID, runID string) (agentstore.CustomerRun, error)
	CustomerRuns(ctx context.Context, accountID, tenantID, agent, before string, limit int) ([]agentstore.CustomerRun, error)
	CancelCustomerRun(ctx context.Context, accountID, tenantID, runID string) (agentstore.CustomerRun, error)
	CustomerApprovals(ctx context.Context, accountID, tenantID, runID string) ([]agentstore.Approval, error)
	DecideCustomerApproval(ctx context.Context, accountID, tenantID, runID, approvalID, decision, note string) (agentstore.Approval, error)
	RunEvents(ctx context.Context, accountID, runID string, after int64, limit int) (agentstore.RunEvents, error)
	RunOutputs(ctx context.Context, accountID, runID string) (agentstore.Outputs, error)
	CustomerSettings(ctx context.Context, accountID, tenantID string) (agentstore.CustomerSettings, error)
	EffectiveCustomerSettings(ctx context.Context, accountID, tenantID string) (agentstore.EffectiveSettings, error)
	PutCustomerSettings(ctx context.Context, accountID, tenantID string, in agentstore.CustomerSettings) (agentstore.CustomerSettings, error)
}

const (
	runPageDefault = 50
	busyRetrySec   = "60"
)

// customer is one customer's request.
type customer struct {
	s        *Service
	w        http.ResponseWriter
	r        *http.Request
	acct     state.Account
	tenantID string
	store    Store
	// agent is the agent the request names, if any.
	agent string
	// visitor is set when nobody signed in: the tenant is then the one all of
	// the seller's visitors share.
	visitor *agentstore.PageSession
}

func (s *Service) customer(w http.ResponseWriter, r *http.Request, acct state.Account) (customer, bool) {
	tenantID, ok := httpkit.PlatformTenantSelfID(w, r)
	if !ok {
		return customer{}, false
	}
	store, ok := s.offers(w, acct)
	w.Header().Set("Cache-Control", "private, no-store")
	return customer{s: s, w: w, r: r, acct: acct, tenantID: tenantID, store: store, agent: r.PathValue("agent"), visitor: visitorOf(r)}, ok
}

func (c customer) write(status int, v any) { httpkit.WriteJSON(c.w, status, v) }

func (c customer) fail(ctx context.Context, operation string, err error) {
	api.WriteProblem(c.w, c.problem(ctx, operation, err))
}

// run reads the run the path names; on false it has written the problem.
func (c customer) run(ctx context.Context) (agentstore.CustomerRun, bool) {
	run, err := c.store.CustomerRun(ctx, c.acct.ID, c.tenantID, c.r.PathValue("id"))
	if err != nil {
		c.fail(ctx, "customer_agent_run.get", err)
	}
	return run, err == nil
}

// ListSelfAgents handles GET /v1/platform-tenant-self/agents.
func (s *Service) ListSelfAgents(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	list, err := c.store.CustomerAgents(r.Context(), acct.ID, c.tenantID)
	if err != nil {
		c.fail(r.Context(), "customer_agent.list", err)
		return
	}
	connected, err := s.connected(r.Context(), acct.ID, c.tenantID)
	if err != nil {
		c.fail(r.Context(), "customer_agent.list", err)
		return
	}
	out := api.CustomerAgentList{Items: make([]api.CustomerAgent, 0, len(list))}
	for _, a := range list {
		item := api.CustomerAgent{Agent: a.AgentName, Title: a.Title, Description: a.Description,
			Pricing: customerPricing(a), ModelKey: a.ModelKey, CanStart: a.CanStart,
			IncludedRunsPerMonth: a.IncludedRunsPerMonth, IncludedRunsUsed: a.IncludedRunsUsed, MaxRunsPerDay: a.MaxRunsPerDay, MaxConcurrent: a.MaxConcurrent,
			TrialRunsLeft: a.TrialRunsLeft, Files: cmp.Or(a.Files, api.AgentOfferFilesNone), Chat: a.Chat && s.Host.ChatOn(acct),
			ChatPricing: cmp.Or(a.ChatPricing, api.AgentChatPerMessage), ChatMessagesMax: a.ChatMessagesMax, ChatPerson: a.ChatPerson}
		if a.InputSchema != "" {
			item.InputSchema = json.RawMessage(a.InputSchema)
		}
		needs, err := a.OfferConnections()
		if err != nil {
			c.fail(r.Context(), "customer_agent.list", err)
			return
		}
		for _, need := range needs {
			if !connected.covers(need) {
				item.NeedsConnections = append(item.NeedsConnections, need.Provider)
			}
		}
		out.Items = append(out.Items, item)
	}
	c.write(http.StatusOK, out)
}

func customerPricing(a agentstore.CustomerAgent) api.CustomerAgentPricing {
	out := api.CustomerAgentPricing{Model: a.PricingModel, MaxRunMillicents: a.MaxRunMillicents, ChargeFailedRuns: a.ChargeFailedRuns, ChargeFailedChecks: a.ChargesFailedChecks()}
	if a.PricingModel == api.AgentPricingPerRun {
		out.PriceMillicents = &a.PriceMillicents
	}
	return out
}

// GetSelfUsage handles GET /v1/platform-tenant-self/agent-usage.
func (s *Service) GetSelfUsage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	u, err := c.store.CustomerUsage(r.Context(), acct.ID, c.tenantID)
	if err != nil {
		c.fail(r.Context(), "customer_agent_usage.get", err)
		return
	}
	c.write(http.StatusOK, api.CustomerAgentUsage{Currency: api.BillingCurrency, Month: time.Now().UTC().Format("2006-01"), Runs: u.Runs,
		ChargedMillicents: u.ChargedMillicents, Started: api.CustomerAgentStartedUsage{ChargedMillicents: u.StartedChargedMillicents,
			ReservedMillicents: u.StartedReservedMillicents, LimitMillicents: u.StartedLimitMillicents}})
}

// CreateSelfRun handles POST /v1/platform-tenant-self/agents/{agent}/runs. A
// new run answers 202; a dedupe key already used answers 200 with its run.
func (s *Service) CreateSelfRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	var body api.CreateCustomerAgentRunRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.AgentCustomerInputBytes+requestMaxBytes) {
		return
	}
	inputs, prob := customerInputs(body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	run, existing, err := c.store.AdmitCustomerRun(r.Context(), acct.ID, c.tenantID, agentstore.NewCustomerRun{Agent: c.agent, DedupeKey: body.DedupeKey,
		Inputs: inputs, FilesID: body.FilesID, CheckInputs: func(schema string) error { return checkInputs(schema, inputs) }}, acct.Plan)
	if err != nil {
		c.limitReached(r.Context(), err)
		c.fail(r.Context(), "customer_agent_run.create", err)
		return
	}
	if existing {
		c.write(http.StatusOK, customerRunJSON(run))
		return
	}
	s.Host.Audit(r.Context(), "agent_run.created", acct.ID, map[string]any{"run_id": run.ID, "agent": run.AgentName, "tenant_id": c.tenantID, "by": "tenant"})
	c.write(http.StatusAccepted, customerRunJSON(run))
}

// limitReached tells the seller and the customer over webhooks that a limit
// refused a run. The refusal stands whether or not that works.
func (c customer) limitReached(ctx context.Context, refusal error) {
	if err := c.store.RecordCustomerLimit(ctx, c.acct.ID, c.tenantID, c.agent, refusal); err != nil {
		c.s.Host.Log().Warn("agent offers: announce a reached limit", "account_id", c.acct.ID, "tenant_id", c.tenantID, "err", err)
	}
}

// customerInputs checks the parts of a start that need no offer. It returns
// the inputs as they are both checked and stored: one value per key, and
// text Postgres can keep.
func customerInputs(body api.CreateCustomerAgentRunRequest) (json.RawMessage, *api.Problem) {
	if k := body.DedupeKey; len(k) > agentstore.CustomerDedupeKeyMaxLen || !utf8.ValidString(k) || strings.ContainsFunc(k, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return nil, api.ErrValidation(fmt.Sprintf("dedupe_key must be at most %d bytes of printable text", agentstore.CustomerDedupeKeyMaxLen))
	}
	if len(body.Inputs) > api.AgentCustomerInputBytes {
		return nil, api.NewProblem(http.StatusRequestEntityTooLarge, api.CodeAgentInputsInvalid, "Inputs too large",
			fmt.Sprintf("inputs must be a JSON object of at most %d bytes", api.AgentCustomerInputBytes)).
			WithLimit(api.AgentCustomerInputBytes, int64(len(body.Inputs)))
	}
	dec := json.NewDecoder(bytes.NewReader(body.Inputs))
	dec.UseNumber()
	var object map[string]any
	if dec.Decode(&object) != nil || object == nil {
		return nil, api.ErrValidation("inputs must be a JSON object")
	}
	inputs, err := json.Marshal(object)
	if err != nil || bytes.Contains(inputs, []byte(`\u0000`)) {
		return nil, api.ErrValidation("inputs must not contain NUL characters")
	}
	return inputs, nil
}

func checkInputs(schema string, inputs json.RawMessage) error {
	compiled, err := edgevalidate.Compile([]byte(schema), false)
	if err != nil {
		return fmt.Errorf("compile the offer's input_schema: %w", err)
	}
	field, err := compiled.Validate(inputs)
	if err != nil {
		return fmt.Errorf("check inputs: %w", err)
	}
	if field != nil {
		at := field.Field
		if at == "" {
			at = "/"
		}
		return &agentstore.CustomerInputError{Reason: fmt.Sprintf("at %s: %s", at, field.Got)}
	}
	return nil
}

// offerSchema checks an offer's input_schema and returns it compacted, with
// its properties in the seller's order.
func offerSchema(raw json.RawMessage) (string, *api.Problem) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return "", nil
	}
	var root struct {
		Type any `json:"type"`
	}
	var out bytes.Buffer
	if !utf8.Valid(raw) || json.Unmarshal(raw, &root) != nil || root.Type != "object" || json.Compact(&out, raw) != nil {
		return "", api.ErrValidation(`input_schema must be a JSON Schema with "type": "object" at its root`)
	}
	if out.Len() > api.AgentOfferSchemaMaxBytes {
		return "", api.ErrValidation(fmt.Sprintf("input_schema must be at most %d bytes", api.AgentOfferSchemaMaxBytes))
	}
	if _, err := edgevalidate.Compile(out.Bytes(), false); err != nil {
		return "", api.ErrValidation("input_schema cannot be used: " + err.Error())
	}
	return out.String(), nil
}

// ListSelfRuns handles GET /v1/platform-tenant-self/agent-runs, newest first.
func (s *Service) ListSelfRuns(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	limit, prob := runPage(r)
	before := r.URL.Query().Get("before")
	if prob == nil && before != "" && uuid.Validate(before) != nil {
		prob = api.ErrValidation("before must be the next_before of an earlier page")
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	runs, err := c.store.CustomerRuns(r.Context(), acct.ID, c.tenantID, r.URL.Query().Get("agent"), before, limit+1)
	if err != nil {
		c.fail(r.Context(), "customer_agent_run.list", err)
		return
	}
	out := api.CustomerAgentRunList{Items: make([]api.CustomerAgentRun, 0, min(len(runs), limit))}
	for i, run := range runs {
		if i == limit {
			out.NextBefore = runs[i-1].ID
			break
		}
		out.Items = append(out.Items, customerRunJSON(run))
	}
	c.write(http.StatusOK, out)
}

func runPage(r *http.Request) (int, *api.Problem) {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return runPageDefault, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > api.AgentListPageMax {
		return 0, api.ErrValidation(fmt.Sprintf("limit must be 1 to %d", api.AgentListPageMax))
	}
	return n, nil
}

// GetSelfRun handles GET /v1/platform-tenant-self/agent-runs/{id}.
func (s *Service) GetSelfRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if c, ok := s.customer(w, r, acct); ok {
		if run, ok := c.run(r.Context()); ok {
			out := customerRunJSON(run)
			c.addRating(r.Context(), &out)
			c.write(http.StatusOK, out)
		}
	}
}

// CancelSelfRun handles DELETE /v1/platform-tenant-self/agent-runs/{id}: a
// customer cancels only what it started.
func (s *Service) CancelSelfRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	run, err := c.store.CancelCustomerRun(r.Context(), acct.ID, c.tenantID, r.PathValue("id"))
	if err != nil {
		c.fail(r.Context(), "customer_agent_run.cancel", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_run.cancel_requested", acct.ID, map[string]any{"run_id": run.ID, "tenant_id": c.tenantID, "by": "tenant"})
	c.write(http.StatusOK, customerRunJSON(run))
}

// GetSelfRunOutputs handles
// GET /v1/platform-tenant-self/agent-runs/{id}/outputs.
func (s *Service) GetSelfRunOutputs(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	outputs, _, ok := c.outputs(r.Context())
	if !ok {
		return
	}
	out := api.CustomerAgentRunOutputs{Result: outputs.Result, Files: make([]api.AgentOutputFile, 0, len(outputs.Files))}
	for _, f := range outputs.Files {
		out.Files = append(out.Files, api.AgentOutputFile{Name: f.Name, Size: f.Size, SHA256: f.SHA256})
	}
	c.write(http.StatusOK, out)
}

// GetSelfRunFile handles
// GET /v1/platform-tenant-self/agent-runs/{id}/outputs/files/{name...}.
func (s *Service) GetSelfRunFile(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if c, ok := s.customer(w, r, acct); ok {
		if outputs, runID, ok := c.outputs(r.Context()); ok {
			s.Host.ServeRunFile(w, r, runID, r.PathValue("name"), outputs.Files)
		}
	}
}

// outputs reads what a finished run left; a run that left nothing has empty
// outputs. On false it has written the problem.
func (c customer) outputs(ctx context.Context) (agentstore.Outputs, string, bool) {
	run, ok := c.run(ctx)
	if !ok {
		return agentstore.Outputs{}, "", false
	}
	if !run.Terminal() {
		api.WriteProblem(c.w, api.NewProblem(http.StatusConflict, api.CodeAgentRunNotFinished, "Run not finished", "the run has no outputs until it finishes"))
		return agentstore.Outputs{}, "", false
	}
	out, err := c.store.RunOutputs(ctx, c.acct.ID, run.ID)
	if err != nil && !errors.Is(err, agentstore.ErrNotFound) {
		c.fail(ctx, "customer_agent_run.outputs", err)
		return agentstore.Outputs{}, "", false
	}
	return out, run.ID, true
}

// ListSelfRunEvents handles
// GET /v1/platform-tenant-self/agent-runs/{id}/events: the reduced timeline.
func (s *Service) ListSelfRunEvents(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	limit, prob := runPage(r)
	var after int64
	if raw := r.URL.Query().Get("after"); prob == nil && raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 {
			prob = api.ErrValidation("after must be a non-negative integer")
		}
		after = n
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	run, ok := c.run(r.Context())
	if !ok {
		return
	}
	// Events first: an approval asked for in between is then in the list.
	events, err := c.store.RunEvents(r.Context(), acct.ID, run.ID, after, limit)
	if err != nil {
		c.fail(r.Context(), "customer_agent_run.events", err)
		return
	}
	approvals, err := c.store.CustomerApprovals(r.Context(), acct.ID, c.tenantID, run.ID)
	if err != nil {
		c.fail(r.Context(), "customer_agent_run.events", err)
		return
	}
	c.write(http.StatusOK, customerEvents(events, approvals, after, limit))
}

func customerEvents(events agentstore.RunEvents, approvals []agentstore.Approval, after int64, limit int) api.CustomerAgentRunEventList {
	mine := make(map[string]bool, len(approvals))
	for _, a := range approvals {
		mine[a.ID] = true
	}
	out := api.CustomerAgentRunEventList{Items: []api.CustomerAgentRunEvent{}, NextAfter: after, Finished: events.Finished && len(events.Items) < limit}
	for _, e := range events.Items {
		out.NextAfter = e.Seq
		var data struct {
			State       string `json:"state"`
			OutcomeCode string `json:"outcome_code"`
			ApprovalID  string `json:"approval_id"`
		}
		if json.Unmarshal(e.Data, &data) != nil {
			continue
		}
		item := api.CustomerAgentRunEvent{Seq: e.Seq, Type: e.Type, At: e.At}
		switch e.Type {
		case api.AgentRunEventState:
			// These follow starting, which already reads as running.
			if data.State == agentstore.StateRunning || data.State == agentstore.StateVerifying || data.State == agentstore.StateDelivering {
				continue
			}
			item.State = agentstore.CustomerRunState(data.State, data.OutcomeCode)
		case api.AgentRunEventCancelRequested:
		case api.AgentRunEventApprovalRequested, api.AgentRunEventApprovalClosed:
			if !mine[data.ApprovalID] {
				continue
			}
			item.ApprovalID = data.ApprovalID
		default:
			continue
		}
		out.Items = append(out.Items, item)
	}
	return out
}

func customerRunJSON(run agentstore.CustomerRun) api.CustomerAgentRun {
	out := api.CustomerAgentRun{ID: run.ID, Agent: run.AgentName, Title: run.Title, State: agentstore.CustomerRunState(run.State, run.OutcomeCode),
		StartedByCustomer: run.CustomerStarted, Scheduled: run.Scheduled, Inputs: run.Inputs, Files: filesJSON(run.Files), ConversationID: run.ConversationID, DedupeKey: run.DedupeKey, CancelRequestedAt: run.CancelRequestedAt,
		QueuedAt: run.QueuedAt, StartedAt: run.StartedAt, FinishedAt: run.FinishedAt, OutcomeCheckStatus: run.CheckStatus}
	if ch := run.Charge; ch != nil {
		out.Charge = &api.CustomerAgentRunCharge{AmountMillicents: ch.AmountMillicents, Reason: ch.Reason, Waived: ch.Waived,
			CanDispute: ch.AmountMillicents > 0 && !ch.Waived && ch.Dispute == nil && run.FinishedAt != nil && state.AgentChargeDisputable(*run.FinishedAt, time.Now())}
		if d := ch.Dispute; d != nil {
			out.Charge.Dispute = &api.AgentRunChargeDispute{State: d.State, Reason: d.Reason, Reply: d.Reply, DisputedAt: d.OpenedAt, DecidedAt: d.DecidedAt}
		}
	}
	return out
}

// ListSelfApprovals handles
// GET /v1/platform-tenant-self/agent-runs/{id}/approvals.
func (s *Service) ListSelfApprovals(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	approvals, err := c.store.CustomerApprovals(r.Context(), acct.ID, c.tenantID, r.PathValue("id"))
	if err != nil {
		c.fail(r.Context(), "customer_agent_approval.list", err)
		return
	}
	now := time.Now()
	out := api.CustomerAgentRunApprovalList{Items: make([]api.CustomerAgentRunApproval, 0, len(approvals))}
	for _, a := range approvals {
		out.Items = append(out.Items, customerApprovalJSON(a, now))
	}
	c.write(http.StatusOK, out)
}

// DecideSelfApproval handles
// POST /v1/platform-tenant-self/agent-runs/{id}/approvals/{approval_id}.
func (s *Service) DecideSelfApproval(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	var body api.DecideAgentRunApprovalRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	if body.Decision != api.AgentRunApprovalDecisionApprove && body.Decision != api.AgentRunApprovalDecisionDeny {
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("decision must be %q or %q", api.AgentRunApprovalDecisionApprove, api.AgentRunApprovalDecisionDeny)))
		return
	}
	if len(body.Note) > api.AgentRunApprovalNoteMaxBytes || !utf8.ValidString(body.Note) || strings.ContainsRune(body.Note, 0) {
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("note must be text of at most %d bytes", api.AgentRunApprovalNoteMaxBytes)))
		return
	}
	a, err := c.store.DecideCustomerApproval(r.Context(), acct.ID, c.tenantID, r.PathValue("id"), r.PathValue("approval_id"), body.Decision, body.Note)
	if err != nil {
		c.fail(r.Context(), "customer_agent_approval.decide", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_run.approval_decided", acct.ID, map[string]any{"run_id": a.RunID, "approval_id": a.ID, "tool": a.Tool,
		"decision": body.Decision, "tenant_id": c.tenantID, "by": "tenant"})
	c.write(http.StatusOK, customerApprovalJSON(a, time.Now()))
}

func customerApprovalJSON(a agentstore.Approval, now time.Time) api.CustomerAgentRunApproval {
	return api.CustomerAgentRunApproval{ID: a.ID, RunID: a.RunID, Tool: a.Tool, ArgumentsSummary: a.ArgumentsSummary,
		ArgumentsIncomplete: api.AgentRunArgumentsIncomplete(a.ArgumentsSummary, a.ArgumentsSHA256), State: a.State(now),
		CreatedAt: a.CreatedAt, ExpiresAt: a.ExpiresAt, DecidedAt: a.DecidedAt}
}

// problem is what a customer learns of a refusal: its own limits in full,
// and of the seller's only that the agent is busy or cannot run.
func (c customer) problem(ctx context.Context, operation string, err error) *api.Problem {
	if p := c.visitorProblem(err); p != nil {
		return p
	}
	if p := c.startProblem(ctx, err); p != nil {
		return p
	}
	refuse := func(status int, code, title, detail string) *api.Problem {
		return api.NewProblem(status, code, title, detail)
	}
	switch {
	case errors.Is(err, agentstore.ErrScheduleNotFound):
		return refuse(http.StatusNotFound, api.CodeAgentScheduleNotFound, "Schedule not found", "you have no such schedule")
	case errors.Is(err, agentstore.ErrConversationNotFound):
		return refuse(http.StatusNotFound, api.CodeAgentConversationNotFound, "Conversation not found",
			fmt.Sprintf("you have no such conversation, or it was deleted or ended %d days after its last message", api.AgentConversationRetentionDays))
	case errors.Is(err, agentstore.ErrConversationBusy):
		return refuse(http.StatusConflict, api.CodeAgentConversationBusy, "Agent is working",
			"a message can be replaced once the agent has answered; stop it first if you do not want the answer")
	case errors.Is(err, agentstore.ErrPersonOff), errors.Is(err, agentstore.ErrInboxEmpty):
		return refuse(http.StatusConflict, api.CodeAgentChatPersonOff, "Nobody to ask", "no person can join this conversation; go on with the agent, or contact whoever sells it to you")
	case errors.Is(err, agentstore.ErrPersonHasChat):
		return refuse(http.StatusConflict, api.CodeAgentChatPersonHas, "A person has this conversation", "a message cannot be changed while a person answers you; write another one")
	case errors.Is(err, agentstore.ErrMessageNotLast):
		return refuse(http.StatusConflict, api.CodeAgentMessageNotLast, "Not the last message",
			"replaces must be the seq of your last message in this conversation")
	case errors.Is(err, agentstore.ErrConversationFull):
		return refuse(http.StatusConflict, api.CodeAgentConversationFull, "Conversation full",
			"the conversation holds all the messages it can; start another")
	case errors.Is(err, agentstore.ErrEmailNotFound):
		return refuse(http.StatusNotFound, api.CodeAgentEmailNotFound, "No email address", "you set no address for run emails")
	case errors.Is(err, agentstore.ErrBeforeNotFound):
		return api.ErrValidation("before must be the next_before of an earlier page")
	case errors.Is(err, agentstore.ErrApprovalNotFound):
		return refuse(http.StatusNotFound, api.CodeAgentRunNotFound, "Approval not found", "the run has no such approval for you to decide")
	case errors.Is(err, agentstore.ErrApprovalClosed):
		return refuse(http.StatusConflict, api.CodeAgentRunApprovalClosed, "Approval closed", "the approval was already decided or has expired")
	case errors.Is(err, agentstore.ErrCustomerRunNotOwn):
		return refuse(http.StatusForbidden, api.CodeAgentRunSellerOwned, "Run not yours to cancel", "you can cancel only the runs you started")
	case errors.Is(err, agentstore.ErrFinished):
		return refuse(http.StatusConflict, api.CodeAgentRunFinished, "Run already finished", "a finished run cannot be cancelled")
	case errors.Is(err, agentstore.ErrNotFound):
		return refuse(http.StatusNotFound, api.CodeAgentRunNotFound, "Run not found", "you have no such agent run")
	case errors.Is(err, state.ErrAgentRunChargeFree):
		return refuse(http.StatusConflict, api.CodeAgentChargeFree, "Nothing to dispute", "the run cost you nothing")
	case errors.Is(err, state.ErrNotFound):
		return refuse(http.StatusNotFound, api.CodeAgentChargeNotFound, "Not charged yet", "the run has no charge yet; a run is charged within a few minutes of finishing")
	case disputeProblem(err) != nil:
		return disputeProblem(err)
	}
	return httpkit.CustomerInternalProblem(c.s.Host.Log(), operation, "the agent request could not be completed", "retry the request", err)
}

// startProblem maps the refusals of a customer's start, nil for any other
// error.
func (c customer) startProblem(ctx context.Context, err error) *api.Problem {
	var limit *agentstore.CustomerLimitError
	var account *agentstore.LimitError
	var input *agentstore.CustomerInputError
	var key *agentstore.CustomerKeyError
	var connection *agentstore.CustomerConnectionError
	switch {
	case errors.As(err, &limit):
		p := api.ErrAgentCustomerLimit(limit.Limit, limit.Max, limit.Observed)
		if limit.Limit == agentstore.CustomerLimitAgentPerDay || limit.Limit == agentstore.CustomerLimitAgentConcurrent {
			p.UpgradeURL = c.upgradeLink(ctx)
		}
		return p
	case errors.As(err, &account), errors.Is(err, agentstore.ErrCustomerShareFull):
		return api.NewProblem(http.StatusTooManyRequests, api.CodeAgentStartsBusy, "Agent busy", "the agent cannot take more runs now; try again later").
			WithHeader("Retry-After", busyRetrySec)
	case errors.As(err, &input):
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentInputsInvalid, "Inputs not valid", "inputs do not match the agent's input_schema "+input.Reason)
	case errors.As(err, &key):
		return api.NewProblem(http.StatusConflict, api.CodeAgentCustomerKeyRequired, "Model key required",
			"the agent runs on your own model key; store one for "+strings.Join(key.Providers, ", ")+" first")
	case errors.As(err, &connection):
		return api.NewProblem(http.StatusConflict, api.CodeAgentConnectionRequired, "Account connection required",
			"the agent works on your account at "+providerNames(connection.Providers)+"; connect it on your agents page first")
	case errors.Is(err, agentstore.ErrPlanExcludesAgent):
		p := api.NewProblem(http.StatusForbidden, api.CodeAgentNotInPlan, "Agent not in your plan", "your plan does not include this agent")
		p.UpgradeURL = c.upgradeLink(ctx)
		return p
	case errors.Is(err, agentstore.ErrCustomerStartsPaused):
		return api.NewProblem(http.StatusConflict, api.CodeAgentStartsPaused, "Agent runs paused", "new runs are paused; runs already started continue")
	case errors.Is(err, agentstore.ErrTenantSpendHeld):
		return api.NewProblem(http.StatusPaymentRequired, api.CodeAgentSpendHeld, "Spending on hold", "you reached your spend cap or have an overdue invoice")
	case errors.Is(err, agentstore.ErrCustomerPaymentRequired):
		return api.NewProblem(http.StatusPaymentRequired, api.CodeAgentPaymentRequired, "Payment needed",
			"you have no free runs left; paid runs start when you save a card or the seller approves you")
	case errors.Is(err, agentstore.ErrTenantInactive), errors.Is(err, agentstore.ErrTenantNotFound):
		return api.NewProblem(http.StatusConflict, api.CodeAgentTenantInactive, "Account not active", "your account is suspended")
	case errors.Is(err, agentstore.ErrCustomerFilesOff):
		return filesInvalid(http.StatusConflict, "the agent takes no files")
	case errors.Is(err, agentstore.ErrCustomerFilesRequired):
		return filesInvalid(http.StatusUnprocessableEntity, "the agent needs files; upload them and name the upload in files_id")
	case errors.Is(err, agentstore.ErrCustomerFilesNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeAgentFilesNotFound, "Upload not found", "you have no such upload, or it expired; upload the files again")
	case errors.Is(err, agentstore.ErrCustomerChatOff):
		return chatOff("this agent is not offered for conversations; start a run instead")
	case errors.Is(err, agentstore.ErrCustomerStartOff), errors.Is(err, agentstore.ErrOfferNotFound):
		return offerNotFound()
	case errors.Is(err, agentstore.ErrNotFound) && c.agent != "":
		return offerNotFound()
	}
	return c.unavailable(err)
}

// upgradeLink is empty for a scheduled run: nobody is there to follow it.
func (c customer) upgradeLink(ctx context.Context) string {
	if c.r == nil {
		return ""
	}
	return c.s.Host.UpgradeLink(ctx, c.acct.ID, c.tenantID)
}

func offerNotFound() *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeAgentOfferNotFound, "Agent not found", "there is no such agent for you to start")
}

// unavailable answers what only the seller can fix, which is logged for it
// rather than told to its customer.
func (c customer) unavailable(err error) *api.Problem {
	var integration *agentstore.IntegrationError
	broken := errors.As(err, &integration)
	for _, target := range []error{agentstore.ErrSearchIntegration, agentstore.ErrCustomerKeyIntegration, agentstore.ErrTenantCurrency,
		agentstore.ErrPresetNotOfferable, agentstore.ErrDeliveryTargetMissing, agentstore.ErrDeliveryCheckoutMissing, agentstore.ErrBucketNotFound, agentstore.ErrContextUnavailable, agentstore.ErrNotReleased} {
		broken = broken || errors.Is(err, target)
	}
	if !broken {
		return nil
	}
	c.s.Host.Log().Warn("agent offers: a customer could not start an agent", "account_id", c.acct.ID, "tenant_id", c.tenantID,
		"agent", c.agent, "err", err)
	return api.NewProblem(http.StatusConflict, api.CodeAgentUnavailable, "Agent unavailable", "the agent cannot run as it is set up now; contact whoever sells it to you")
}
