// Package agents stores Gregale Agents definitions, their immutable versions,
// and runs (ADR-20261027090010 §4). apid writes agents and versions, admits runs as
// queued and cancels queued runs; agentd (ADR-20261027090014) owns every later run
// transition. Every write of one account serializes on one advisory lock, so
// limit counts and dedupe checks cannot race.
package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agentpayload"
	"github.com/onebox-faas/faas/pkg/agentsearch"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outbound/routepolicy"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
)

var (
	// ErrSearchIntegration deliberately does not distinguish other accounts from missing integrations.
	ErrSearchIntegration = errors.New("agents: invalid web search integration")
	// ErrConnectionIntegration means an integration a connection names cannot
	// serve it; like ErrSearchIntegration it does not say why.
	ErrConnectionIntegration = errors.New("agents: invalid connection integration")
	// ErrNotFound means the account has no such agent, version or run.
	ErrNotFound = errors.New("agents: not found")
	// ErrNoContent: the run's event has no recorded content.
	ErrNoContent = errors.New("agents: no recorded content")
	// ErrTenantNotFound means the account has no such platform tenant.
	ErrTenantNotFound = errors.New("agents: tenant not found")
	// ErrNameTaken means the account already has an active agent of that name.
	ErrNameTaken = errors.New("agents: name taken")
	// ErrBusy means the agent still has runs that have not finished.
	ErrBusy = errors.New("agents: agent has unfinished runs")
	// ErrTenantInactive means the run's tenant is suspended.
	ErrTenantInactive = errors.New("agents: tenant is not active")
	// ErrFinished means the run already reached a terminal state.
	ErrFinished = errors.New("agents: run already finished")
	// ErrCheckoutUnavailable means a run asks for a checkout, but the account
	// has no such GitHub installation.
	ErrCheckoutUnavailable = errors.New("agents: no GitHub installation for the checkout")
	// ErrContextUnavailable means a run names an agent context the account
	// does not have (ADR-20261027090019 §3).
	ErrContextUnavailable = errors.New("agents: no such agent context")
	// ErrGitHubUnavailable means a run names a GitHub delivery target, but
	// the account has no such GitHub installation.
	ErrGitHubUnavailable = errors.New("agents: no GitHub installation for the delivery target")
	// ErrDeliveryTargetMissing means the version declares a delivery the run
	// gives no destination for.
	ErrDeliveryTargetMissing = errors.New("agents: the run has no destination for a declared delivery")
	// ErrDeliveryCheckoutMissing means the version opens a pull request with
	// the run's changes, and the run has no checkout to change.
	ErrDeliveryCheckoutMissing = errors.New("agents: the run has no checkout for a declared pull request")
	// ErrBucketNotFound means a version declares a bucket delivery to a
	// bucket the account does not have.
	ErrBucketNotFound = errors.New("agents: no such bucket for the delivery")
)

// GitHubTarget is the issue or pull request a run's GitHub comments go to
// (ADR-20261027090010 §8). InstallationID 0 asks for the account's most recent
// installation.
type GitHubTarget struct {
	Repository     string
	Number         int64
	InstallationID int64
}

// Delivery is one delivery a version declares: a destination and the
// result.json string it carries. A bucket delivery names the bucket and key
// prefix; App, the app that owns the bucket, is fixed when the version is
// written.
type Delivery struct {
	Type   string `json:"type"`
	Field  string `json:"field,omitempty"`
	Bucket string `json:"bucket,omitempty"`
	App    string `json:"app,omitempty"`
	Prefix string `json:"prefix,omitempty"`
}

// Checkout is a repository's tree at one commit (ADR-20261027090010 §3).
// InstallationID 0 asks for the account's most recent installation.
type Checkout struct {
	Repository     string
	Commit         string
	InstallationID int64
}

// RunContext is the agent context a run names (ADR-20261027090019 §3).
// Version 0 asks for the context's newest ready version.
type RunContext struct {
	Name    string
	Version int
}

// IntegrationError means a version names a model integration that is not an
// enabled customer AI integration of the account for that provider.
type IntegrationError struct {
	Provider      string
	IntegrationID string
}

func (e *IntegrationError) Error() string {
	return fmt.Sprintf("agents: integration %s is not an enabled %s AI integration of the account", e.IntegrationID, e.Provider)
}

// LimitError reports a plan limit a write would exceed. Limit names the
// pkg/api/limits.go entry.
type LimitError struct {
	Limit    string
	Max      int
	Observed int
}

func (e *LimitError) Error() string {
	return fmt.Sprintf("agents: %s is %d, observed %d", e.Limit, e.Max, e.Observed)
}

// Run states (ADR-20261027090010 §4).
const (
	StateQueued      = "queued"
	StateStarting    = "starting"
	StateRunning     = "running"
	StateVerifying   = "verifying" // its outcome checks run (ADR-20261225110748)
	StateDelivering  = "delivering"
	StateSucceeded   = "succeeded"
	StateFailed      = "failed"
	StateTimedOut    = "timed_out"
	StateOutOfMemory = "out_of_memory"
	StateCancelled   = "cancelled"
)

// Harness describes what a version runs: a Gregale preset or a seller image.
type Harness struct {
	Preset string // "codex", "opencode" or "claude-code"; empty for an image
	Image  string // an OCI reference; empty for a preset
	Run    []string
	// Models maps a provider to the base-URL variable the harness reads.
	Models map[string]string
}

// VersionSpec is what a new version asks for.
type VersionSpec struct {
	Harness        Harness
	PromptTemplate string
	RAMMB          int // 0: sized automatically
	TimeoutSec     int
	// Integrations maps a model provider to the AI gateway integration the
	// harness reaches through the relay (ADR-20261027090010 §7).
	Integrations map[string]string
	// AIBudgetMillicents caps one run's model spend; 0 takes the plan's
	// default.
	AIBudgetMillicents int64
	// Deliveries are what a succeeded run delivers (ADR-20261027090010 §8).
	Deliveries []Delivery
	// NoModelWaitPause opts the version's runs out of the model-wait pause
	// (ADR-20261027090012 §1), for a harness whose connections are
	// heartbeat-sensitive. The API names it pause_during_model_calls: false.
	NoModelWaitPause bool
	// CapabilityPolicy is what a run may do over the capability gateway
	// (ADR-20261027090016 amendment 1); nil allows only the models.
	CapabilityPolicy *api.AgentCapabilityPolicy
	// Triggers are the generated workflows that start the version while its
	// app has it released (ADR-20261223120000 §4). Only a deploy sets them.
	Triggers []api.AgentTrigger
	// Tests run before a deployment that pins the version is released
	// (ADR-20261223120000 §5). Only a deploy sets them.
	Tests []api.AgentTest `json:",omitempty"`
	// Rollout has the version take only a share of the runs at first
	// (ADR-20261223120000 §11). Only a deploy sets it.
	Rollout *api.AgentRolloutSettings `json:",omitempty"`
	// Offer sells the agent to platform tenants while its app has the version
	// released (ADR-20261222164500 amendment 9). Only a deploy sets it.
	Offer *OfferSpec `json:",omitempty"`
	// RecordContent keeps what the version's runs read and wrote, redacted
	// (ADR-20261222121500 amendment 1).
	RecordContent bool
	// KeepWorkspace has each finished run leave its workspace for a
	// follow-up run (ADR-20261223080000).
	KeepWorkspace bool
	// LoopLimit is after how many repeats a looping run is stopped; 0 never
	// (ADR-20261222121500 amendment 5).
	LoopLimit int `json:",omitempty"`
	// Fanout has each run try the task several times and keep the best
	// result (ADR-20261224162000).
	Fanout *api.AgentFanout `json:",omitempty"`
	// Setup prepares the checkout of the version's runs
	// (ADR-20261231150500); nil is none.
	Setup *api.AgentSetup `json:",omitempty"`
	// Memory has the version's runs remember (ADR-20261224201500); nil is
	// off.
	Memory *api.AgentMemory `json:",omitempty"`
	// Scoring has a model grade a sample of the version's succeeded runs
	// (ADR-20261222121500 amendment 8); nil is off.
	Scoring *api.AgentScoring `json:",omitempty"`
	// Checkpoints also keeps the workspace before each model call, so a
	// follow-up run may go back to one. Needs KeepWorkspace. omitempty keeps
	// the digest of the versions stored before it.
	Checkpoints bool `json:",omitempty"`
	// ResultSchema is the JSON Schema a run's result must match
	// (ADR-20261224190100); nil: any object, or none.
	ResultSchema json.RawMessage `json:",omitempty"`
	// Code is set for a version whose settings come from its build
	// (ADR-20261226200000 §3). Only a deploy sets it.
	Code *AgentCode `json:",omitempty"`
	// OutcomeChecks are what must be true after a run for it to succeed
	// (ADR-20261225110748). Only a deploy sets them.
	OutcomeChecks []api.AgentOutcomeCheck `json:",omitempty"`
	// Egress is the network and the secrets of an agent written in code
	// (ADR-20261226200000 §6); nil: no network.
	Egress *api.AgentEgress `json:",omitempty"`
}

