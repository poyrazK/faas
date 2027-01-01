package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// The customer's side of a sold agent (ADR-20261222164500 slice 4): a
// platform tenant sees the agents its plan lists and its own runs, and
// starts runs within the seller's limits.

var (
	// ErrCustomerStartOff means the agent is not offered for customers to
	// start.
	ErrCustomerStartOff = errors.New("agents: customers cannot start this agent")
	// ErrCustomerStartsPaused means the seller stopped its customers' starts.
	ErrCustomerStartsPaused = errors.New("agents: customer starts are paused")
	// ErrPlanExcludesAgent means the tenant's plan does not list the agent.
	ErrPlanExcludesAgent = errors.New("agents: the tenant's plan does not list the agent")
	// ErrCustomerPaymentRequired means the tenant signed up by itself and has
	// neither saved a card nor been approved, so it gets only free runs.
	ErrCustomerPaymentRequired = errors.New("agents: the tenant may only start free runs")
	// ErrTenantSpendHeld means the tenant reached its spend cap or has an
	// overdue invoice.
	ErrTenantSpendHeld = errors.New("agents: the tenant's spending is on hold")
	// ErrCustomerShareFull means customers' runs already take their share of
	// the account's queue or day.
	ErrCustomerShareFull = errors.New("agents: customers' runs use their share of the account")
	// ErrCustomerDayFull is that share of the account's runs a day: it is free
	// again at midnight UTC, not when a run ends.
	ErrCustomerDayFull = fmt.Errorf("%w today", ErrCustomerShareFull)
	// ErrCustomerRunNotOwn means the seller started the run, so only the
	// seller cancels it.
	ErrCustomerRunNotOwn = errors.New("agents: the run was not started by the customer")
	// ErrApprovalNotFound means the run has no such approval for the tenant.
	ErrApprovalNotFound = errors.New("agents: approval not found")
	// ErrBeforeNotFound means a listing's cursor names no run of the tenant.
	ErrBeforeNotFound = errors.New("agents: unknown cursor")
)

// CustomerConnectionError names the providers a customer must connect before
// the agent can run for it.
type CustomerConnectionError struct{ Providers []string }

func (e *CustomerConnectionError) Error() string {
	return "agents: the tenant has not connected " + strings.Join(e.Providers, ", ")
}

// CustomerInputError says why a customer's inputs do not fit the offer.
type CustomerInputError struct{ Reason string }

func (e *CustomerInputError) Error() string { return "agents: inputs " + e.Reason }

// Limits a customer's own starts can reach.
const (
	CustomerLimitAgentPerDay     = "max_runs_per_day"
	CustomerLimitAgentConcurrent = "max_concurrent"
	CustomerLimitStartsPerDay    = "agent_starts_per_day"
	CustomerLimitMonthlySpend    = "agent_monthly_spend_millicents"
)

// CustomerLimitError reports the limit a customer's start would pass.
type CustomerLimitError struct {
	Limit         string
	Max, Observed int64
}

func (e *CustomerLimitError) Error() string {
	return fmt.Sprintf("agents: customer limit %s is %d, observed %d", e.Limit, e.Max, e.Observed)
}

// customerDedupePrefix keeps a customer's dedupe keys apart from the ones the
// seller's backend uses for the same customer, so a customer cannot take a
// key the seller is about to use and suppress its run.
const customerDedupePrefix = "customer:"

// CustomerDedupeKeyMaxLen bounds a customer's own dedupe key.
const CustomerDedupeKeyMaxLen = api.AgentRunDedupeKeyMaxLen - len(customerDedupePrefix)

// CustomerStart marks a run its tenant starts itself.
type CustomerStart struct {
	// CheckInputs checks the run's inputs against the schema of the offer
	// revision it is admitted under; nil when they were checked before.
	CheckInputs func(schema string) error
	// FilesID is the upload the run gets, if any.
	FilesID string
	// Scheduled: one of the tenant's schedules starts the run. Chat: it
	// answers a message of the tenant's conversation.
	Scheduled, Chat bool
	// LaterTurn: the conversation is already open, so it keeps the files it
	// was opened with, whatever the offer says about files now.
	LaterTurn bool

	// visitor: nobody signed in, so the run costs nothing.
	visitor bool
}

