package agents

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

var (
	// ErrPresetNotOfferable means the agent runs Claude Code, which a
	// tenant may only run on its own model key (ADR-20261222164500 §5).
	ErrPresetNotOfferable = errors.New("agents: preset cannot be offered to tenants")
	// ErrTenantCurrency means the tenant, or the plan, bills in another
	// currency than USD, the only one offers have.
	ErrTenantCurrency = errors.New("agents: tenant does not bill in USD")
	// ErrOfferNotFound means the agent has no active offer.
	ErrOfferNotFound = errors.New("agents: agent has no offer")
	// ErrOfferConnection means the offer asks customers for an account the
	// agent's version cannot use.
	ErrOfferConnection = errors.New("agents: the agent version does not use the provider")
	// ErrPlanNotFound means the account has no such tenant plan.
	ErrPlanNotFound = errors.New("agents: tenant plan not found")
)

// FailedChecks is the seller's choice for a run whose outcome checks failed.
// Unsaid is not the same as free: it follows ChargeFailedRuns, also when that
// changes later.
type FailedChecks string

const (
	FailedChecksUnsaid  FailedChecks = ""
	FailedChecksCharged FailedChecks = "charged"
	FailedChecksFree    FailedChecks = "free"
)

func failedChecksFrom(b pgtype.Bool) FailedChecks {
	switch {
	case !b.Valid:
		return FailedChecksUnsaid
	case b.Bool:
		return FailedChecksCharged
	}
	return FailedChecksFree
}

// OfferSpec is what a seller offers its platform tenants
// (ADR-20261222164500 §1).
type OfferSpec struct {
	Title       string
	Description string
	// Version pins an agent version; 0 runs the latest.
	Version         int
	PricingModel    string
	PriceMillicents int64
	// Usage pricing (§3): the markup on model cost, the seller's price of a
	// GB-hour of run memory, and whether runs that did not succeed are
	// charged for what they used.
	AIMarkupBasisPoints        int64
	ComputeMillicentsPerGBHour int64
	ChargeFailedRuns           bool
	// FailedChecks decides alone for a run whose outcome checks failed
	// (ADR-20261230092924). When it charges them a per-run price has usage
	// prices too, for those runs, and is the most one costs. An unsaid value
	// is left out, so a version's offer from before keeps its digest.
	FailedChecks FailedChecks `json:",omitempty"`
	// ModelKey is whose provider key a tenant's run uses: the seller's or
	// the customer's own.
	ModelKey string
	// InputSchema is the JSON Schema a customer's inputs must match, as the
	// seller wrote it; empty for none. CustomerStart lets customers whose
	// plan lists the agent start runs, and needs a schema.
	InputSchema   string
	CustomerStart bool
	// TrialRuns is how many runs each customer gets free, once.
	TrialRuns int
	// Connections is the JSON list of api.AgentOfferConnection the agent
	// works on; empty for none. OfferConnections reads it.
	Connections string
	// Files is whether a customer sends files along: api.AgentOfferFilesNone,
	// ...Optional or ...Required. Chat lets customers hold conversations with
	// the agent, and needs CustomerStart.
	Files string
	Chat  bool
	// ChatPricing is what the price buys in a conversation:
	// api.AgentChatPerMessage or ...PerConversation, which takes at most
	// ChatMessagesMax messages. The latter is 0 otherwise.
	ChatPricing     string
	ChatMessagesMax int
	// ChatPerson lets a person of the seller's take over a conversation
	// (agent chat takeovers). Left out when off, so a version's offer from
	// before keeps its digest.
	ChatPerson bool `json:",omitempty"`
}

// ChargesFailedChecks is whether a run whose outcome checks failed is charged
// for what it used.
func (o OfferSpec) ChargesFailedChecks() bool {
	if o.FailedChecks == FailedChecksUnsaid {
		return o.ChargeFailedRuns
	}
	return o.FailedChecks == FailedChecksCharged
}

// OfferConnections are the provider accounts a customer connects before it
// starts the agent.
func (o OfferSpec) OfferConnections() ([]api.AgentOfferConnection, error) {
	if o.Connections == "" {
		return nil, nil
	}
	var out []api.AgentOfferConnection
	if err := json.Unmarshal([]byte(o.Connections), &out); err != nil {
		return nil, fmt.Errorf("read the offer's connections: %w", err)
	}
	return out, nil
}