// Agent is an agent definition.
type Agent struct {
	ID            string
	Name          string
	Description   string
	LatestVersion int
	CreatedAt     time.Time
	UpdatedAt     time.Time
	// AppID is the app whose gregale.yaml manages the agent
	// (ADR-20261223120000 §3); empty for one made through the API.
	AppID string
}

// Version is one immutable agent version.
type Version struct {
	Version int
	VersionSpec
	CreatedAt time.Time
}

// Run is one agent run.
type Run struct {
	ID           string
	AgentID      string
	AgentName    string
	AgentVersion int
	TenantID     string
	Trigger      string
	DedupeKey    string
	Prompt       *string
	Inputs       json.RawMessage
	Checkout     *Checkout
	Context      *RunContext
	// ContinuedFrom is the run this one continues, and Workspace what this
	// one left for the next (ADR-20261223080000).
	ContinuedFrom string
	// ContinuedFromStep is the step of that run it went back to; nil: it
	// continues from the end (ADR-20261224211500).
	ContinuedFromStep *int
	Workspace         *Workspace
	// Caller is the trace that started it through the API, if it had one.
	Caller *TraceContext
	// NoResult: it succeeded without a result.json or an output file.
	NoResult bool
	GitHub   *GitHubTarget
	// Fanout is set on a run that fans out, and Member on the runs it
	// started; only Run reads them.
	Fanout            *Fanout
	Member            *api.AgentRunFanoutMember
	State             string
	RAMMB             int
	TimeoutSec        int
	Attempt           int
	CancelRequestedAt *time.Time
	OutcomeCode       string
	OutcomeMessage    string
	// CheckStatus sums up the run's required outcome checks; empty when it
	// has none.
	CheckStatus string
	ExitCode    *int
	QueuedAt    time.Time
	StartedAt   *time.Time
	RunningAt   *time.Time
	FinishedAt  *time.Time
	UpdatedAt   time.Time
}

// Terminal reports whether the run reached a state it can never leave.
func (r Run) Terminal() bool {
	switch r.State {
	case StateSucceeded, StateFailed, StateTimedOut, StateOutOfMemory, StateCancelled:
		return true
	}
	return false
}

// AdmitLimits are the plan limits a run admission checks.
type AdmitLimits struct {
	RunsPerDay    int
	QueuedMax     int
	TimeoutMaxSec int
	RAMMBMax      int
	FanoutMax     int
	// CustomerStartsPerDay is how many runs one tenant starts itself.
	CustomerStartsPerDay int
}

// PlanLimits are plan's admission limits, from pkg/api/limits.go.
func PlanLimits(plan api.Plan) AdmitLimits {
	idx := plan.PlanIndex()
	return AdmitLimits{RunsPerDay: api.AgentRunsPerDay[idx], QueuedMax: api.AgentRunQueuedPerAccount[idx],
		TimeoutMaxSec: api.AgentRunTimeoutMaxSec[idx], RAMMBMax: api.AgentRunRAMMBMax[idx],
		CustomerStartsPerDay: api.AgentCustomerStartsPerTenantPerDay[idx], FanoutMax: api.AgentFanoutRunsMax[idx]}
}

// Admission is a run to admit.
type Admission struct {
	AccountID string
	Agent     string // the agent's name
	Version   int    // 0: the released version of a managed agent, else the latest
	// DeploymentID is the deployment a workflow run belongs to: without a
	// Version, a managed agent runs the version that deployment pins.
	DeploymentID string
	TenantID     string // empty: the seller's own run
	Trigger      string
	DedupeKey    string
	Prompt       *string
	Inputs       json.RawMessage
	Checkout     *Checkout
	// Source is a dev run's working files, which only AdmitDevRun takes, or
	// what a customer sent along, which admission fills in.
	Source *RunSource
	// Context is the agent context whose drives the run's VM gets.
	Context *RunContext
	GitHub  *GitHubTarget
	// ContinueFrom is the finished run whose workspace the run starts from
	// (ADR-20261223080000). Its version, tenant, checkout and delivery
	// target come from that run, and its inputs too unless Inputs is set.
	ContinueFrom string
	// FromStep takes that run back to one of its checkpoints; nil continues
	// from its end (ADR-20261224211500).
	FromStep *int
	// FollowUp continues the last run of the same version about the same
	// GitHub target and commit, if its workspace is kept
	// (ADR-20261225190000). Without one the run starts afresh.
	FollowUp bool
	// Conversation marks a conversation's turn.
	Conversation bool
	// InputUntrusted starts the run tainted (ADR-20261027090016 amendment 5).
	InputUntrusted bool
	// AIBudgetMillicents caps the run's model spend in place of its
	// version's cap; 0 keeps that.
	AIBudgetMillicents int64
	// Workflow links a run an automation's agent step admitted to its step.
	Workflow *WorkflowLink
	// Callback links a run gregale_run admitted to the thread and tool call
	// it answers (ADR-20261030125501 §4).
	Callback *RunCallback
	// Issue links a run to the issue it explains (ADR-20261223090000).
	Issue *IssueLink
	// Fanout replaces the version's fan-out, or extends it; a count of 1
	// runs once.
	Fanout *api.AgentFanout
	// member is the fan-out this run belongs to; only AdmitRun and
	// AdvanceFanouts set it.
	member *fanoutMember
	// MissionTask links a run to the mission task claim it works on
	// (ADR-20261225073835 §5).
	MissionTask *MissionTaskLink
	// Caller is the trace context the request that starts the run carried.
	Caller *TraceContext
	// Failure links a run to the failure group it explains
	// (ADR-20261224201600).
	Failure *FailureLink
	// Customer is set when the tenant starts the run itself, with its own
	// token (ADR-20261222164500 §7).
	Customer *CustomerStart
	Limits   AdmitLimits
	// versionFixed: neither the app's release nor a rollout chose the version.
	versionFixed bool
	// paidConversation is the conversation the run's price pays for as a
	// whole, if it does; conversationPaid: an earlier message has paid it.
	paidConversation string
	conversationPaid bool
}