// NewCustomerRun is a run a tenant starts itself.
type NewCustomerRun struct {
	Agent, DedupeKey string
	Inputs           json.RawMessage
	// FilesID is one of the tenant's uploads; empty for none.
	FilesID     string
	CheckInputs func(schema string) error
}

// AdmitCustomerRun admits a run a tenant starts with its own token. The
// customer names the agent, its inputs, files and a dedupe key; everything else
// comes from the offer. The inputs are untrusted, so the run starts tainted.
func (s *Store) AdmitCustomerRun(ctx context.Context, accountID, tenantID string, in NewCustomerRun, plan api.Plan) (CustomerRun, bool, error) {
	dedupeKey := in.DedupeKey
	if dedupeKey != "" {
		dedupeKey = customerDedupePrefix + dedupeKey
	}
	run, existing, err := s.AdmitRun(ctx, Admission{AccountID: accountID, Agent: in.Agent, TenantID: tenantID, Trigger: "api",
		DedupeKey: dedupeKey, Inputs: in.Inputs, InputUntrusted: true, Limits: PlanLimits(plan),
		Customer: &CustomerStart{CheckInputs: in.CheckInputs, FilesID: in.FilesID}})
	if err != nil {
		return CustomerRun{}, false, err
	}
	out, err := s.CustomerRun(ctx, accountID, tenantID, run.ID)
	return out, existing, err
}

// checkCustomerStart applies ADR-20261222164500 §7 to a run the tenant starts
// itself. The caller holds the account's admission lock, so the counts and
// the spend cannot change before the run is inserted.
func (s *Store) checkCustomerStart(ctx context.Context, tx pgx.Tx, a Admission, offer Offer, number int) error {
	if offer.Revision == 0 || !offer.CustomerStart || offer.InputSchema == "" {
		return ErrCustomerStartOff
	}
	if a.Customer.Chat && !offer.Chat {
		return ErrCustomerChatOff
	}
	plan, err := s.q.GetCustomerPlanAgent(ctx, tx, sqlc.GetCustomerPlanAgentParams{AgentID: offer.AgentID, AccountID: a.AccountID, TenantID: a.TenantID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrPlanExcludesAgent
	}
	if err != nil {
		return fmt.Errorf("read the tenant's plan: %w", err)
	}
	settings, err := s.effectiveCustomerSettings(ctx, tx, a.AccountID, a.TenantID)
	if err != nil {
		return err
	}
	if settings.StartsPaused {
		return ErrCustomerStartsPaused
	}
	if a.Customer.CheckInputs != nil {
		if err := a.Customer.CheckInputs(offer.InputSchema); err != nil {
			return err
		}
	}
	version, err := s.version(ctx, tx, a.AccountID, offer.AgentID, number)
	if err != nil {
		return err
	}
	visitors, err := s.visitors(ctx, tx, a.AccountID, a.TenantID)
	if err != nil {
		return err
	}
	if err := visitors.checkStart(&a, version); err != nil {
		return err
	}
	missing, err := s.missingConnections(ctx, tx, a.AccountID, a.TenantID, offer.OfferSpec)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return &CustomerConnectionError{Providers: missing}
	}
	maxRun, err := s.maxRunMillicents(ctx, tx, a.AccountID, offer.OfferSpec, version)
	if err != nil {
		return err
	}
	if trial, err := s.trialRun(ctx, tx, a, offer); err != nil {
		return err
	} else if trial || a.conversationPaid {
		maxRun = 0
	}
	if maxRun > 0 {
		if err := s.checkStanding(ctx, tx, a.AccountID, a.TenantID); err != nil {
			return err
		}
	}
	return s.checkCustomerLimits(ctx, tx, a, offer.AgentID, maxRun, plan, settings.MonthlySpendMillicents)
}