// Offer is an agent's offer at its latest revision.
type Offer struct {
	OfferSpec
	AgentID   string
	AgentName string
	Revision  int
	CreatedAt time.Time
	RevisedAt time.Time
	// ManagedVersion is the released version whose gregale.yaml the offer
	// comes from; 0 for an offer made through the API.
	ManagedVersion int
	// MaxRunMillicents is the most a run admitted now can charge; nil when
	// the agent has no version to run.
	MaxRunMillicents *int64
}

// PlanAgent is how many runs of an agent a tenant plan includes.
type PlanAgent struct {
	AgentName string
	PlanAgentSpec
	UpdatedAt time.Time
}

// PlanAgentSpec is what a tenant plan says of one agent. A nil start limit
// leaves the platform's ceiling.
type PlanAgentSpec struct {
	IncludedRunsPerMonth int64
	MaxRunsPerDay        *int
	MaxConcurrent        *int
}

// PutOffer offers an agent, or revises its offer. An offer equal to the
// current one keeps its revision. It returns the version the offer runs.
func (s *Store) PutOffer(ctx context.Context, accountID, agentName string, spec OfferSpec, maxOffers int) (offer Offer, version Version, err error) {
	err = s.locked(ctx, accountID, func(tx pgx.Tx) error {
		agent, err := s.activeAgent(ctx, tx, accountID, agentName)
		if err != nil {
			return err
		}
		if err := s.offerEditable(ctx, tx, accountID, agent); err != nil {
			return err
		}
		offer, version, err = s.putOffer(ctx, tx, accountID, agent, spec, maxOffers, 0)
		return err
	})
	if err != nil {
		return Offer{}, Version{}, err
	}
	if err := s.fillMaxRun(ctx, accountID, &offer); err != nil {
		return Offer{}, Version{}, err
	}
	return offer, version, nil
}

// putOffer saves an offer under the account's lock. managed is the released
// version whose gregale.yaml it comes from, 0 for one made through the API.
func (s *Store) putOffer(ctx context.Context, tx pgx.Tx, accountID string, agent Agent, spec OfferSpec, maxOffers, managed int) (offer Offer, version Version, err error) {
	if spec.ModelKey == "" {
		spec.ModelKey = api.AgentModelKeySeller
	}
	if spec.Files == "" {
		spec.Files = api.AgentOfferFilesNone
	}
	if spec.ChatPricing == "" {
		spec.ChatPricing = api.AgentChatPerMessage
	}
	err = func() error {
		if version, err = s.offeredVersion(ctx, tx, accountID, agent, spec); err != nil {
			return err
		}
		current, active, err := s.offer(ctx, tx, accountID, agent.ID)
		if err != nil && !errors.Is(err, ErrOfferNotFound) {
			return err
		}
		if active && current.OfferSpec == spec {
			offer = current
			if current.ManagedVersion == managed {
				return nil
			}
			offer.ManagedVersion = managed
			if err := s.q.SetAgentOfferManagedVersion(ctx, tx, sqlc.SetAgentOfferManagedVersionParams{AgentID: agent.ID, ManagedVersion: optInt(managed)}); err != nil {
				return fmt.Errorf("save the offer's version: %w", err)
			}
			return nil
		}
		others, err := s.q.CountOtherAgentOffers(ctx, tx, sqlc.CountOtherAgentOffersParams{AccountID: accountID, AgentID: agent.ID})
		if err != nil {
			return fmt.Errorf("count agent offers: %w", err)
		}
		// A changed offer adds none.
		if !active && int(others) >= maxOffers {
			return &LimitError{Limit: "AgentOffersPerAccount", Max: maxOffers, Observed: int(others) + 1}
		}
		revision, err := s.q.UpsertAgentOffer(ctx, tx, sqlc.UpsertAgentOfferParams{AgentID: agent.ID, AccountID: accountID, ManagedVersion: optInt(managed)})
		if err != nil {
			return fmt.Errorf("save agent offer: %w", err)
		}
		if err := s.q.InsertAgentOfferRevision(ctx, tx, sqlc.InsertAgentOfferRevisionParams{AgentID: agent.ID, Revision: revision, Title: spec.Title,
			Description: spec.Description, AgentVersion: optInt(spec.Version), PricingModel: spec.PricingModel,
			PriceMillicents: spec.PriceMillicents, AiMarkupBasisPoints: int32(spec.AIMarkupBasisPoints), //nolint:gosec // G115: at most api.PlatformTenantAIMarkupMaxBasisPoints.
			ComputeMillicentsPerGbHour: spec.ComputeMillicentsPerGBHour, ChargeFailedRuns: spec.ChargeFailedRuns, ChargeFailedChecks: pgtype.Bool{Bool: spec.FailedChecks == FailedChecksCharged, Valid: spec.FailedChecks != FailedChecksUnsaid}, ModelKey: spec.ModelKey,
			InputSchema: optJSON(spec.InputSchema), CustomerStart: spec.CustomerStart,
			TrialRuns: int32(spec.TrialRuns), Connections: optJSON(spec.Connections), Files: spec.Files, Chat: spec.Chat,
			ChatPricing: spec.ChatPricing, ChatMessagesMax: optInt(spec.ChatMessagesMax), ChatPerson: spec.ChatPerson}); err != nil { //nolint:gosec // G115: at most api.AgentOfferTrialRunsMax.
			return fmt.Errorf("save agent offer revision: %w", err)
		}
		offer, _, err = s.offer(ctx, tx, accountID, agent.ID)
		return err
	}()
	return offer, version, err
}