// TraceContext is a W3C trace context's IDs, in lowercase hex.
type TraceContext struct{ TraceID, SpanID string }

// RunCallback is the stateless agent thread and tool call a run answers when
// it finishes. IssuedAt is the issue time of the callback URL the call
// carried: a thread revoked since then receives nothing.
type RunCallback struct {
	EndpointID     string
	ThreadID       string
	ToolCallID     string
	ProviderCallID string
	IssuedAt       time.Time
}

// WorkflowLink is the workflow run, step and reserved event of an agent
// step's run (ADR-20261027090010 §9).
type WorkflowLink struct {
	RunID string
	Step  string
	Event string
	// Wait is how long the step waits for the run, and FanoutWait how long
	// if the run fans out (0: the same).
	Wait, FanoutWait time.Duration
}

// RunFilter narrows a run listing. Before pages backwards from a run.
type RunFilter struct {
	AwaitingApproval bool
	Agent            string
	State            string
	TenantID         string
	// ScoreBelow keeps runs with a score under it, of ScoreName when set.
	ScoreBelow *float64
	ScoreName  string
	Before     *Run
	Limit      int
}

// Store reads and writes agents, agent_versions and agent_runs.
type Store struct {
	payloads agentpayload.Keys
	pool     *pgxpool.Pool
	q        *sqlc.Queries
	// runFanout: see WithRunFanout.
	runFanout func(accountID string, plan api.Plan) bool
	// market charges for skills sold on the marketplace.
	market *marketstore.Store
	// marketReleased: see WithMarketReleased.
	marketReleased func(ctx context.Context, accountID string) bool
	// ephemeralDetach: see WithSandboxEphemeralDetach.
	ephemeralDetach bool
	// chainHash: see WithA2AChainHash.
	chainHash func(appID string) string
	// log reports work the store recovers from without failing the call,
	// such as a cache entry it could not publish. Nil discards.
	log *slog.Logger
}

// WithLogger reports recovered failures (see Store.log) at startup.
func (s *Store) WithLogger(log *slog.Logger) *Store {
	s.log = log
	return s
}

func (s *Store) logger() *slog.Logger {
	if s.log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.log
}

// WithAgentPayloadKeys configures hosted tool payload encryption at startup.
func (s *Store) WithAgentPayloadKeys(keys agentpayload.Keys) *Store {
	s.payloads = keys
	return s
}

// WithSandboxEphemeralDetach lets an ephemeral session without a task wait
// for a reattach after its replica's stream ends, as a persistent one does
// (ADR-20261122132055 amendment "adoption across a vmmd restart", step 3;
// FAAS_SANDBOX_EPHEMERAL_DETACH). Startup only.
func (s *Store) WithSandboxEphemeralDetach(on bool) *Store {
	s.ephemeralDetach = on
	return s
}

// WithMarketReleased names the accounts that may buy and sell on the
// marketplace; without it every account may. Startup only.
func (s *Store) WithMarketReleased(released func(ctx context.Context, accountID string) bool) *Store {
	s.marketReleased = released
	return s
}

// New returns a store over pool.
func New(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool, q: sqlc.New(), market: marketstore.New(pool)}
}

// CreateAgent creates an agent with its first version.
func (s *Store) CreateAgent(ctx context.Context, accountID, name, description string, spec VersionSpec, maxAgents int) (Agent, Version, error) {
	var agent Agent
	var version Version
	err := s.locked(ctx, accountID, func(tx pgx.Tx) error {
		n, err := s.q.CountActiveAgents(ctx, tx, accountID)
		if err != nil {
			return fmt.Errorf("count agents: %w", err)
		}
		if int(n) >= maxAgents {
			return &LimitError{Limit: "AgentsPerAccount", Max: maxAgents, Observed: int(n)}
		}
		row, err := s.q.InsertAgent(ctx, tx, sqlc.InsertAgentParams{AccountID: accountID, Name: name, Description: description})
		if err != nil {
			if isUniqueViolation(err) {
				return ErrNameTaken
			}
			return fmt.Errorf("insert agent: %w", err)
		}
		agent = agentFrom(sqlc.GetActiveAgentRow(row))
		agent, version, err = s.addVersion(ctx, tx, accountID, agent, spec, "")
		return err
	})
	return agent, version, err
}

// AddVersion adds the next version of an agent.
func (s *Store) AddVersion(ctx context.Context, accountID, name string, spec VersionSpec, maxVersions int) (Agent, Version, error) {
	var agent Agent
	var version Version
	err := s.locked(ctx, accountID, func(tx pgx.Tx) error {
		var err error
		if agent, err = s.activeAgent(ctx, tx, accountID, name); err != nil {
			return err
		}
		if managed, err := s.managingApp(ctx, tx, accountID, agent); err != nil {
			return err
		} else if managed != "" {
			return &ManagedError{Agent: name, App: managed}
		}
		if agent.LatestVersion >= maxVersions {
			return &LimitError{Limit: "AgentVersionsPerAgent", Max: maxVersions, Observed: agent.LatestVersion}
		}
		agent, version, err = s.addVersion(ctx, tx, accountID, agent, spec, "")
		return err
	})
	return agent, version, err
}

// addVersion inserts the agent's next version; digest is empty for one made
// through the API.
func (s *Store) addVersion(ctx context.Context, tx pgx.Tx, accountID string, agent Agent, spec VersionSpec, digest string) (Agent, Version, error) {
	params, err := s.versionParams(ctx, tx, accountID, spec)
	if err != nil {
		return Agent{}, Version{}, err
	}
	next, err := s.q.BumpAgentVersion(ctx, tx, sqlc.BumpAgentVersionParams{AgentID: agent.ID, AccountID: accountID})
	if err != nil {
		return Agent{}, Version{}, fmt.Errorf("bump agent version: %w", err)
	}
	params.AgentID, params.Version, params.SpecDigest = agent.ID, next, optText(digest)
	row, err := s.q.InsertAgentVersion(ctx, tx, params)
	if err != nil {
		return Agent{}, Version{}, fmt.Errorf("insert agent version: %w", err)
	}
	agent.LatestVersion = int(next)
	version, err := versionFrom(sqlc.GetAgentVersionRow(row))
	return agent, version, err
}