// missingConnections are the offer's providers the tenant has no live
// connection to, or one that lacks a scope the offer asks for.
func (s *Store) missingConnections(ctx context.Context, db sqlc.DBTX, accountID, tenantID string, spec OfferSpec) ([]string, error) {
	want, err := spec.OfferConnections()
	if err != nil || len(want) == 0 {
		return nil, err
	}
	rows, err := s.q.ListLiveTenantConnections(ctx, db, sqlc.ListLiveTenantConnectionsParams{AccountID: accountID, TenantID: tenantID})
	if err != nil {
		return nil, fmt.Errorf("read the tenant's connections: %w", err)
	}
	var missing []string
	for _, c := range want {
		if !slices.ContainsFunc(rows, func(r sqlc.ListLiveTenantConnectionsRow) bool {
			return r.Provider == c.Provider && c.CoveredBy(r.Scopes)
		}) {
			missing = append(missing, c.Provider)
		}
	}
	return missing, nil
}

// trialRun reports whether the tenant's next run under the offer is one of
// its free ones. A message its conversation has paid for uses none, and a
// visitor's always is one. The caller holds the account's admission lock.
func (s *Store) trialRun(ctx context.Context, tx pgx.Tx, a Admission, offer Offer) (bool, error) {
	if a.Customer != nil && a.Customer.visitor {
		return true, nil
	}
	if offer.TrialRuns == 0 || a.conversationPaid {
		return false, nil
	}
	used, err := s.q.CountAgentTrialRuns(ctx, tx, sqlc.CountAgentTrialRunsParams{TenantID: a.TenantID, AgentID: offer.AgentID})
	if err != nil {
		return false, fmt.Errorf("count the tenant's free runs: %w", err)
	}
	return int(used) < offer.TrialRuns, nil
}

func (s *Store) checkCustomerLimits(ctx context.Context, tx pgx.Tx, a Admission, agentID string, maxRun int64, plan sqlc.GetCustomerPlanAgentRow, spendLimit int64) error {
	load, err := s.q.CustomerStartLoad(ctx, tx, sqlc.CustomerStartLoadParams{TenantID: a.TenantID, AgentID: agentID, AccountID: a.AccountID})
	if err != nil {
		return fmt.Errorf("read the tenant's starts: %w", err)
	}
	if load.SpendHeld {
		return ErrTenantSpendHeld
	}
	day, queue, visitor := api.AgentCustomerShare(a.Limits.RunsPerDay), api.AgentCustomerShare(a.Limits.QueuedMax), a.Customer != nil && a.Customer.visitor
	if visitor {
		// The rest of the share stays for customers who signed in.
		if int(load.AccountToday) >= api.AgentCustomerShare(day) {
			return ErrVisitorSignIn
		}
		queue = api.AgentCustomerShare(queue)
	}
	for _, l := range []struct {
		name       string
		max, count int
		applies    bool
	}{
		{CustomerLimitAgentConcurrent, int(plan.MaxConcurrent.Int32), int(load.AgentUnfinished), plan.MaxConcurrent.Valid && !visitor},
		{CustomerLimitAgentPerDay, int(plan.MaxRunsPerDay.Int32), int(load.AgentToday), plan.MaxRunsPerDay.Valid && !visitor},
		{CustomerLimitStartsPerDay, a.Limits.CustomerStartsPerDay, int(load.TenantToday), true},
	} {
		if l.applies && l.count >= l.max {
			return &CustomerLimitError{Limit: l.name, Max: int64(l.max), Observed: int64(l.count) + 1}
		}
	}
	if int(load.AccountToday) >= day {
		return ErrCustomerDayFull
	}
	if int(load.AccountQueued) >= queue {
		return ErrCustomerShareFull
	}
	if maxRun == 0 {
		return nil
	}
	spend, err := s.q.CustomerStartSpend(ctx, tx, a.TenantID)
	if err != nil {
		return fmt.Errorf("read the tenant's spend: %w", err)
	}
	// The most the run can charge counts, although the plan may include the run: which
	// runs are included is known only when they finish.
	if after := spend.ChargedMillicents + spend.ReservedMillicents + maxRun; after > spendLimit {
		return &CustomerLimitError{Limit: CustomerLimitMonthlySpend, Max: spendLimit, Observed: after}
	}
	return nil
}