// checkOfferConnections refuses an offer that asks customers for access its
// version has no use for.
func checkOfferConnections(spec OfferSpec, v Version) error {
	want, err := spec.OfferConnections()
	if err != nil {
		return err
	}
	for _, c := range want {
		if !slices.ContainsFunc(v.CapabilityPolicy.Connections(), func(have api.AgentConnection) bool { return have.Provider == c.Provider }) {
			return fmt.Errorf("%w: %s", ErrOfferConnection, c.Provider)
		}
	}
	return nil
}

// offeredVersion checks every version a run under the offer can get, both
// while one rolls out, and returns the one the offer runs.
func (s *Store) offeredVersion(ctx context.Context, tx pgx.Tx, accountID string, agent Agent, spec OfferSpec) (Version, error) {
	numbers := []int{spec.Version}
	if spec.Version == 0 {
		var err error
		if numbers, err = s.runnableVersions(ctx, tx, agent, accountID); err != nil {
			return Version{}, err
		}
	}
	var offered Version
	for i, number := range numbers {
		version, err := s.version(ctx, tx, accountID, agent.ID, number)
		if err != nil {
			return Version{}, err
		}
		if err := s.offerable(ctx, tx, accountID, agent.ID, spec, version); err != nil {
			return Version{}, err
		}
		if i == 0 {
			offered = version
		}
	}
	return offered, nil
}

// offerable refuses a version that cannot run under the offer.
func (s *Store) offerable(ctx context.Context, tx pgx.Tx, accountID, agentID string, spec OfferSpec, version Version) error {
	if version.Harness.Preset == api.AgentPresetClaudeCode {
		return ErrPresetNotOfferable
	}
	if spec.ModelKey == api.AgentModelKeyCustomer {
		if _, err := s.missingCustomerKeys(ctx, tx, accountID, "", agentID, version.Version); err != nil {
			return err
		}
	}
	if spec.CustomerStart && needsGitHubTarget(version) {
		return ErrDeliveryTargetMissing
	}
	return checkOfferConnections(spec, version)
}

// offer reads an agent's offer and whether it is active.
func (s *Store) offer(ctx context.Context, db sqlc.DBTX, accountID, agentID string) (Offer, bool, error) {
	return s.offerAt(ctx, db, accountID, agentID, 0)
}

// offerAt reads the offer as a revision had it; 0 is the latest.
func (s *Store) offerAt(ctx context.Context, db sqlc.DBTX, accountID, agentID string, revision int) (Offer, bool, error) {
	row, err := s.q.GetAgentOffer(ctx, db, sqlc.GetAgentOfferParams{AgentID: agentID, AccountID: accountID, Revision: optInt(revision)})
	if errors.Is(err, pgx.ErrNoRows) {
		return Offer{}, false, ErrOfferNotFound
	}
	if err != nil {
		return Offer{}, false, fmt.Errorf("read agent offer: %w", err)
	}
	return offerFrom(row), row.State == "active", nil
}