// versionParams checks what a version names and encodes its settings.
func (s *Store) versionParams(ctx context.Context, tx pgx.Tx, accountID string, spec VersionSpec) (sqlc.InsertAgentVersionParams, error) {
	none := sqlc.InsertAgentVersionParams{}
	models, err := json.Marshal(nonNilModels(spec.Harness.Models))
	if err != nil {
		return none, fmt.Errorf("encode harness models: %w", err)
	}
	if spec.CapabilityPolicy.Lists(api.AgentCapabilityWebSearch) {
		if err := s.checkSearch(ctx, tx, accountID, spec.CapabilityPolicy.Web); err != nil {
			return none, err
		}
	}
	if err := s.checkConnections(ctx, tx, accountID, spec.CapabilityPolicy.Connections()); err != nil {
		return none, err
	}
	if err := s.checkIntegrations(ctx, tx, accountID, spec.Integrations); err != nil {
		return none, err
	}
	integrations, err := json.Marshal(nonNilModels(spec.Integrations))
	if err != nil {
		return none, fmt.Errorf("encode model integrations: %w", err)
	}
	if err := s.resolveDeliveryBuckets(ctx, tx, accountID, spec.Deliveries); err != nil {
		return none, err
	}
	deliveries, err := json.Marshal(nonNilDeliveries(spec.Deliveries))
	if err != nil {
		return none, fmt.Errorf("encode deliveries: %w", err)
	}
	var policy []byte
	if spec.CapabilityPolicy != nil {
		if policy, err = json.Marshal(spec.CapabilityPolicy); err != nil {
			return none, fmt.Errorf("encode capability policy: %w", err)
		}
	}
	triggers := []byte("[]")
	if len(spec.Triggers) > 0 {
		if triggers, err = json.Marshal(spec.Triggers); err != nil {
			return none, fmt.Errorf("encode triggers: %w", err)
		}
	}
	tests := []byte("[]")
	if len(spec.Tests) > 0 {
		if tests, err = json.Marshal(spec.Tests); err != nil {
			return none, fmt.Errorf("encode tests: %w", err)
		}
	}
	var checks []byte
	if len(spec.OutcomeChecks) > 0 {
		if checks, err = json.Marshal(spec.OutcomeChecks); err != nil {
			return none, fmt.Errorf("encode outcome checks: %w", err)
		}
	}
	var setup []byte
	if spec.Setup != nil {
		if setup, err = json.Marshal(spec.Setup); err != nil {
			return none, fmt.Errorf("encode setup: %w", err)
		}
	}
	var egress []byte
	if spec.Egress != nil {
		if egress, err = json.Marshal(spec.Egress); err != nil {
			return none, fmt.Errorf("encode egress: %w", err)
		}
	}
	fanout, err := encodeFanout(spec.Fanout)
	if err != nil {
		return none, err
	}
	var memory []byte
	if spec.Memory != nil {
		if memory, err = json.Marshal(spec.Memory); err != nil {
			return none, fmt.Errorf("encode memory: %w", err)
		}
	}
	var scoring []byte
	if spec.Scoring != nil {
		if scoring, err = json.Marshal(spec.Scoring); err != nil {
			return none, fmt.Errorf("encode scoring: %w", err)
		}
	}
	var rollout []byte
	if spec.Rollout != nil {
		if rollout, err = json.Marshal(spec.Rollout); err != nil {
			return none, fmt.Errorf("encode rollout: %w", err)
		}
	}
	var offer []byte
	if spec.Offer != nil {
		if offer, err = json.Marshal(spec.Offer); err != nil {
			return none, fmt.Errorf("encode offer: %w", err)
		}
	}
	run := spec.Harness.Run
	if run == nil {
		run = []string{}
	}
	return sqlc.InsertAgentVersionParams{
		AccountID:     accountID,
		HarnessPreset: optText(spec.Harness.Preset), HarnessImage: optText(spec.Harness.Image),
		HarnessRun: run, HarnessModels: models, PromptTemplate: spec.PromptTemplate,
		RamMb: optInt(spec.RAMMB), TimeoutSec: int32(spec.TimeoutSec),
		ModelIntegrations: integrations, AiBudgetMillicents: optInt8(spec.AIBudgetMillicents), Deliveries: deliveries,
		PauseDuringModelCalls: !spec.NoModelWaitPause, CapabilityPolicy: policy, RecordContent: spec.RecordContent, KeepWorkspace: spec.KeepWorkspace,
		Checkpoints: spec.Checkpoints, Memory: memory, Scoring: scoring, LoopLimit: optInt(spec.LoopLimit),
		Triggers: triggers, Tests: tests, ResultSchema: spec.ResultSchema, Rollout: rollout, Offer: offer, Fanout: fanout, OutcomeChecks: checks, Egress: egress, Setup: setup,
	}, nil
}

// resolveDeliveryBuckets requires each bucket delivery's bucket to be the
// account's, and records the app that owns it.
func (s *Store) resolveDeliveryBuckets(ctx context.Context, tx pgx.Tx, accountID string, deliveries []Delivery) error {
	for i, d := range deliveries {
		if d.Type != api.AgentDeliveryBucket {
			continue
		}
		if !isUUID(d.Bucket) {
			return ErrBucketNotFound
		}
		app, err := s.q.ResolveAgentDeliveryBucket(ctx, tx, sqlc.ResolveAgentDeliveryBucketParams{AccountID: accountID, BucketID: d.Bucket})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrBucketNotFound
		}
		if err != nil {
			return fmt.Errorf("resolve delivery bucket: %w", err)
		}
		deliveries[i].App = app
	}
	return nil
}

func (s *Store) checkSearch(ctx context.Context, tx pgx.Tx, accountID string, raw json.RawMessage) error {
	p, err := agentsearch.Parse(raw)
	if err != nil {
		return ErrSearchIntegration
	}
	for _, b := range p.Bindings() {
		row, err := s.q.AgentSearchIntegration(ctx, tx, sqlc.AgentSearchIntegrationParams{ID: b.IntegrationID, AccountID: accountID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSearchIntegration
		}
		if err != nil {
			return fmt.Errorf("read search integration: %w", err)
		}
		if !b.Match(row.Name, row.Origin, row.AllowedMethods, row.AllowedPathPrefixes) || row.CredentialUpdatedAt.Valid == b.Anonymous {
			return ErrSearchIntegration
		}
	}
	return nil
}

// checkConnections requires each connection's integration to be one the
// gateway can call the seller's MCP server with. A later change makes the
// gateway refuse the calls instead.
func (s *Store) checkConnections(ctx context.Context, tx pgx.Tx, accountID string, connections []api.AgentConnection) error {
	for _, c := range connections {
		if c.Provider != "" {
			// The run's own tenant brings the credential, later.
			continue
		}
		row, err := s.q.AgentConnectionIntegration(ctx, tx, sqlc.AgentConnectionIntegrationParams{ID: c.Integration, AccountID: accountID})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("read connection integration: %w", err)
		}
		route := routepolicy.Policy{AllowedMethods: row.AllowedMethods, AllowedPathPrefixes: row.AllowedPathPrefixes}
		if err != nil || !route.AllowsRequest(http.MethodPost, c.Path) {
			return fmt.Errorf("%w: %s", ErrConnectionIntegration, c.Name)
		}
	}
	return nil
}

// checkIntegrations requires each named integration to be an enabled
// customer AI integration of the account for its provider. The check runs in
// the version's transaction; a later disable or delete makes the gateway
// refuse the run's calls instead.
func (s *Store) checkIntegrations(ctx context.Context, tx pgx.Tx, accountID string, integrations map[string]string) error {
	if len(integrations) == 0 {
		return nil
	}
	ids := make([]string, 0, len(integrations))
	for _, id := range integrations {
		ids = append(ids, id)
	}
	rows, err := s.q.ListAgentModelIntegrations(ctx, tx, sqlc.ListAgentModelIntegrationsParams{AccountID: accountID, Ids: ids})
	if err != nil {
		return fmt.Errorf("read model integrations: %w", err)
	}
	providers := make(map[string]string, len(rows))
	for _, row := range rows {
		providers[row.ID] = row.AiProvider
	}
	for _, provider := range sortedKeys(integrations) {
		if id := integrations[provider]; providers[id] != provider {
			return &IntegrationError{Provider: provider, IntegrationID: id}
		}
	}
	return nil
}

// Agent reads an active agent and its latest version whose settings are
// known. A newer one that is awaited or was refused can take no run.
func (s *Store) Agent(ctx context.Context, accountID, name string) (Agent, Version, error) {
	agent, err := s.activeAgent(ctx, s.pool, accountID, name)
	if err != nil {
		return Agent{}, Version{}, err
	}
	latest, err := s.q.LatestReadyAgentVersion(ctx, s.pool, sqlc.LatestReadyAgentVersionParams{AgentID: agent.ID, AccountID: accountID})
	if err != nil {
		return Agent{}, Version{}, fmt.Errorf("find latest agent version: %w", err)
	}
	version, err := s.version(ctx, s.pool, accountID, agent.ID, int(latest))
	return agent, version, err
}