// CustomerSettings are the seller's limits on runs customers start: the
// account's, or one tenant's own. A nil spend limit inherits.
type CustomerSettings struct {
	StartsPaused           bool
	MonthlySpendMillicents *int64
	// UpdatedAt is zero when nothing was set.
	UpdatedAt time.Time
}

// CustomerSettings reads the account's settings, or a tenant's own.
func (s *Store) CustomerSettings(ctx context.Context, accountID, tenantID string) (CustomerSettings, error) {
	return s.customerSettings(ctx, s.pool, accountID, tenantID)
}

func (s *Store) customerSettings(ctx context.Context, db sqlc.DBTX, accountID, tenantID string) (CustomerSettings, error) {
	row, err := s.q.GetAgentCustomerSettings(ctx, db, sqlc.GetAgentCustomerSettingsParams{AccountID: accountID, TenantID: optText(tenantID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return CustomerSettings{}, nil
	}
	if err != nil {
		return CustomerSettings{}, fmt.Errorf("read agent customer settings: %w", err)
	}
	return CustomerSettings{StartsPaused: row.StartsPaused, MonthlySpendMillicents: optInt64(row.MonthlySpendMillicents), UpdatedAt: row.UpdatedAt.Time}, nil
}

// PutCustomerSettings replaces the account's settings, or a tenant's own. It
// takes the admission lock: once it returns, no start it forbids is admitted.
func (s *Store) PutCustomerSettings(ctx context.Context, accountID, tenantID string, in CustomerSettings) (out CustomerSettings, err error) {
	err = s.locked(ctx, accountID, func(tx pgx.Tx) error {
		limit := pgtype.Int8{}
		if in.MonthlySpendMillicents != nil {
			limit = pgtype.Int8{Int64: *in.MonthlySpendMillicents, Valid: true}
		}
		row, err := s.q.PutAgentCustomerSettings(ctx, tx, sqlc.PutAgentCustomerSettingsParams{AccountID: accountID, TenantID: optText(tenantID),
			StartsPaused: in.StartsPaused, MonthlySpendMillicents: limit})
		if err != nil {
			return fmt.Errorf("save agent customer settings: %w", err)
		}
		out = CustomerSettings{StartsPaused: row.StartsPaused, MonthlySpendMillicents: optInt64(row.MonthlySpendMillicents), UpdatedAt: row.UpdatedAt.Time}
		return nil
	})
	return out, err
}

// EffectiveSettings are the limits that apply to a tenant's own starts.
type EffectiveSettings struct {
	StartsPaused           bool
	MonthlySpendMillicents int64
}

// EffectiveCustomerSettings is what applies to a tenant, or to a customer
// without settings of its own when tenantID is empty.
func (s *Store) EffectiveCustomerSettings(ctx context.Context, accountID, tenantID string) (EffectiveSettings, error) {
	return s.effectiveCustomerSettings(ctx, s.pool, accountID, tenantID)
}

// effectiveCustomerSettings is what applies to a tenant: paused when either
// row says so, and the closest spend limit set.
func (s *Store) effectiveCustomerSettings(ctx context.Context, db sqlc.DBTX, accountID, tenantID string) (EffectiveSettings, error) {
	out := EffectiveSettings{MonthlySpendMillicents: api.AgentCustomerMonthlySpendDefaultCents * api.MillicentsPerCent}
	for _, id := range []string{"", tenantID} {
		row, err := s.customerSettings(ctx, db, accountID, id)
		if err != nil {
			return EffectiveSettings{}, err
		}
		out.StartsPaused = out.StartsPaused || row.StartsPaused
		if row.MonthlySpendMillicents != nil {
			out.MonthlySpendMillicents = *row.MonthlySpendMillicents
		}
	}
	return out, nil
}

// CustomerAgent is an offered agent the tenant's plan lists.
type CustomerAgent struct {
	OfferSpec
	PlanAgent
	IncludedRunsUsed int64
	// TrialRunsLeft is how many more runs the customer gets free.
	TrialRunsLeft int
	// CanStart: the offer lets customers start it and starts are not paused.
	CanStart bool
	// MaxRunMillicents is the most a run started now can cost; nil when the
	// agent has no version to run.
	MaxRunMillicents *int64
}

// CustomerAgents lists the agents a tenant's plan lists and the seller
// offers, by name.
func (s *Store) CustomerAgents(ctx context.Context, accountID, tenantID string) ([]CustomerAgent, error) {
	settings, err := s.effectiveCustomerSettings(ctx, s.pool, accountID, tenantID)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListCustomerAgents(ctx, s.pool, sqlc.ListCustomerAgentsParams{TenantID: tenantID, AccountID: accountID})
	if err != nil {
		return nil, fmt.Errorf("list the tenant's agents: %w", err)
	}
	offers := make([]*Offer, 0, len(rows))
	for _, r := range rows {
		offers = append(offers, &Offer{AgentName: r.AgentName, OfferSpec: OfferSpec{Title: r.Title, Description: r.Description, Version: int(r.AgentVersion),
			PricingModel: r.PricingModel, PriceMillicents: r.PriceMillicents, AIMarkupBasisPoints: int64(r.AiMarkupBasisPoints),
			ComputeMillicentsPerGBHour: r.ComputeMillicentsPerGbHour, ChargeFailedRuns: r.ChargeFailedRuns, FailedChecks: failedChecksFrom(r.ChargeFailedChecks),
			ModelKey: r.ModelKey, InputSchema: string(r.InputSchema), CustomerStart: r.CustomerStart,
			TrialRuns: int(r.TrialRuns), Connections: string(r.Connections), Files: r.Files, Chat: r.Chat,
			ChatPricing: r.ChatPricing, ChatMessagesMax: int(r.ChatMessagesMax), ChatPerson: r.ChatPerson}})
	}
	if err := s.fillMaxRun(ctx, accountID, offers...); err != nil {
		return nil, err
	}
	out := make([]CustomerAgent, 0, len(rows))
	for i, r := range rows {
		out = append(out, CustomerAgent{OfferSpec: offers[i].OfferSpec, MaxRunMillicents: offers[i].MaxRunMillicents,
			PlanAgent: PlanAgent{AgentName: r.AgentName, PlanAgentSpec: PlanAgentSpec{IncludedRunsPerMonth: r.IncludedRunsPerMonth,
				MaxRunsPerDay: limitPtr(r.MaxRunsPerDay), MaxConcurrent: limitPtr(r.MaxConcurrent)}},
			IncludedRunsUsed: r.IncludedUsed, TrialRunsLeft: max(0, int(r.TrialRuns-r.TrialUsed)), CanStart: r.CustomerStart && !settings.StartsPaused})
	}
	return out, nil
}

// CustomerUsage is a tenant's agent bill for the current UTC month.
type CustomerUsage struct {
	// Runs and ChargedMillicents count every charged run of the tenant,
	// whoever started it.
	Runs, ChargedMillicents int64
	// The tenant's own starts: what they cost, the most the unfinished ones
	// can still cost, and the limit on both together.
	StartedChargedMillicents, StartedReservedMillicents, StartedLimitMillicents int64
}

// CustomerUsage reads a tenant's agent bill for the current UTC month.
func (s *Store) CustomerUsage(ctx context.Context, accountID, tenantID string) (CustomerUsage, error) {
	settings, err := s.effectiveCustomerSettings(ctx, s.pool, accountID, tenantID)
	if err != nil {
		return CustomerUsage{}, err
	}
	month, err := s.q.CustomerMonthCharges(ctx, s.pool, tenantID)
	if err != nil {
		return CustomerUsage{}, fmt.Errorf("read the tenant's charges: %w", err)
	}
	spend, err := s.q.CustomerStartSpend(ctx, s.pool, tenantID)
	if err != nil {
		return CustomerUsage{}, fmt.Errorf("read the tenant's spend: %w", err)
	}
	return CustomerUsage{Runs: month.Runs, ChargedMillicents: month.ChargedMillicents, StartedChargedMillicents: spend.ChargedMillicents,
		StartedReservedMillicents: spend.ReservedMillicents, StartedLimitMillicents: settings.MonthlySpendMillicents}, nil
}

// CustomerRun is a run of a sold agent as its tenant may see it.
type CustomerRun struct {
	ID, AgentName, Title string
	State, OutcomeCode   string
	// CustomerStarted: the tenant started it. DedupeKey and Inputs are set
	// only then; the seller's own are not the tenant's to see.
	CustomerStarted bool
	DedupeKey       string
	Inputs          json.RawMessage
	// Scheduled: one of the tenant's schedules started it.
	Scheduled bool
	// ConversationID is the tenant's open conversation the run answered in.
	ConversationID string
	// Files are what the tenant sent along, until they are deleted.
	Files             []SentFile
	CancelRequestedAt *time.Time
	QueuedAt          time.Time
	StartedAt         *time.Time
	FinishedAt        *time.Time
	// Charge is nil until the run is charged, minutes after it finishes.
	Charge *CustomerRunCharge
	// CheckStatus is passed, failed or unavailable when the version's required
	// outcome checks ran, else empty.
	CheckStatus string
}

// CustomerRunCharge is what a run cost its tenant.
type CustomerRunCharge struct {
	AmountMillicents int64
	Reason           string
	Waived           bool
	// Dispute is the tenant's dispute of the charge.
	Dispute *CustomerRunDispute
}

// CustomerRunDispute is a tenant's dispute of a charge and the seller's
// answer.
type CustomerRunDispute struct {
	State, Reason, Reply string
	OpenedAt             time.Time
	DecidedAt            *time.Time
}

// Terminal reports whether the run has ended.
func (r CustomerRun) Terminal() bool { return Run{State: r.State}.Terminal() }

// CustomerRun reads a tenant's run of a sold agent. Another tenant's run, and
// a run of an agent that was not offered, is ErrNotFound.
func (s *Store) CustomerRun(ctx context.Context, accountID, tenantID, runID string) (CustomerRun, error) {
	if !isUUID(runID) {
		return CustomerRun{}, ErrNotFound
	}
	row, err := s.q.GetCustomerAgentRun(ctx, s.pool, sqlc.GetCustomerAgentRunParams{RunID: runID, TenantID: tenantID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return CustomerRun{}, ErrNotFound
	}
	if err != nil {
		return CustomerRun{}, fmt.Errorf("read the tenant's run: %w", err)
	}
	return customerRunFrom(row)
}

// CustomerRuns lists up to limit of a tenant's runs of sold agents, newest
// first, after the run before; agent narrows to one.
func (s *Store) CustomerRuns(ctx context.Context, accountID, tenantID, agent, before string, limit int) ([]CustomerRun, error) {
	if before != "" {
		if _, err := s.CustomerRun(ctx, accountID, tenantID, before); errors.Is(err, ErrNotFound) {
			return nil, ErrBeforeNotFound
		} else if err != nil {
			return nil, err
		}
	}
	rows, err := s.q.ListCustomerAgentRuns(ctx, s.pool, sqlc.ListCustomerAgentRunsParams{TenantID: tenantID, AccountID: accountID,
		Agent: optText(agent), Before: optText(before), MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list the tenant's runs: %w", err)
	}
	out := make([]CustomerRun, 0, len(rows))
	for _, row := range rows {
		run, err := customerRunFrom(sqlc.GetCustomerAgentRunRow(row))
		if err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, nil
}

// CancelCustomerRun cancels a run the tenant started, as CancelRun does.
func (s *Store) CancelCustomerRun(ctx context.Context, accountID, tenantID, runID string) (CustomerRun, error) {
	run, err := s.CustomerRun(ctx, accountID, tenantID, runID)
	if err != nil {
		return CustomerRun{}, err
	}
	if !run.CustomerStarted {
		return CustomerRun{}, ErrCustomerRunNotOwn
	}
	if _, err := s.CancelRun(ctx, accountID, run.ID); err != nil {
		return CustomerRun{}, err
	}
	return s.CustomerRun(ctx, accountID, tenantID, run.ID)
}

// CustomerApprovals lists the approvals of a tenant's run that the tenant
// may decide, oldest first.
func (s *Store) CustomerApprovals(ctx context.Context, accountID, tenantID, runID string) ([]Approval, error) {
	run, err := s.CustomerRun(ctx, accountID, tenantID, runID)
	if err != nil {
		return nil, err
	}
	all, err := s.RunApprovals(ctx, accountID, run.ID)
	if err != nil {
		return nil, err
	}
	out := make([]Approval, 0, len(all))
	for _, a := range all {
		if a.Approver == api.AgentApproverCustomer {
			out = append(out, a)
		}
	}
	return out, nil
}

// DecideCustomerApproval records a tenant's decision. An approval it may not
// decide is ErrNotFound. A run's version, and so who approves, never changes,
// which makes the check before the write safe.
func (s *Store) DecideCustomerApproval(ctx context.Context, accountID, tenantID, runID, approvalID, decision, note string) (Approval, error) {
	mine, err := s.CustomerApprovals(ctx, accountID, tenantID, runID)
	if err != nil {
		return Approval{}, err
	}
	for _, a := range mine {
		if a.ID == approvalID {
			return s.DecideRunApproval(ctx, accountID, a.RunID, a.ID, decision, note, "platform_tenant:"+tenantID)
		}
	}
	return Approval{}, ErrApprovalNotFound
}

func customerRunFrom(row sqlc.GetCustomerAgentRunRow) (CustomerRun, error) {
	run := CustomerRun{ID: row.ID, AgentName: row.AgentName, Title: row.Title, State: row.State, OutcomeCode: row.OutcomeCode.String,
		CustomerStarted: row.CustomerStarted, CancelRequestedAt: optTime(row.CancelRequestedAt), QueuedAt: row.QueuedAt.Time,
		StartedAt: optTime(row.StartedAt), FinishedAt: optTime(row.FinishedAt), ConversationID: row.ConversationID, CheckStatus: row.CheckStatus}
	if row.CustomerStarted {
		var err error
		if run.Files, err = sentFiles(row.Files); err != nil {
			return CustomerRun{}, err
		}
		run.Inputs = row.Inputs
		run.DedupeKey, _ = strings.CutPrefix(row.DedupeKey.String, customerDedupePrefix)
		if run.Scheduled = strings.HasPrefix(row.DedupeKey.String, scheduleDedupePrefix); run.Scheduled {
			run.DedupeKey = ""
		}
	}
	if row.ChargeReason.Valid {
		run.Charge = &CustomerRunCharge{AmountMillicents: row.ChargeMillicents.Int64, Reason: row.ChargeReason.String, Waived: row.ChargeWaived}
		if row.DisputeState != "" {
			run.Charge.Dispute = &CustomerRunDispute{State: row.DisputeState, Reason: row.DisputeReason, Reply: row.DisputeReply,
				OpenedAt: row.DisputedAt.Time, DecidedAt: optTime(row.DisputeDecidedAt)}
		}
	}
	return run, nil
}

// needsGitHubTarget reports a version whose runs must name an issue, a pull
// request or a checkout to deliver to, which a customer cannot.
func needsGitHubTarget(v Version) bool {
	for _, d := range v.Deliveries {
		if api.AgentDeliveryNeedsGitHubTarget(d.Type) || d.Type == api.AgentDeliveryGitHubPullRequest {
			return true
		}
	}
	return false
}

func limitInt(n *int) pgtype.Int4 {
	if n == nil {
		return pgtype.Int4{}
	}
	return pgtype.Int4{Int32: int32(*n), Valid: true}
}

func limitPtr(n pgtype.Int4) *int {
	if !n.Valid {
		return nil
	}
	v := int(n.Int32)
	return &v
}

func optInt64(n pgtype.Int8) *int64 {
	if !n.Valid {
		return nil
	}
	return &n.Int64
}

// optJSON is a JSON column's value, null when s is empty.
func optJSON(s string) []byte {
	if s == "" {
		return nil
	}
	return []byte(s)
}