// Offer reads an agent's active offer.
func (s *Store) Offer(ctx context.Context, accountID, agentName string) (Offer, error) {
	agent, err := s.activeAgent(ctx, s.pool, accountID, agentName)
	if err != nil {
		return Offer{}, err
	}
	offer, active, err := s.offer(ctx, s.pool, accountID, agent.ID)
	if err == nil && !active {
		err = ErrOfferNotFound
	}
	if err != nil {
		return Offer{}, err
	}
	return offer, s.fillMaxRun(ctx, accountID, &offer)
}

// Offers lists the account's active offers by agent name.
func (s *Store) Offers(ctx context.Context, accountID string) ([]Offer, error) {
	rows, err := s.q.ListAgentOffers(ctx, s.pool, accountID)
	if err != nil {
		return nil, fmt.Errorf("list agent offers: %w", err)
	}
	out := make([]Offer, 0, len(rows))
	for _, row := range rows {
		out = append(out, offerFrom(sqlc.GetAgentOfferRow(row)))
	}
	refs := make([]*Offer, len(out))
	for i := range out {
		refs[i] = &out[i]
	}
	return out, s.fillMaxRun(ctx, accountID, refs...)
}

// WithdrawOffer ends an agent's offer. Runs already admitted under it keep
// their price.
func (s *Store) WithdrawOffer(ctx context.Context, accountID, agentName string) error {
	return s.locked(ctx, accountID, func(tx pgx.Tx) error {
		agent, err := s.activeAgent(ctx, tx, accountID, agentName)
		if err != nil {
			return err
		}
		if err := s.offerEditable(ctx, tx, accountID, agent); err != nil {
			return err
		}
		n, err := s.q.WithdrawAgentOffer(ctx, tx, sqlc.WithdrawAgentOfferParams{AgentID: agent.ID, AccountID: accountID})
		if err != nil {
			return fmt.Errorf("withdraw agent offer: %w", err)
		}
		if n == 0 {
			return ErrOfferNotFound
		}
		return nil
	})
}

// admissionOffer is the offer a tenant's run is admitted under and the
// version it runs; a revision of 0 means nothing is charged. A version the
// caller names wins over the offer's.
func (s *Store) admissionOffer(ctx context.Context, tx pgx.Tx, a Admission, agent Agent) (under Offer, choice versionChoice, err error) {
	version := a.Version
	if a.TenantID != "" {
		offer, active, err := s.offer(ctx, tx, a.AccountID, agent.ID)
		if err != nil && !errors.Is(err, ErrOfferNotFound) {
			return Offer{}, versionChoice{}, err
		}
		if active {
			under = offer
			if version == 0 {
				version = offer.Version
			}
		}
	}
	if version != 0 {
		return under, versionChoice{number: version, fixed: true}, nil
	}
	choice, err = s.takeVersion(ctx, tx, agent, a.AccountID, a.DeploymentID)
	return under, choice, err
}

// checkOffer refuses a tenant's run under an offer that could not be
// billed: a preset that cannot be offered, which a newer version may have
// brought, or a tenant billed in another currency. An offer on the
// customer's own keys also needs one for each provider the version names.
func (s *Store) checkOffer(ctx context.Context, tx pgx.Tx, a Admission, offer Offer, v Version) error {
	preset := v.Harness.Preset
	if a.ContinueFrom != "" {
		// A follow-up keeps the harness of the run it continues.
		from, err := s.override(ctx, tx, a.ContinueFrom)
		if err != nil {
			return err
		}
		preset = cmp.Or(from.Preset, preset)
	}
	if preset == api.AgentPresetClaudeCode {
		return ErrPresetNotOfferable
	}
	foreign, err := s.q.TenantBillsOutsideUSD(ctx, tx, a.TenantID)
	if err != nil {
		return fmt.Errorf("read tenant currency: %w", err)
	}
	if foreign {
		return ErrTenantCurrency
	}
	if offer.ModelKey != api.AgentModelKeyCustomer {
		return nil
	}
	missing, err := s.missingCustomerKeys(ctx, tx, a.AccountID, a.TenantID, offer.AgentID, v.Version)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return &CustomerKeyError{Providers: missing}
	}
	return nil
}