// Version reads one version of an active agent.
func (s *Store) Version(ctx context.Context, accountID, name string, version int) (Version, error) {
	agent, err := s.activeAgent(ctx, s.pool, accountID, name)
	if err != nil {
		return Version{}, err
	}
	return s.version(ctx, s.pool, accountID, agent.ID, version)
}

// Agents lists active agents by name, after the given name.
func (s *Store) Agents(ctx context.Context, accountID, after string, limit int) ([]Agent, error) {
	rows, err := s.q.ListActiveAgents(ctx, s.pool, sqlc.ListActiveAgentsParams{AccountID: accountID, After: after, MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}
	out := make([]Agent, 0, len(rows))
	for _, row := range rows {
		out = append(out, agentFrom(sqlc.GetActiveAgentRow(row)))
	}
	return out, nil
}

// DeleteAgent deletes an agent that has no unfinished runs. Its versions and
// runs stay readable by run ID.
func (s *Store) DeleteAgent(ctx context.Context, accountID, name string) error {
	return s.locked(ctx, accountID, func(tx pgx.Tx) error {
		agent, err := s.activeAgent(ctx, tx, accountID, name)
		if err != nil {
			return err
		}
		if err := s.deletable(ctx, tx, accountID, agent); err != nil {
			return err
		}
		live, err := s.q.CountLiveAgentRuns(ctx, tx, sqlc.CountLiveAgentRunsParams{AgentID: agent.ID, AccountID: accountID})
		if err != nil {
			return fmt.Errorf("count live runs: %w", err)
		}
		if live > 0 {
			return ErrBusy
		}
		if _, err := s.q.MarkAgentDeleted(ctx, tx, sqlc.MarkAgentDeletedParams{AgentID: agent.ID, AccountID: accountID}); err != nil {
			return fmt.Errorf("delete agent: %w", err)
		}
		_, err = s.forget(ctx, tx, accountID, agent.ID, MemoryTenant{})
		return err
	})
}

// AdmitRun inserts a queued run, or returns the run that already holds the
// dedupe key (existing is then true). Limits are checked in the same
// transaction as the insert.
func (s *Store) AdmitRun(ctx context.Context, a Admission) (run Run, existing bool, err error) {
	var id string
	err = s.locked(ctx, a.AccountID, func(tx pgx.Tx) error {
		agent, err := s.activeAgent(ctx, tx, a.AccountID, a.Agent)
		if err != nil {
			return err
		}
		var from continued
		if a.ContinueFrom != "" {
			if a.ContinueFrom, err = s.continuable(ctx, tx, a.AccountID, a.ContinueFrom); err != nil {
				return err
			}
			if from, err = s.continued(ctx, tx, a.AccountID, agent.ID, a.ContinueFrom); err != nil {
				return err
			}
			a.TenantID = from.tenantID
		}
		if a.DedupeKey != "" {
			found, err := s.q.FindDedupedRun(ctx, tx, sqlc.FindDedupedRunParams{AgentID: agent.ID, TenantID: optText(a.TenantID), DedupeKey: a.DedupeKey})
			if err == nil {
				id, existing = found, true
				return s.linkCallback(ctx, tx, a, id)
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("find deduped run: %w", err)
			}
		}
		if a.ContinueFrom != "" {
			if a.FromStep != nil {
				if from.available, err = s.checkpointAvailable(ctx, tx, a); err != nil {
					return err
				}
			}
			if err := from.apply(&a); err != nil {
				return err
			}
		}
		if a.Issue != nil {
			active, err := s.checkIssueRun(ctx, tx, a)
			if err != nil {
				return err
			}
			if active != "" {
				id, existing = active, true
				return nil
			}
		}
		if a.Failure != nil {
			active, err := s.checkFailureRun(ctx, tx, a)
			if err != nil {
				return err
			}
			if active != "" {
				id, existing = active, true
				return nil
			}
		}
		offer, choice, err := s.admissionOffer(ctx, tx, a, agent)
		if err != nil {
			return err
		}
		id, err = s.admitChosen(ctx, tx, a, agent.ID, choice, offer)
		return err
	})
	if err != nil {
		return Run{}, false, err
	}
	run, err = s.Run(ctx, a.AccountID, id)
	return run, existing, err
}

// admitVersion checks the run's limits and targets against the version and
// inserts the run with its links. The run is charged under offer; an offer
// of revision 0 charges nothing.
func (s *Store) admitVersion(ctx context.Context, tx pgx.Tx, a Admission, agentID string, number int, offer Offer) (string, error) {
	if a.Customer != nil {
		if err := s.checkCustomerStart(ctx, tx, a, offer, number); err != nil {
			return "", err
		}
		var err error
		if a.Source, err = s.customerSource(ctx, tx, a, offer); err != nil {
			return "", err
		}
	}
	if a.MissionTask != nil {
		// The task's files were stored as a dev run's working files are.
		if err := s.useDevSource(ctx, tx, &a); err != nil {
			return "", err
		}
	}
	version, err := s.version(ctx, tx, a.AccountID, agentID, number)
	if err != nil {
		return "", err
	}
	fanout, err := s.admissionFanout(ctx, tx, a, version, offer)
	if err != nil {
		return "", err
	}
	if err := s.checkAdmission(ctx, tx, a, version, fanout); err != nil {
		return "", err
	}
	if offer.Revision != 0 {
		if err := s.checkOffer(ctx, tx, a, offer, version); err != nil {
			return "", err
		}
	}
	// A follow-up run gets the checkout with the workspace and fetches
	// nothing, so it needs no installation.
	if a.Checkout != nil && a.ContinueFrom == "" {
		resolved, err := s.resolveCheckout(ctx, tx, a.AccountID, *a.Checkout)
		if err != nil {
			return "", err
		}
		a.Checkout = &resolved
	}
	if err := s.resolveDeliveryTargets(ctx, tx, &a, version); err != nil {
		return "", err
	}
	if w := a.Workflow; w != nil && fanout != nil && w.FanoutWait > 0 {
		link := *w
		link.Wait = w.FanoutWait
		a.Workflow = &link
	}
	id, err := s.insertLinkedRun(ctx, tx, a, agentID, version, offer)
	if err != nil || fanout == nil {
		return id, err
	}
	return id, s.fanOut(ctx, tx, a, agentID, version, id, *fanout)
}

// insertLinkedRun inserts a run with its links.
func (s *Store) insertLinkedRun(ctx context.Context, tx pgx.Tx, a Admission, agentID string, version Version, offer Offer) (string, error) {
	skip, err := s.checkSkip(ctx, tx, a, agentID, version, offer)
	if err != nil {
		return "", err
	}
	id, err := s.insertRun(ctx, tx, a, agentID, version, offer, skip)
	if err != nil {
		return "", err
	}
	for _, link := range []func(context.Context, pgx.Tx, Admission, string) error{s.linkIssue, s.linkFailure, s.linkContext, s.linkContinuation, s.linkCallback, s.linkMissionTask, s.linkFanout} {
		if err := link(ctx, tx, a, id); err != nil {
			return "", err
		}
	}
	return id, nil
}

// linkContext records the context a run names in the admitting
// transaction, so agentd never claims the run without it.
func (s *Store) linkContext(ctx context.Context, tx pgx.Tx, a Admission, runID string) error {
	c := a.Context
	if c == nil {
		return nil
	}
	n, err := s.q.InsertAgentRunContext(ctx, tx, sqlc.InsertAgentRunContextParams{RunID: runID, AccountID: a.AccountID,
		Name: c.Name, RequestedVersion: optInt(c.Version)})
	if err != nil {
		return fmt.Errorf("link run context: %w", err)
	}
	if n == 0 {
		return ErrContextUnavailable
	}
	return nil
}

// runContext reads the context a run names; nil when it names none.
func (s *Store) runContext(ctx context.Context, db sqlc.DBTX, runID string) (*RunContext, error) {
	row, err := s.q.AgentRunContextName(ctx, db, runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read run context: %w", err)
	}
	return &RunContext{Name: row.Name, Version: int(row.RequestedVersion)}, nil
}

// linkCallback records a gregale_run run's thread and tool call in the
// admitting transaction, so a run admitted is always answered.
func (s *Store) linkCallback(ctx context.Context, tx pgx.Tx, a Admission, runID string) error {
	c := a.Callback
	if c == nil {
		return nil
	}
	err := s.q.InsertAgentRunCallback(ctx, tx, sqlc.InsertAgentRunCallbackParams{RunID: runID, AccountID: a.AccountID,
		EndpointID: c.EndpointID, ThreadID: c.ThreadID, ToolCallID: c.ToolCallID, ProviderCallID: optText(c.ProviderCallID),
		IssuedAt: pgtype.Timestamptz{Time: c.IssuedAt, Valid: true}})
	if err != nil {
		return fmt.Errorf("link run callback: %w", err)
	}
	return nil
}

// resolveCheckout fixes the installation that fetches a checkout at
// admission, so a later installation does not change what the run sees.
func (s *Store) resolveCheckout(ctx context.Context, tx pgx.Tx, accountID string, c Checkout) (Checkout, error) {
	installation, err := s.resolveInstallation(ctx, tx, accountID, c.InstallationID, ErrCheckoutUnavailable)
	c.InstallationID = installation
	return c, err
}

// resolveDeliveryTargets requires a destination for every delivery the
// version declares, and fixes the GitHub installation that writes the run's
// comments at admission, as for checkouts.
func (s *Store) resolveDeliveryTargets(ctx context.Context, tx pgx.Tx, a *Admission, v Version) error {
	deliveries := v.Deliveries
	if a.MissionTask != nil && a.MissionTask.Team {
		deliveries = nil // the run delivers nothing (GetAgentRunDeliveryPlan)
	}
	for _, d := range deliveries {
		if api.AgentDeliveryNeedsGitHubTarget(d.Type) && a.GitHub == nil {
			return ErrDeliveryTargetMissing
		}
		if d.Type == api.AgentDeliveryGitHubPullRequest && a.Checkout == nil {
			return ErrDeliveryCheckoutMissing
		}
	}
	if a.GitHub == nil {
		return nil
	}
	target := *a.GitHub
	installation, err := s.resolveInstallation(ctx, tx, a.AccountID, target.InstallationID, ErrGitHubUnavailable)
	if err != nil {
		return err
	}
	target.InstallationID = installation
	a.GitHub = &target
	return nil
}

// resolveInstallation returns the account's named installation, or its most
// recent one; missing is returned when there is none.
func (s *Store) resolveInstallation(ctx context.Context, tx pgx.Tx, accountID string, named int64, missing error) (int64, error) {
	installation, err := s.q.ResolveGitHubInstallation(ctx, tx, sqlc.ResolveGitHubInstallationParams{AccountID: accountID,
		InstallationID: pgtype.Int8{Int64: named, Valid: named != 0}})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, missing
	}
	if err != nil {
		return 0, fmt.Errorf("resolve GitHub installation: %w", err)
	}
	return installation, nil
}

func (s *Store) insertRun(ctx context.Context, tx pgx.Tx, a Admission, agentID string, version Version, offer Offer, checkSkip string) (string, error) {
	inputs := a.Inputs
	if len(inputs) == 0 {
		inputs = json.RawMessage(`{}`)
	}
	var prompt pgtype.Text
	if a.Prompt != nil {
		prompt = pgtype.Text{String: *a.Prompt, Valid: true}
	}
	params := sqlc.InsertAgentRunParams{
		AccountID: a.AccountID, AgentID: agentID, AgentVersion: int32(version.Version), TenantID: optText(a.TenantID),
		Trigger: a.Trigger, DedupeKey: optText(a.DedupeKey), Prompt: prompt, Inputs: inputs,
		RamMb: optInt(version.RAMMB), TimeoutSec: int32(version.TimeoutSec), InputUntrusted: a.InputUntrusted,
		RequestedAiBudgetMillicents: optInt8(a.AIBudgetMillicents),
		OfferRevision:               optInt(offer.Revision), CustomerStarted: a.Customer != nil, VersionFixed: a.versionFixed, OutcomeChecksSkip: optText(checkSkip),
	}
	if c := a.Checkout; c != nil {
		params.CheckoutRepository, params.CheckoutCommit = optText(c.Repository), optText(c.Commit)
		params.CheckoutInstallationID = optInt8(c.InstallationID)
	}
	if src := a.Source; src != nil {
		params.SourceSha256, params.SourceBytes = optText(src.SHA256), optInt8(src.Bytes)
	}
	if g := a.GitHub; g != nil {
		params.GithubRepository, params.GithubNumber = optText(g.Repository), optInt8(g.Number)
		params.GithubInstallationID = optInt8(g.InstallationID)
	}
	if w := a.Workflow; w != nil {
		params.WorkflowRunID, params.WorkflowStep, params.WorkflowEvent = optText(w.RunID), optText(w.Step), optText(w.Event)
		params.WorkflowWaitSeconds = pgtype.Float8{Float64: w.Wait.Seconds(), Valid: w.Wait > 0}
	}
	maxRun, err := s.maxRunMillicents(ctx, tx, a.AccountID, offer.OfferSpec, version)
	if err != nil {
		return "", err
	}
	id, err := s.q.InsertAgentRun(ctx, tx, params)
	if err != nil {
		return "", fmt.Errorf("insert agent run: %w", err)
	}
	if c := a.Caller; c != nil {
		if err := s.q.InsertAgentRunCaller(ctx, tx, sqlc.InsertAgentRunCallerParams{RunID: id, AccountID: a.AccountID, TraceID: c.TraceID, SpanID: c.SpanID}); err != nil {
			return "", fmt.Errorf("link agent run to its caller: %w", err)
		}
	}
	if err := s.q.NotifyAgentRunQueued(ctx, tx); err != nil {
		return "", fmt.Errorf("announce queued run: %w", err)
	}
	if offer.Revision != 0 {
		// meterd charges the run once it finishes (ADR-20261222164500 §3).
		trial, err := s.trialRun(ctx, tx, a, offer)
		if err != nil {
			return "", err
		}
		if trial || a.conversationPaid {
			maxRun = 0
		}
		if err := s.q.QueueAgentRunCharge(ctx, tx, sqlc.QueueAgentRunChargeParams{RunID: id, MaxMillicents: maxRun, Trial: trial,
			ConversationID: optText(a.paidConversation)}); err != nil {
			return "", fmt.Errorf("queue agent run charge: %w", err)
		}
	}
	if a.Customer != nil && !a.Customer.Chat {
		if err := s.q.QueueAgentRunNotice(ctx, tx, sqlc.QueueAgentRunNoticeParams{RunID: id, AccountID: a.AccountID, TenantID: a.TenantID,
			Scheduled: a.Customer.Scheduled}); err != nil {
			return "", fmt.Errorf("queue run notice: %w", err)
		}
	}
	return id, nil
}