// PutPlanAgent lists an agent in a tenant plan: the runs it includes, and how
// often a customer on the plan may start it.
func (s *Store) PutPlanAgent(ctx context.Context, accountID, planID, agentName string, spec PlanAgentSpec) error {
	return s.planAgent(ctx, accountID, planID, agentName, func(tx pgx.Tx, currency string, agent Agent) error {
		if currency != api.BillingCurrency {
			return ErrTenantCurrency
		}
		if err := s.q.PutTenantPlanAgent(ctx, tx, sqlc.PutTenantPlanAgentParams{PlanID: planID, AgentID: agent.ID, AccountID: accountID,
			IncludedRunsPerMonth: spec.IncludedRunsPerMonth, MaxRunsPerDay: limitInt(spec.MaxRunsPerDay), MaxConcurrent: limitInt(spec.MaxConcurrent)}); err != nil {
			return fmt.Errorf("save plan agent: %w", err)
		}
		return nil
	})
}

// DeletePlanAgent takes an agent out of a tenant plan.
func (s *Store) DeletePlanAgent(ctx context.Context, accountID, planID, agentName string) error {
	return s.planAgent(ctx, accountID, planID, agentName, func(tx pgx.Tx, _ string, agent Agent) error {
		n, err := s.q.DeleteTenantPlanAgent(ctx, tx, sqlc.DeleteTenantPlanAgentParams{PlanID: planID, AgentID: agent.ID, AccountID: accountID})
		if err != nil {
			return fmt.Errorf("delete plan agent: %w", err)
		}
		if n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// PlanAgents lists the agents a tenant plan includes runs of.
func (s *Store) PlanAgents(ctx context.Context, accountID, planID string) ([]PlanAgent, error) {
	if _, err := s.planCurrency(ctx, s.pool, accountID, planID); err != nil {
		return nil, err
	}
	rows, err := s.q.ListTenantPlanAgents(ctx, s.pool, sqlc.ListTenantPlanAgentsParams{PlanID: planID, AccountID: accountID})
	if err != nil {
		return nil, fmt.Errorf("list plan agents: %w", err)
	}
	out := make([]PlanAgent, 0, len(rows))
	for _, row := range rows {
		out = append(out, PlanAgent{AgentName: row.AgentName, PlanAgentSpec: PlanAgentSpec{IncludedRunsPerMonth: row.IncludedRunsPerMonth,
			MaxRunsPerDay: limitPtr(row.MaxRunsPerDay), MaxConcurrent: limitPtr(row.MaxConcurrent)}, UpdatedAt: row.UpdatedAt.Time})
	}
	return out, nil
}

func (s *Store) planAgent(ctx context.Context, accountID, planID, agentName string, fn func(tx pgx.Tx, currency string, agent Agent) error) error {
	return s.locked(ctx, accountID, func(tx pgx.Tx) error {
		currency, err := s.planCurrency(ctx, tx, accountID, planID)
		if err != nil {
			return err
		}
		agent, err := s.activeAgent(ctx, tx, accountID, agentName)
		if err != nil {
			return err
		}
		return fn(tx, currency, agent)
	})
}

func (s *Store) planCurrency(ctx context.Context, db sqlc.DBTX, accountID, planID string) (string, error) {
	if !isUUID(planID) {
		return "", ErrPlanNotFound
	}
	currency, err := s.q.GetTenantPlanCurrency(ctx, db, sqlc.GetTenantPlanCurrencyParams{PlanID: planID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrPlanNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read tenant plan: %w", err)
	}
	return currency, nil
}

func offerFrom(row sqlc.GetAgentOfferRow) Offer {
	return Offer{OfferSpec: OfferSpec{Title: row.Title, Description: row.Description, Version: int(row.AgentVersion),
		PricingModel: row.PricingModel, PriceMillicents: row.PriceMillicents, AIMarkupBasisPoints: int64(row.AiMarkupBasisPoints),
		ComputeMillicentsPerGBHour: row.ComputeMillicentsPerGbHour, ChargeFailedRuns: row.ChargeFailedRuns, FailedChecks: failedChecksFrom(row.ChargeFailedChecks), ModelKey: row.ModelKey,
		InputSchema: string(row.InputSchema), CustomerStart: row.CustomerStart, TrialRuns: int(row.TrialRuns), Connections: string(row.Connections),
		Files: row.Files, Chat: row.Chat, ChatPricing: row.ChatPricing, ChatMessagesMax: int(row.ChatMessagesMax), ChatPerson: row.ChatPerson}, ManagedVersion: int(row.ManagedVersion),
		AgentID: row.AgentID, AgentName: row.AgentName, Revision: int(row.Revision), CreatedAt: row.CreatedAt.Time, RevisedAt: row.RevisedAt.Time}
}