// checkAdmission applies the tenant and plan checks of ADR-20261027090010 §4 and §5.
// The plan may have changed since the version was written, so its size and
// timeout are checked again here.
func (s *Store) checkAdmission(ctx context.Context, tx pgx.Tx, a Admission, v Version, fanout *api.AgentFanout) error {
	if err := s.checkTenant(ctx, tx, a.AccountID, a.TenantID); err != nil {
		return err
	}
	// ADR-20261214155209 amendment 4: a run's VM is billed, so an account at
	// its spend cap starts none, whichever path asked for it.
	if reached, ok, err := s.spendCapReachedIn(ctx, tx, a.AccountID); err != nil {
		return err
	} else if ok {
		return &SpendCapError{CapCents: reached.CapCents, ObservedCents: reached.ObservedCents}
	}
	if v.TimeoutSec > a.Limits.TimeoutMaxSec {
		return &LimitError{Limit: "AgentRunTimeoutMaxSec", Max: a.Limits.TimeoutMaxSec, Observed: v.TimeoutSec}
	}
	if v.RAMMB > a.Limits.RAMMBMax {
		return &LimitError{Limit: "AgentRunRAMMBMax", Max: a.Limits.RAMMBMax, Observed: v.RAMMB}
	}
	runs := 1
	if fanout != nil {
		if runs = fanout.Count; runs > a.Limits.FanoutMax {
			return &LimitError{Limit: "AgentFanoutRunsMax", Max: a.Limits.FanoutMax, Observed: runs}
		}
	}
	today, err := s.q.CountAgentRunsToday(ctx, tx, a.AccountID)
	if err != nil {
		return fmt.Errorf("count runs today: %w", err)
	}
	if int(today)+runs > a.Limits.RunsPerDay {
		return &LimitError{Limit: "AgentRunsPerDay", Max: a.Limits.RunsPerDay, Observed: int(today) + runs - 1}
	}
	queued, err := s.q.CountQueuedAgentRuns(ctx, tx, a.AccountID)
	if err != nil {
		return fmt.Errorf("count queued runs: %w", err)
	}
	if int(queued)+runs > a.Limits.QueuedMax {
		return &LimitError{Limit: "AgentRunQueuedPerAccount", Max: a.Limits.QueuedMax, Observed: int(queued) + runs - 1}
	}
	return nil
}

// Run reads one run.
func (s *Store) Run(ctx context.Context, accountID, id string) (Run, error) {
	if !isUUID(id) {
		return Run{}, ErrNotFound
	}
	row, err := s.q.GetAgentRun(ctx, s.pool, sqlc.GetAgentRunParams{RunID: id, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	if err != nil {
		return Run{}, fmt.Errorf("read agent run: %w", err)
	}
	run := runFrom(row)
	if run.Context, err = s.runContext(ctx, s.pool, id); err != nil {
		return Run{}, err
	}
	if run.Fanout, err = s.readFanout(ctx, s.pool, accountID, id); err != nil {
		return Run{}, err
	}
	run.Member, err = s.member(ctx, s.pool, id)
	return run, err
}

// Runs lists runs newest first.
func (s *Store) Runs(ctx context.Context, accountID string, f RunFilter) ([]Run, error) {
	params := sqlc.ListAgentRunsParams{AccountID: accountID, State: optText(f.State), TenantID: optText(f.TenantID),
		AwaitingApproval: f.AwaitingApproval, MaxRows: int32(f.Limit)}
	if f.Agent != "" {
		agent, err := s.activeAgent(ctx, s.pool, accountID, f.Agent)
		if errors.Is(err, ErrNotFound) {
			return []Run{}, nil
		}
		if err != nil {
			return nil, err
		}
		params.AgentID = optText(agent.ID)
	}
	if f.TenantID != "" && !isUUID(f.TenantID) {
		return []Run{}, nil
	}
	if f.ScoreBelow != nil {
		params.ScoreBelow, params.ScoreName = pgtype.Float8{Float64: *f.ScoreBelow, Valid: true}, optText(f.ScoreName)
	}
	if f.Before != nil {
		params.BeforeQueuedAt = pgtype.Timestamptz{Time: f.Before.QueuedAt, Valid: true}
		params.BeforeID = optText(f.Before.ID)
	}
	rows, err := s.q.ListAgentRuns(ctx, s.pool, params)
	if err != nil {
		return nil, fmt.Errorf("list agent runs: %w", err)
	}
	out := make([]Run, 0, len(rows))
	for _, row := range rows {
		out = append(out, runFrom(sqlc.GetAgentRunRow(row)))
	}
	return out, nil
}

// CancelRun cancels a queued run at once, and asks agentd to stop a started
// one. Cancelling a run twice is not an error; cancelling a finished run is.
func (s *Store) CancelRun(ctx context.Context, accountID, id string) (Run, error) {
	if !isUUID(id) {
		return Run{}, ErrNotFound
	}
	err := s.locked(ctx, accountID, func(tx pgx.Tx) error { return s.cancelRun(ctx, tx, accountID, id) })
	if err != nil && !errors.Is(err, errNoTransition) {
		return Run{}, err
	}
	run, readErr := s.Run(ctx, accountID, id)
	if readErr != nil {
		return Run{}, readErr
	}
	if errors.Is(err, errNoTransition) && run.State != StateCancelled {
		return run, ErrFinished
	}
	return run, nil
}

// cancelRun is CancelRun under the account's lock; errNoTransition means the
// run had ended.
func (s *Store) cancelRun(ctx context.Context, tx pgx.Tx, accountID, id string) error {
	n, err := s.q.CancelQueuedAgentRun(ctx, tx, sqlc.CancelQueuedAgentRunParams{RunID: id, AccountID: accountID})
	if err != nil {
		return fmt.Errorf("cancel queued run: %w", err)
	}
	if n > 0 {
		// A queued run that is cancelled ends here, not in agentd.
		return s.notifyFinished(ctx, tx, accountID, id)
	}
	n, err = s.q.RequestAgentRunCancel(ctx, tx, sqlc.RequestAgentRunCancelParams{RunID: id, AccountID: accountID})
	if err != nil {
		return fmt.Errorf("request run cancel: %w", err)
	}
	if n == 0 {
		return errNoTransition
	}
	if err := s.q.NotifyAgentRunCancelRequested(ctx, tx, id); err != nil {
		return fmt.Errorf("announce run cancel: %w", err)
	}
	return nil
}

// errNoTransition ends a cancel transaction that changed nothing.
var errNoTransition = errors.New("agents: no transition")

func (s *Store) activeAgent(ctx context.Context, db sqlc.DBTX, accountID, name string) (Agent, error) {
	row, err := s.q.GetActiveAgent(ctx, db, sqlc.GetActiveAgentParams{AccountID: accountID, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return Agent{}, ErrNotFound
	}
	if err != nil {
		return Agent{}, fmt.Errorf("read agent: %w", err)
	}
	return agentFrom(row), nil
}

func (s *Store) version(ctx context.Context, db sqlc.DBTX, accountID, agentID string, version int) (Version, error) {
	// Versions are int4. Converting a larger number wrapped it, so version
	// 4294967297 read (and ran) version 1 (CodeQL go/incorrect-integer-conversion).
	if version < 1 || version > math.MaxInt32 {
		return Version{}, ErrNotFound
	}
	row, err := s.q.GetAgentVersion(ctx, db, sqlc.GetAgentVersionParams{AgentID: agentID, AccountID: accountID, Version: int32(version)})
	if errors.Is(err, pgx.ErrNoRows) {
		return Version{}, ErrNotFound
	}
	if err != nil {
		return Version{}, fmt.Errorf("read agent version: %w", err)
	}
	return versionFrom(row)
}

func (s *Store) locked(ctx context.Context, accountID string, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.q.LockAccountAgents(ctx, tx, accountID); err != nil {
			return fmt.Errorf("lock account agents: %w", err)
		}
		return fn(tx)
	})
}

func agentFrom(row sqlc.GetActiveAgentRow) Agent {
	return Agent{ID: row.ID, Name: row.Name, Description: row.Description, LatestVersion: int(row.LatestVersion),
		CreatedAt: row.CreatedAt.Time, UpdatedAt: row.UpdatedAt.Time, AppID: row.AppID}
}

func versionFrom(row sqlc.GetAgentVersionRow) (Version, error) {
	var models, integrations map[string]string
	if err := json.Unmarshal(row.HarnessModels, &models); err != nil {
		return Version{}, fmt.Errorf("decode harness models: %w", err)
	}
	if err := json.Unmarshal(row.ModelIntegrations, &integrations); err != nil {
		return Version{}, fmt.Errorf("decode model integrations: %w", err)
	}
	var deliveries []Delivery
	if err := json.Unmarshal(row.Deliveries, &deliveries); err != nil {
		return Version{}, fmt.Errorf("decode deliveries: %w", err)
	}
	if len(deliveries) == 0 {
		deliveries = nil
	}
	var policy *api.AgentCapabilityPolicy
	if len(row.CapabilityPolicy) > 0 {
		policy = &api.AgentCapabilityPolicy{}
		if err := json.Unmarshal(row.CapabilityPolicy, policy); err != nil {
			return Version{}, fmt.Errorf("decode capability policy: %w", err)
		}
	}
	var checks []api.AgentOutcomeCheck
	if len(row.OutcomeChecks) > 0 {
		if err := json.Unmarshal(row.OutcomeChecks, &checks); err != nil {
			return Version{}, fmt.Errorf("decode outcome checks: %w", err)
		}
	}
	egress, err := decodeEgress(row.Egress)
	if err != nil {
		return Version{}, err
	}
	fanout, err := decodeFanout(row.Fanout)
	if err != nil {
		return Version{}, err
	}
	var memory *api.AgentMemory
	if len(row.Memory) > 0 {
		memory = &api.AgentMemory{}
		if err := json.Unmarshal(row.Memory, memory); err != nil {
			return Version{}, fmt.Errorf("decode memory: %w", err)
		}
	}
	var scoring *api.AgentScoring
	if len(row.Scoring) > 0 {
		scoring = &api.AgentScoring{}
		if err := json.Unmarshal(row.Scoring, scoring); err != nil {
			return Version{}, fmt.Errorf("decode scoring: %w", err)
		}
	}
	setup, err := setupFrom(row.Setup)
	if err != nil {
		return Version{}, err
	}
	return Version{
		Version: int(row.Version),
		VersionSpec: VersionSpec{
			Harness:        Harness{Preset: row.HarnessPreset.String, Image: row.HarnessImage.String, Run: row.HarnessRun, Models: models},
			PromptTemplate: row.PromptTemplate, RAMMB: int(row.RamMb.Int32), TimeoutSec: int(row.TimeoutSec),
			Integrations: nilIfEmpty(integrations), AIBudgetMillicents: row.AiBudgetMillicents.Int64,
			Deliveries: deliveries, NoModelWaitPause: !row.PauseDuringModelCalls, CapabilityPolicy: policy,
			RecordContent: row.RecordContent, KeepWorkspace: row.KeepWorkspace, LoopLimit: int(row.LoopLimit.Int32), Checkpoints: row.Checkpoints, Memory: memory, Scoring: scoring, ResultSchema: row.ResultSchema, Fanout: fanout, OutcomeChecks: checks, Egress: egress, Setup: setup,
		},
		CreatedAt: row.CreatedAt.Time,
	}, nil
}

func setupFrom(raw []byte) (*api.AgentSetup, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	setup := &api.AgentSetup{}
	if err := json.Unmarshal(raw, setup); err != nil {
		return nil, fmt.Errorf("decode setup: %w", err)
	}
	return setup, nil
}

func nilIfEmpty(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	return m
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func runFrom(row sqlc.GetAgentRunRow) Run {
	run := Run{
		ID: row.ID, AgentID: row.AgentID, AgentName: row.AgentName, AgentVersion: int(row.AgentVersion), TenantID: row.TenantID,
		Trigger: row.Trigger, DedupeKey: row.DedupeKey.String, Inputs: row.Inputs, State: row.State,
		RAMMB: int(row.RamMb.Int32), TimeoutSec: int(row.TimeoutSec), Attempt: int(row.Attempt),
		OutcomeCode: row.OutcomeCode.String, OutcomeMessage: row.OutcomeMessage.String, CheckStatus: row.OutcomeCheckStatus,
		QueuedAt: row.QueuedAt.Time, UpdatedAt: row.UpdatedAt.Time,
		CancelRequestedAt: optTime(row.CancelRequestedAt), StartedAt: optTime(row.StartedAt),
		RunningAt: optTime(row.RunningAt), FinishedAt: optTime(row.FinishedAt),
	}
	if row.Prompt.Valid {
		prompt := row.Prompt.String
		run.Prompt = &prompt
	}
	run.ContinuedFrom, run.Workspace, run.NoResult = row.ContinuedFrom, workspaceFrom(row), row.NoResult
	if row.ContinuedFromStep.Valid {
		step := int(row.ContinuedFromStep.Int32)
		run.ContinuedFromStep = &step
	}
	run.Checkout = checkoutFrom(row.CheckoutRepository, row.CheckoutCommit, row.CheckoutInstallationID)
	if row.GithubRepository.Valid {
		run.GitHub = &GitHubTarget{Repository: row.GithubRepository.String, Number: row.GithubNumber.Int64,
			InstallationID: row.GithubInstallationID.Int64}
	}
	if row.ExitCode.Valid {
		exit := int(row.ExitCode.Int32)
		run.ExitCode = &exit
	}
	if row.CallerTraceID != "" {
		run.Caller = &TraceContext{TraceID: row.CallerTraceID, SpanID: row.CallerSpanID}
	}
	return run
}

func checkoutFrom(repository, commit pgtype.Text, installation pgtype.Int8) *Checkout {
	if !repository.Valid {
		return nil
	}
	return &Checkout{Repository: repository.String, Commit: commit.String, InstallationID: installation.Int64}
}

func nonNilDeliveries(d []Delivery) []Delivery {
	if d == nil {
		return []Delivery{}
	}
	return d
}

func nonNilModels(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

func optText(s string) pgtype.Text { return pgtype.Text{String: s, Valid: s != ""} }

func optInt(n int) pgtype.Int4 { return pgtype.Int4{Int32: int32(n), Valid: n != 0} }

func optInt16(n int) pgtype.Int2 { return pgtype.Int2{Int16: int16(n), Valid: n != 0} }

func optInt8(n int64) pgtype.Int8 { return pgtype.Int8{Int64: n, Valid: n != 0} }

func optTime(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}

func isUUID(s string) bool {
	_, err := uuid.Parse(s)
	return err == nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func decodeEgress(raw []byte) (*api.AgentEgress, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	egress := &api.AgentEgress{}
	if err := json.Unmarshal(raw, egress); err != nil {
		return nil, fmt.Errorf("decode egress: %w", err)
	}
	return egress, nil
}
