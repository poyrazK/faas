// Package agents serves the Gregale Agents API (ADR-20261027090010): agent
// definitions, their immutable versions, and run admission. apid stores
// intents only; agentd (ADR-20261027090014) claims queued runs and owns every later
// transition. The routes belong to the internal agents capability
// (ADR-20261023115741) and answer like unregistered routes to every account
// it is not released to.
package agents

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/agentmcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/market"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

const defaultPageSize = 50

// Store is the state the handlers need; *agentstore.Store implements it.
type Store interface {
	CreateAgent(ctx context.Context, accountID, name, description string, spec agentstore.VersionSpec, maxAgents int) (agentstore.Agent, agentstore.Version, error)
	ResolveDeployment(ctx context.Context, target agentstore.DeployTarget, declared []agentstore.DeployedAgent, maxAgents int) (map[string]int, error)
	AddVersion(ctx context.Context, accountID, name string, spec agentstore.VersionSpec, maxVersions int) (agentstore.Agent, agentstore.Version, error)
	Agent(ctx context.Context, accountID, name string) (agentstore.Agent, agentstore.Version, error)
	Version(ctx context.Context, accountID, name string, version int) (agentstore.Version, error)
	Agents(ctx context.Context, accountID, after string, limit int) ([]agentstore.Agent, error)
	DeleteAgent(ctx context.Context, accountID, name string) error
	AdmitRun(ctx context.Context, a agentstore.Admission) (agentstore.Run, bool, error)
	Run(ctx context.Context, accountID, id string) (agentstore.Run, error)
	Runs(ctx context.Context, accountID string, f agentstore.RunFilter) ([]agentstore.Run, error)
	RunsOfTrace(ctx context.Context, accountID, traceID string, limit int) ([]agentstore.TraceRun, error)
	CancelRun(ctx context.Context, accountID, id string) (agentstore.Run, error)
	ChooseFanoutWinner(ctx context.Context, accountID, runID, candidateID string, deliver bool) (agentstore.Run, error)
	RunOutputs(ctx context.Context, accountID, id string) (agentstore.Outputs, error)
	RunEvents(ctx context.Context, accountID, runID string, after int64, limit int) (agentstore.RunEvents, error)
	RunEventContent(ctx context.Context, accountID, runID string, seq int64) (agentstore.RunEventContent, error)
	RunTotals(ctx context.Context, accountID, runID string) (agentstore.RunTotals, error)
	RunOutcomeChecks(ctx context.Context, accountID, runID string) ([]api.AgentRunOutcomeCheck, error)
	RunFailures(ctx context.Context, accountID, agent string, days int) (agentstore.RunFailures, error)
	RunSteps(ctx context.Context, accountID, runID string) (agentstore.RunSteps, error)
	ToolCallsAfterStep(ctx context.Context, accountID, runID string, step int) (*int64, error)
	RunApprovals(ctx context.Context, accountID, runID string) ([]agentstore.Approval, error)
	DecideRunApproval(ctx context.Context, accountID, runID, approvalID, decision, note, decidedBy string) (agentstore.Approval, error)
	RunCallerCalls(ctx context.Context, accountID, runID string) ([]agentstore.CallerCall, error)
	WaitingCallerCalls(ctx context.Context, accountID string) ([]agentstore.CallerCall, error)
	AnswerCallerCall(ctx context.Context, accountID, runID, callID, content string, isError bool) (agentstore.CallerCall, error)
	RunMemories(ctx context.Context, accountID, agent string, f agentstore.RunMemoryFilter) ([]agentstore.RunMemory, error)
	ChangeRunMemory(ctx context.Context, accountID, agent, id string, change agentstore.RunMemoryChange) (agentstore.RunMemory, error)
	DeleteRunMemory(ctx context.Context, accountID, agent, id string) error
	DeleteRunMemories(ctx context.Context, accountID, agent string, tenant agentstore.MemoryTenant) (int64, error)
}

// SetupStore reads a run's setup, nil for a run without one;
// *agentsetups.Store implements it.
type SetupStore interface {
	View(ctx context.Context, accountID, runID string) (*api.AgentRunSetup, error)
}

// Handler serves the agent routes.
type Handler struct {
	Store            Store
	WebSearchEnabled bool
	// LongRuns accepts timeouts up to api.AgentRunTimeoutMaxSec
	// (FAAS_AGENT_LONG_RUNS); without it, up to AgentRunTimeoutShortMaxSec.
	LongRuns bool
	// ConnectionsEnabled accepts capability_policy.data
	// (FAAS_OUTBOUND_AGENT_CONNECTIONS).
	ConnectionsEnabled bool
	// Prompts opens the pull requests of prompt fixes (prompt_fixes.go); nil
	// where githubd cannot serve it.
	Prompts PromptRepository
	// CallerToolsEnabled accepts capability_policy.caller_tools
	// (FAAS_OUTBOUND_AGENT_CALLER_TOOLS).
	CallerToolsEnabled bool
	// PrivateEnabled accepts capability_policy.private
	// (ADR-20261230130000).
	PrivateEnabled bool
	// ToolRulesEnabled accepts capability_policy.rules and limits
	// (FAAS_AGENT_TOOL_RULES).
	ToolRulesEnabled bool
	// Setups reads runs' setups (ADR-20261231150500 §5).
	Setups SetupStore
	// PresetDefaultTools are the tools the presets' default capability
	// policy allows (FAAS_AGENT_PRESET_DEFAULT_TOOLS); empty: no default.
	PresetDefaultTools []string
	// OutcomeChecksAllowed reports whether an account may declare outcome
	// checks; nil: nobody may.
	OutcomeChecksAllowed func(acct state.Account) bool
	// Conversations holds conversations, and ConversationsEnabled says
	// whether an account may start and continue them (conversations.go).
	Conversations        ConversationStore
	ConversationsEnabled func(acct state.Account) bool
	// ConversationFiles records the files users send, while
	// ConversationFilesEnabled (conversation_files.go).
	ConversationFiles        ConversationFileStore
	ConversationFilesEnabled func(acct state.Account) bool
	// Scores holds the scores of runs and visitors' tokens (scores.go), and
	// ScoresEnabled says whether an account may use them. ScoreAccount reads
	// the account a visitor's token belongs to.
	Scores        ScoreStore
	ScoresEnabled func(acct state.Account) bool
	ScoreAccount  func(ctx context.Context, accountID string) (state.Account, error)
	scorePace     chatLimiter
	// ConversationTokens holds the browser tokens of conversations (chat.go).
	ConversationTokens ConversationTokenStore
	// ChatAccount returns the account a browser token acts for, or
	// state.ErrNotFound when conversations are not released to it: the
	// capability gate sees only requests that carry an account's key.
	ChatAccount         func(ctx context.Context, accountID string) (state.Account, error)
	conversationStreams streamCounter
	conversationWakes   conversationWakes
	chatStreams         streamCounter
	chatPace            chatLimiter
	// Files is the artifact store holding runs' output files; nil: files
	// cannot be downloaded from this host.
	Files storage.StorageBackend
	// IssueFixGitHub reads and writes the repositories of issue fixes; nil:
	// their diffs and pull requests are unavailable (issue_fixes.go).
	IssueFixGitHub *IssueFixGitHub
	fixSlots       issueFixSlots
	// AppBySlug reads the app a dev run names (dev_runs.go).
	AppBySlug func(ctx context.Context, slug string) (state.App, error)
	// CodeAllowed reports whether an account may run agents in code; nil
	// refuses them. App reads the app such an agent belongs to (code.go).
	CodeAllowed func(acct state.Account) bool
	App         func(ctx context.Context, id string) (state.App, error)
	// InProductionRelease reports whether that app's buckets are in the
	// production scope (ADR-20261223170000).
	InProductionRelease func(ctx context.Context, app state.App) (bool, error)
	// Account reads the account whose plan bounds a release's test runs
	// (release_tests.go).
	Account func(ctx context.Context, id string) (state.Account, error)
	// ImageBuilds builds the images of agents (images.go).
	ImageBuilds ImageBuilds
	Audit       func(ctx context.Context, action, accountID string, fields map[string]any)
	Log         *slog.Logger
	ToolMetrics *ToolMetrics
	// StartStream opens a server-sent event response that outlives the
	// request budget; without it a run's timeline is only read as pages.
	StartStream  func(w http.ResponseWriter, r *http.Request) (http.ResponseWriter, context.Context, context.CancelFunc)
	eventStreams streamCounter
	// Agent callbacks (ADR-20261030125501 §3, callbacks.go). Callbacks signs
	// tokens and Inbox publishes them; without both the callback routes
	// answer capacity_unavailable. CallbackBaseURL is the public API origin
	// callback URLs start with. AgentsEnabled reports whether the agents
	// capability is on for an account. A lookup error must leave durable
	// work pending for retry. Now is time.Now unless set.
	Callbacks       *CallbackSigner
	Inbox           CallbackInbox
	CallbackBaseURL string
	// A2APushClient delivers A2A push notifications (slice 5b-3); nil uses
	// the shared egress-guarded webhook client.
	A2APushClient *http.Client
	// A2AOAuth verifies tokens of a listing's external OAuth issuer
	// (slice 5a-2); nil uses JWKS over the egress-guarded client.
	A2AOAuth A2ATokenVerifier
	// A2AClient calls outside A2A agents for outbound tasks (slice 5c); nil
	// uses the shared egress-guarded client without redirects.
	A2AClient     *http.Client
	a2aTokens     a2aTokenCache
	a2aStreams    a2aStreamSet
	AgentsEnabled func(ctx context.Context, accountID string) (bool, error)
	// RunContextsEnabled reports whether the account's runs may name an
	// agent context (the agent_run_contexts platform flag, on once every
	// agent node attaches context drives); nil refuses them.
	RunContextsEnabled func(acct state.Account) bool
	// RunWorkspacesEnabled reports whether the account's versions may keep
	// workspaces and its runs continue one (the agent_run_workspaces
	// platform flag, on once every agent node saves and restores them).
	RunWorkspacesEnabled func(acct state.Account) bool
	// RunFanoutEnabled reports whether the account's runs may fan out (the
	// agent_run_fanout platform flag, on once every agentd scores them).
	RunFanoutEnabled func(acct state.Account) bool
	// CheckOffer checks the offer block of an agent a deployment declares;
	// nil refuses the block. deployed holds every declared agent, with nil for
	// one that has no block.
	CheckOffer func(ctx context.Context, acct state.Account, agent string, deployed map[string]*api.AgentOfferRequest) (agentstore.OfferSpec, *api.Problem)
	// MemoryEnabled reports whether the account's versions may remember
	// facts between runs (the agent_memory platform flag).
	MemoryEnabled func(acct state.Account) bool
	// ScoringEnabled reports whether a model may grade the account's runs (the
	// agent_auto_scoring platform flag, with agent_run_scores).
	ScoringEnabled func(acct state.Account) bool
	// RunCheckpointsEnabled lets versions keep checkpoints and runs go back
	// to one (ADR-20261224211500); nil: no.
	RunCheckpointsEnabled func(state.Account) bool
	// EnvironmentsEnabled lets a preset run in the agent's own image
	// (ADR-20261231150500, the agent_environments platform flag); nil: no.
	EnvironmentsEnabled func(state.Account) bool
	Now                 func() time.Time
	// Revocations records closed threads; without it the callback routes
	// answer capacity_unavailable.
	Revocations CallbackRevocations
	// Access, when set, re-checks a callback's issuer and app owner each
	// time a URL is used (bug hunt 34); production wires the store.
	Access CallbackAccess
	// Sleeps holds gregale_sleep's wake-ups (ADR-20261030125501 §4,
	// tools.go); without it the toolset routes answer capacity_unavailable.
	Sleeps SleepSchedules
	// SchedulesEnabled follows the retained realtime worker switch.
	SchedulesEnabled func() bool
	// RunCallbacks lists and settles finished gregale_run runs (run_tool.go);
	// without it no apid delivers them.
	RunCallbacks           RunCallbackStore
	PipelineCallbacks      state.ExecutionPipelineCallbackStore
	StartPipeline          PipelineStarter
	PipelineToolEnabled    bool
	pipelineDeliveryMu     sync.Mutex
	pipelineCallbackCursor string
	TaskCallbacks          TaskCallbackStore
	MCPConnections         MCPConnectionCatalog
	InvokeMCP              agentmcp.Invoke
	Observations           *Observations
	DeliverMCP             func(context.Context, agentmcp.Send) error
	ApprovalInbox          state.HostedApprovalInboxStore
	HostedApprovalActive   func(context.Context, state.HostedApprovalScope) (bool, error)
	TaskExecutions         TaskExecutionReader
	StartTask              TaskStarter
	TaskToolEnabled        bool
	// Market finds and calls marketplace services for hosted agents, and
	// MarketBuyer is who an app's agents call them for (ADR-20261224104108
	// amendment 1). Nil leaves the market tools off.
	Market      Market
	MarketBuyer func(ctx context.Context, acct state.Account, appID string) (market.Buyer, error)
	// MissionsReleased decides the agent_missions platform flag
	// (ADR-20261218143724). Nil leaves the mission tools off.
	MissionsReleased MissionsReleasedFunc
	// MissionTasksReleased decides the agent_mission_tasks flag for a
	// request (ADR-20261225073835). Nil keeps mission access per account.
	MissionTasksReleased func(r *http.Request, acct state.Account) bool
	// MissionTaskToolsReleased decides the same flag for a hosted thread's
	// app. Nil leaves the task tools off.
	MissionTaskToolsReleased MissionsReleasedFunc
	// MissionWorkerAccount decides the agent_mission_workers flag (slice 3).
	// Nil leaves hosted agents out of missions' tasks.
	MissionWorkerAccount MissionWorkerAccountFunc
	// DirectoryReleased decides the agent_directory platform flag
	// (ADR-20261218143724 §2). Nil leaves the directory off.
	DirectoryReleased DirectoryReleasedFunc
	// MissionChannelReleased decides the agent_mission_channel platform
	// flag (ADR-20261218143724 §4). Nil leaves the channel off.
	MissionChannelReleased MissionsReleasedFunc
	// CrossAccountReleased decides the agent_cross_account platform flag
	// (ADR-20261218143724 §3). Nil keeps handoffs inside the account.
	CrossAccountReleased MissionsReleasedFunc
	// A2AOutboundReleased decides the agent_a2a platform flag for a sending
	// app (ADR-20261218143724 §5.2). Nil leaves outside agents unreachable.
	A2AOutboundReleased MissionsReleasedFunc
	// ResumeCaller rebuilds the app credential of a call that waited for a
	// mission budget decision (slice 1d); nil resumes without one.
	ResumeCaller ResumeCallerFunc
	// MissionReviewBase is the mission budget review page URL that a
	// mission ID completes (slice 1d); empty sends no notices.
	MissionReviewBase string
	// MissionPageBase is the mission page URL that a mission ID completes
	// (ADR-20261225073835 slice 4); empty names no page.
	MissionPageBase string
	// A2AMissions decides the agent_missions flag for the account owning
	// an A2A agent; inbound tasks then join context missions (slice 5d).
	A2AMissions A2AMissionsFunc
	// OpenA2ACredential has secretd open the secret group value an
	// organization sends to an outside agent (amendment 14); nil refuses
	// remotes whose credential is a secret group value.
	OpenA2ACredential A2ACredentialOpener
	// A2ASecretOwner authorizes naming an organization's secret group value
	// as an outside agent's credential and returns the groups' owner
	// account; it writes the refusal itself. nil refuses.
	A2ASecretOwner     func(w http.ResponseWriter, r *http.Request, orgID string) (string, bool)
	taskDeliveryMu     sync.Mutex
	taskCallbackCursor string
	// GitHubSubscriptions holds gregale_github_subscribe's subscriptions
	// (github_subscribe_tool.go); nil leaves the tool unavailable.
	GitHubSubscriptions GitHubSubscriptionStore
	// EventSubscriptions persists thread-scoped platform and webhook subscriptions.
	EventSubscriptions EventSubscriptionStore
	WorkQueues         WorkQueueStore
	// Browse admits gregale_browse's browser tasks (browse_tool.go) and
	// SandboxTasks lists and settles the ended ones; without Browse the
	// tool answers that browser sandboxes are off.
	Browse       BrowseAdmitter
	SandboxTasks SandboxTaskStore
	// RunCalls checks the run behind a capability gateway tool call
	// (run_calls.go, ADR-20261027090016 amendment 4) and RunAccount loads
	// its account when the agents capability is on for it; without both the
	// route answers capacity_unavailable. RunBrowse admits a run's
	// gregale_browse task.
	RunCalls   RunCallStore
	RunAccount func(ctx context.Context, accountID string) (state.Account, bool)
	RunBrowse  RunBrowseAdmitter
	// RunBrowserOpen and RunSessionAct admit an agent run's gregale_browser
	// session and record its actions (amendment 4, rollout step 5); the
	// sandboxes handler's AdmitRunBrowserSession and RunSessionAction.
	RunBrowserOpen RunBrowserOpener
	RunSessionAct  RunSessionActor
	// RunExecOpen admits an agent run's gregale_sandbox session; the
	// sandboxes handler's AdmitRunExecSession, once exec sessions are on.
	RunExecOpen RunExecOpener
	// RunDesktopOpen admits an agent run's gregale_desktop session, and
	// RunScreenshots reads its actions' screenshots for the gateway; the
	// sandboxes handler's AdmitRunDesktopSession and RunActionScreenshot,
	// once desktops are on.
	RunDesktopOpen RunDesktopOpener
	RunScreenshots RunScreenshotReader
	// BrowserOpen admits gregale_browser's sessions (browser_tool.go) and
	// BrowserSessions records their actions and settles the ended ones;
	// without both the tool answers that browser sessions are off.
	BrowserOpen     BrowserOpener
	BrowserSessions BrowserSessionStore
	// BrowserExtract offers gregale_browser's extract action
	// (ADR-20261210083758), FAAS_SANDBOX_BROWSER_EXTRACT. Unset, the tool
	// neither lists nor takes it.
	BrowserExtract bool
	// BrowserFormActions offers gregale_browser's form and page actions
	// (ADR-20261211201414 §6), FAAS_SANDBOX_BROWSER_FORM_ACTIONS. Unset, the
	// tool neither lists nor takes them.
	BrowserFormActions bool
	// BrowserHelp offers gregale_browser's request_help (ADR-20261202083459
	// amendment 1), FAAS_SANDBOX_BROWSER_HELP with the live view on. Unset,
	// the action is refused.
	BrowserHelp bool
	// BrowserTypeSecret offers its type_secret and open's credentials
	// (amendment 2).
	BrowserTypeSecret bool
	// SandboxActionInterval is how often ended actions are looked for
	// besides agentd's end notifications; 250 ms when zero.
	SandboxActionInterval time.Duration
	// DesktopOpen admits gregale_desktop's sessions (desktop_tool.go),
	// whose actions BrowserSessions records too; nil leaves the tool
	// unlisted (ADR-20261124075005 amendment 4).
	DesktopOpen DesktopOpener
	// DesktopSteps offers gregale_desktop's steps action (ADR-20261124075005
	// amendment 23), FAAS_AGENT_DESKTOP_STEPS; set once schedd, agentd and
	// vmmd run them. Unset, the tool neither lists nor takes steps.
	DesktopSteps bool
	// DesktopText offers gregale_desktop's find_text action and clicks by
	// text (ADR-20261124075005 amendment 25), FAAS_AGENT_DESKTOP_TEXT; set
	// once schedd, agentd and vmmd run them and the desktop image has
	// Tesseract. Unset, the tool neither lists nor takes them.
	DesktopText bool
	// DesktopChooseFile offers gregale_desktop's choose_file action
	// (ADR-20261124075005 amendment 26), FAAS_AGENT_DESKTOP_CHOOSE_FILE; set
	// once schedd, agentd and vmmd run it and the desktop image has
	// gregale-desktop choose-file. Unset, the tool neither lists nor takes it.
	DesktopChooseFile bool
	// DesktopHelp and DesktopTypeSecret offer gregale_desktop's request_help
	// and type_secret actions, and typed credentials in open
	// (ADR-20261124075005 amendment 27), FAAS_AGENT_DESKTOP_HELP and
	// FAAS_AGENT_DESKTOP_TYPE_SECRET. Unset, the tool neither lists nor
	// takes them.
	DesktopHelp, DesktopTypeSecret bool
	// ExecOpen admits gregale_sandbox's sessions (sandbox_tool.go), whose
	// actions BrowserSessions records too; nil leaves the tool unlisted
	// (ADR-20261207200000).
	ExecOpen       ExecOpener
	callbackLimits callbackLimiter
}

// CreateAgent handles POST /v1/agents.
func (h *Handler) CreateAgent(w http.ResponseWriter, r *http.Request, acct state.Account) {
	maxAgents := api.AgentsPerAccount[acct.Plan.PlanIndex()]
	if maxAgents == 0 {
		api.WriteProblem(w, api.ErrAgentLimit(acct.Plan, "AgentsPerAccount", 0, 1))
		return
	}
	var body api.CreateAgentRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.AgentRequestMaxBytes) {
		return
	}
	if prob := firstProblem(validName(body.Name), validDescription(body.Description)); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	spec, prob := h.apiVersionSpec(body.AgentVersionSpec, acct.Plan, true)
	if prob == nil {
		prob = firstProblem(h.runWorkspaceProblem(acct, spec.KeepWorkspace, spec.Checkpoints), h.memoryProblem(acct, spec.Memory != nil), h.scoringProblem(acct, spec.Scoring != nil), h.fanoutProblem(acct, spec.Fanout), h.environmentProblem(acct, spec))
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	agent, version, err := h.Store.CreateAgent(r.Context(), acct.ID, body.Name, body.Description, spec, maxAgents)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent.create", err))
		return
	}
	h.Audit(r.Context(), "agent.created", acct.ID, map[string]any{"agent_id": agent.ID, "name": agent.Name, "version": version.Version})
	httpkit.WriteJSON(w, http.StatusCreated, agentJSON(agent, &version))
}

// ListAgents handles GET /v1/agents.
func (h *Handler) ListAgents(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limit, prob := pageSize(r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	list, err := h.Store.Agents(r.Context(), acct.ID, r.URL.Query().Get("after"), limit+1)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent.list", err))
		return
	}
	out := api.AgentList{Items: make([]api.Agent, 0, min(len(list), limit))}
	for i, agent := range list {
		if i == limit {
			out.NextAfter = list[i-1].Name
			break
		}
		out.Items = append(out.Items, agentJSON(agent, nil))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetAgent handles GET /v1/agents/{agent}.
func (h *Handler) GetAgent(w http.ResponseWriter, r *http.Request, acct state.Account) {
	agent, version, err := h.Store.Agent(r.Context(), acct.ID, r.PathValue("agent"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent.get", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, agentJSON(agent, &version))
}

// DeleteAgent handles DELETE /v1/agents/{agent}.
func (h *Handler) DeleteAgent(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name := r.PathValue("agent")
	if err := h.Store.DeleteAgent(r.Context(), acct.ID, name); err != nil {
		api.WriteProblem(w, h.problem(acct, "agent.delete", err))
		return
	}
	h.Audit(r.Context(), "agent.deleted", acct.ID, map[string]any{"name": name})
	w.WriteHeader(http.StatusNoContent)
}

// CreateVersion handles POST /v1/agents/{agent}/versions.
func (h *Handler) CreateVersion(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var body api.AgentVersionSpec
	if !httpkit.DecodeJSONLimit(w, r, &body, api.AgentRequestMaxBytes) {
		return
	}
	if body.CapabilityPolicy == nil {
		policy, err := h.latestPolicy(r.Context(), acct.ID, r.PathValue("agent"))
		if err != nil {
			api.WriteProblem(w, h.problem(acct, "agent.version_create", err))
			return
		}
		body.CapabilityPolicy = policy
	}
	spec, prob := h.apiVersionSpec(body, acct.Plan, false)
	if prob == nil {
		prob = firstProblem(h.runWorkspaceProblem(acct, spec.KeepWorkspace, spec.Checkpoints), h.memoryProblem(acct, spec.Memory != nil), h.scoringProblem(acct, spec.Scoring != nil), h.fanoutProblem(acct, spec.Fanout), h.environmentProblem(acct, spec))
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	maxVersions := api.AgentVersionsPerAgent[acct.Plan.PlanIndex()]
	agent, version, err := h.Store.AddVersion(r.Context(), acct.ID, r.PathValue("agent"), spec, maxVersions)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent.version_create", err))
		return
	}
	h.Audit(r.Context(), "agent.version_created", acct.ID, map[string]any{"agent_id": agent.ID, "name": agent.Name, "version": version.Version})
	httpkit.WriteJSON(w, http.StatusCreated, versionJSON(version))
}

// latestPolicy is the capability policy of the agent's latest version, for
// a new version that names none (ADR-20261027090016 amendment 4 rollout
// step 7): changing a prompt never changes what a run may reach. A latest
// version without a policy gives an empty one, which keeps models only.
func (h *Handler) latestPolicy(ctx context.Context, accountID, name string) (*api.AgentCapabilityPolicy, error) {
	_, latest, err := h.Store.Agent(ctx, accountID, name)
	if err != nil {
		return nil, err
	}
	if latest.CapabilityPolicy == nil {
		return &api.AgentCapabilityPolicy{}, nil
	}
	p := *latest.CapabilityPolicy
	return &p, nil
}

// GetVersion handles GET /v1/agents/{agent}/versions/{version}.
func (h *Handler) GetVersion(w http.ResponseWriter, r *http.Request, acct state.Account) {
	number, err := strconv.Atoi(r.PathValue("version"))
	if err != nil || number < 1 {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeAgentNotFound, "Agent version not found", "versions are numbered from 1"))
		return
	}
	version, err := h.Store.Version(r.Context(), acct.ID, r.PathValue("agent"), number)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent.version_get", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, versionJSON(version))
}

// CreateRun handles POST /v1/agents/{agent}/runs. A new run answers 202; a
// dedupe key already used answers 200 with the run that holds it.
func (h *Handler) CreateRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var body api.CreateAgentRunRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.AgentRequestMaxBytes) {
		return
	}
	admission, prob := runRequest(body)
	if prob == nil {
		prob = h.runContextProblem(acct, admission)
	}
	if prob == nil {
		prob = h.runWorkspaceProblem(acct, admission.ContinueFrom != "", admission.FromStep != nil)
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	admission.AccountID, admission.Agent = acct.ID, r.PathValue("agent")
	admission.Limits, admission.Caller = agentstore.PlanLimits(acct.Plan), callerTrace(r.Context(), r.Header)
	if prob := h.runFanout(acct, body.Fanout, &admission); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	run, existing, err := h.Store.AdmitRun(r.Context(), admission)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.create", err))
		return
	}
	out := runJSON(run)
	if out.ToolCallsAfterStep, err = h.toolCallsAfterStep(r.Context(), acct.ID, run); err != nil {
		// The run is admitted, and reading it shows the count.
		h.Log.WarnContext(r.Context(), "agent run: count the tool calls after its step", "run_id", run.ID, "err", err)
	}
	if existing {
		httpkit.WriteJSON(w, http.StatusOK, out)
		return
	}
	h.Audit(r.Context(), "agent_run.created", acct.ID, map[string]any{"run_id": run.ID, "agent_id": run.AgentID,
		"version": run.AgentVersion, "tenant_id": run.TenantID})
	httpkit.WriteJSON(w, http.StatusAccepted, out)
}

// toolCallsAfterStep counts what going back to a step did not undo; nil for
// a run that did not.
func (h *Handler) toolCallsAfterStep(ctx context.Context, accountID string, run agentstore.Run) (*int64, error) {
	if run.ContinuedFromStep == nil {
		return nil, nil
	}
	return h.Store.ToolCallsAfterStep(ctx, accountID, run.ContinuedFrom, *run.ContinuedFromStep)
}

// ListRuns handles GET /v1/agent-runs, filtered by agent, state and tenant.
func (h *Handler) ListRuns(w http.ResponseWriter, r *http.Request, acct state.Account) {
	f, prob := h.runFilter(r, acct)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	limit := f.Limit
	f.Limit++
	runs, err := h.Store.Runs(r.Context(), acct.ID, f)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.list", err))
		return
	}
	out := api.AgentRunList{Items: make([]api.AgentRun, 0, min(len(runs), limit))}
	for i, run := range runs {
		if i == limit {
			out.NextBefore = runs[i-1].ID
			break
		}
		out.Items = append(out.Items, runJSON(run))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetRun handles GET /v1/agent-runs/{id}.
func (h *Handler) GetRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	run, err := h.Store.Run(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.get", err))
		return
	}
	out := runJSON(run)
	totals, err := h.Store.RunTotals(r.Context(), acct.ID, run.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.get", err))
		return
	}
	steps, err := h.Store.RunSteps(r.Context(), acct.ID, run.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.get", err))
		return
	}
	if out.ToolCallsAfterStep, err = h.toolCallsAfterStep(r.Context(), acct.ID, run); err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.get", err))
		return
	}
	if store, ok := h.Store.(DevRunStore); ok {
		if out.InputUntrusted, err = store.RunInputUntrusted(r.Context(), acct.ID, run.ID); err != nil {
			api.WriteProblem(w, h.problem(acct, "agent_run.get", err))
			return
		}
	}
	if h.Setups != nil {
		if out.Setup, err = h.Setups.View(r.Context(), acct.ID, run.ID); err != nil {
			api.WriteProblem(w, h.problem(acct, "agent_run.get", err))
			return
		}
	}
	out.Usage, out.Checkpoints = usageJSON(totals), checkpointsJSON(steps)
	if out.OutcomeChecks, err = h.Store.RunOutcomeChecks(r.Context(), acct.ID, run.ID); err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.get", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// TraceRun reads a run with its usage, for an export of its trace.
func (h *Handler) TraceRun(ctx context.Context, accountID, runID string) (api.AgentRun, error) {
	run, err := h.Store.Run(ctx, accountID, runID)
	if err != nil {
		return api.AgentRun{}, err
	}
	totals, err := h.Store.RunTotals(ctx, accountID, runID)
	if err != nil {
		return api.AgentRun{}, err
	}
	out := runJSON(run)
	out.Usage = usageJSON(totals)
	return out, nil
}

// GetRunOutputs handles GET /v1/agent-runs/{id}/outputs: a finished run's
// result.json, output file manifest and log tail (ADR-20261027090010 §8). A run still
// in progress has none yet; one that ended without any returns empty
// outputs.
func (h *Handler) GetRunOutputs(w http.ResponseWriter, r *http.Request, acct state.Account) {
	run, err := h.Store.Run(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.get", err))
		return
	}
	if !run.Terminal() {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeAgentRunNotFinished, "Run not finished",
			"the run has no outputs until it finishes"))
		return
	}
	out, err := h.Store.RunOutputs(r.Context(), acct.ID, run.ID)
	if err != nil && !errors.Is(err, agentstore.ErrNotFound) {
		api.WriteProblem(w, h.problem(acct, "agent_run.get", err))
		return
	}
	body := outputsJSON(out)
	body.Partial = run.State != agentstore.StateSucceeded && (len(body.Result) > 0 || len(body.Files) > 0)
	httpkit.WriteJSON(w, http.StatusOK, body)
}

// GetRunOutputFile handles GET /v1/agent-runs/{id}/outputs/files/{name...}:
// the contents of one output file, as kept in the artifact store.
func (h *Handler) GetRunOutputFile(w http.ResponseWriter, r *http.Request, acct state.Account) {
	out, err := h.Store.RunOutputs(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.get", err))
		return
	}
	h.ServeRunFile(w, r, r.PathValue("id"), r.PathValue("name"), out.Files)
}

// ServeRunFile writes the contents of the run's output file of that name, or
// the problem.
func (h *Handler) ServeRunFile(w http.ResponseWriter, r *http.Request, runID, name string, files []agentstore.OutputFile) {
	for _, f := range files {
		if f.Name != name || f.Key == "" {
			continue
		}
		if h.Files == nil {
			api.WriteProblem(w, api.ErrCapacity("output files are unavailable on this control-plane host"))
			return
		}
		body, err := h.Files.Get(r.Context(), f.Key)
		if err != nil {
			h.Log.Warn("agents: read output file", "run_id", runID, "err", err)
			api.WriteProblem(w, api.ErrCapacity("the output file could not be read"))
			return
		}
		defer func() { _ = body.Close() }()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.Itoa(f.Size))
		w.Header().Set("Content-Disposition", "attachment")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = io.Copy(w, io.LimitReader(body, int64(f.Size)))
		return
	}
	api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeAgentOutputFileNotFound, "Output file not found",
		"the run kept no output file of that name"))
}

// CancelRun handles DELETE /v1/agent-runs/{id}: a queued run is cancelled at
// once; agentd stops a started one after a short grace period.
func (h *Handler) CancelRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	run, err := h.Store.CancelRun(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.cancel", err))
		return
	}
	h.Audit(r.Context(), "agent_run.cancel_requested", acct.ID, map[string]any{"run_id": run.ID, "state": run.State})
	httpkit.WriteJSON(w, http.StatusOK, runJSON(run))
}

func (h *Handler) runFilter(r *http.Request, acct state.Account) (agentstore.RunFilter, *api.Problem) {
	limit, prob := pageSize(r)
	if prob != nil {
		return agentstore.RunFilter{}, prob
	}
	q := r.URL.Query()
	f := agentstore.RunFilter{Agent: q.Get("agent"), State: q.Get("state"), Limit: limit}
	// Waiting for a tool decision is a view of a running agent, not a
	// lifecycle transition. Other calls on the run may still be executing.
	if f.State == "awaiting_approval" {
		f.State, f.AwaitingApproval = agentstore.StateRunning, true
	}
	if f.State != "" && !runStates[f.State] {
		return f, api.ErrValidation("state is not a run state")
	}
	if tenant := q.Get("tenant"); tenant != "" {
		id, prob := runRequest(api.CreateAgentRunRequest{Tenant: tenant})
		if prob != nil {
			return f, prob
		}
		f.TenantID = id.TenantID
	}
	if prob := scoreFilter(q.Get("score"), q.Get("score_below"), &f); prob != nil {
		return f, prob
	}
	if before := q.Get("before"); before != "" {
		run, err := h.Store.Run(r.Context(), acct.ID, before)
		if err != nil {
			return f, h.problem(acct, "agent_run.list", err)
		}
		f.Before = &run
	}
	return f, nil
}

func pageSize(r *http.Request) (int, *api.Problem) {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return defaultPageSize, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > api.AgentListPageMax {
		return 0, api.ErrValidation("limit must be between 1 and " + strconv.Itoa(api.AgentListPageMax))
	}
	return n, nil
}

// runContextProblem refuses a run that names a context while runs with
// contexts are not released: an agent node of the previous release would
// start it without its drives.
func (h *Handler) runContextProblem(acct state.Account, a agentstore.Admission) *api.Problem {
	if a.Context == nil || h.RunContextsEnabled != nil && h.RunContextsEnabled(acct) {
		return nil
	}
	return api.NewProblem(http.StatusUnprocessableEntity, "agent_run_contexts_unavailable", "Agent contexts are not available to runs yet",
		"runs cannot name an agent context until every agent node attaches context drives")
}

// runWorkspaceProblem refuses keeping or continuing a workspace while it is
// not released, and checkpoints and going back to one likewise: an agent
// node of the previous release would keep nothing.
func (h *Handler) runWorkspaceProblem(acct state.Account, workspace, checkpoints bool) *api.Problem {
	switch {
	case workspace && (h.RunWorkspacesEnabled == nil || !h.RunWorkspacesEnabled(acct)):
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentRunWorkspacesUnavailable, "Run workspaces are not available yet",
			"runs cannot keep or continue a workspace until every agent node supports it")
	case checkpoints && (h.RunCheckpointsEnabled == nil || !h.RunCheckpointsEnabled(acct)):
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentRunCheckpointsUnavailable, "Run checkpoints are not available yet",
			"runs cannot take checkpoints or go back to a step until every agent node supports it")
	}
	return nil
}

// environmentProblem refuses a preset in an image of the agent's own, and a
// setup, while an agent node may be too old to run it. An image without a
// preset is older and always allowed.
func (h *Handler) environmentProblem(acct state.Account, spec agentstore.VersionSpec) *api.Problem {
	harness := spec.Harness
	if spec.Setup != nil && harness.Image != "" {
		return api.ErrValidation("setup cannot be used with harness.build yet; run the command in the Dockerfile, or remove one of them")
	}
	if h.EnvironmentsEnabled != nil && h.EnvironmentsEnabled(acct) {
		return nil
	}
	if spec.Setup != nil {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentEnvironmentsUnavailable, "Agent setups are not available yet",
			"setup cannot be used yet; remove it")
	}
	if harness.Preset == "" || harness.Image == "" {
		return nil
	}
	return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentEnvironmentsUnavailable, "Presets in your own image are not available yet",
		"harness.preset cannot be used with harness.build yet; set one of them")
}

// problem maps a store error to the customer's problem.
func (h *Handler) problem(acct state.Account, operation string, err error) *api.Problem {
	var limit *agentstore.LimitError
	var customerKey *agentstore.CustomerKeyError
	var integration *agentstore.IntegrationError
	var spendCap *agentstore.SpendCapError
	var fanout *agentstore.FanoutError
	if p := firstProblem(deployProblem(err), conversationProblem(err)); p != nil {
		return p
	}
	switch {
	case errors.As(err, &spendCap):
		return api.ErrSandboxSpendCapReached(spendCap.ObservedCents, spendCap.CapCents)
	case errors.As(err, &limit):
		return api.ErrAgentLimit(acct.Plan, limit.Limit, limit.Max, limit.Observed)
	case errors.Is(err, agentstore.ErrSearchIntegration):
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentIntegrationInvalid, "Search integration not usable",
			"web.search must name an enabled search integration of this account with the required route, budget and credential")
	case errors.Is(err, agentstore.ErrConnectionIntegration):
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentIntegrationInvalid, "Connection integration not usable",
			"each connection's integration must be an enabled customer integration of this account with a stored credential, and allow POST to the connection's path")
	case errors.As(err, &integration):
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentIntegrationInvalid, "Model integration not usable",
			fmt.Sprintf("integrations.%s must name an enabled customer %s AI integration of the account", integration.Provider, integration.Provider))
	case errors.Is(err, agentstore.ErrNoRollout):
		return api.NewProblem(http.StatusNotFound, api.CodeAgentRolloutNotFound, "No rollout",
			"the agent has no gradual rollout, or its rollout has ended")
	case errors.Is(err, agentstore.ErrNotFound):
		return notFound(operation)
	case errors.Is(err, agentstore.ErrNoContent):
		return api.NewProblem(http.StatusNotFound, api.CodeAgentRunContentNotFound, "No recorded content",
			fmt.Sprintf("the event has no recorded content: its agent version does not set record_content, a content limit was reached, or it is older than %d days",
				api.AgentRunContentRetentionDays))
	case errors.Is(err, agentstore.ErrMemoryExists):
		return api.NewProblem(http.StatusConflict, api.CodeAgentMemoryExists, "Fact already remembered",
			"the agent already has a fact with this text for the same tenant; delete one of them")
	case errors.Is(err, agentstore.ErrNotFinished):
		return api.NewProblem(http.StatusConflict, api.CodeAgentRunNotFinished, "Run not finished",
			"the run in continue_from has not finished; wait for it to end, or cancel it")
	case errors.Is(err, agentstore.ErrWorkspaceUnavailable):
		return api.NewProblem(http.StatusConflict, api.CodeAgentRunWorkspaceUnavailable, "Run cannot be continued",
			fmt.Sprintf("the run in continue_from has no kept workspace: its agent version does not set keep_workspace, its files could not be kept, or they expired (%d days, or sooner when newer runs took their place)",
				api.AgentRunWorkspaceRetentionDays))
	case errors.Is(err, agentstore.ErrCheckpointUnavailable):
		return api.NewProblem(http.StatusConflict, api.CodeAgentRunCheckpointUnavailable, "Run cannot go back to that step",
			fmt.Sprintf("the run in continue_from has no checkpoint of from_step: its agent version does not set checkpoints, the run took none there, or they expired (%d days, or sooner when newer runs took their place); GET /v1/agent-runs/{id} lists the steps it has",
				api.AgentRunWorkspaceRetentionDays))
	case errors.Is(err, agentstore.ErrNameTaken):
		return api.NewProblem(http.StatusConflict, api.CodeAgentNameTaken, "Agent name taken", "the account already has an agent of that name")
	case errors.Is(err, agentstore.ErrBusy):
		return api.NewProblem(http.StatusConflict, api.CodeAgentBusy, "Agent has unfinished runs", "cancel or wait for the agent's runs before deleting it")
	case errors.Is(err, agentstore.ErrTenantNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeAgentTenantNotFound, "Tenant not found", "the account has no such platform tenant")
	case errors.As(err, &fanout):
		return invalidFanout(fanout.Err, acct.Plan)
	case errors.Is(err, agentstore.ErrFanoutSold):
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentRunFanoutUnavailable, "Sold runs do not fan out",
			"the agent is offered to platform tenants, and a run charged to one runs once; omit fanout")
	case errors.Is(err, agentstore.ErrPresetNotOfferable):
		return api.NewProblem(http.StatusConflict, api.CodeAgentPresetNotOfferable, "Preset cannot be offered",
			"the agent is offered to platform tenants, but this version uses the claude-code preset, which cannot be sold on your model key")
	case errors.As(err, &customerKey):
		return api.NewProblem(http.StatusConflict, api.CodeAgentCustomerKeyRequired, "Customer model key required",
			"the agent runs on the customer's own model key, and the tenant has stored none for "+strings.Join(customerKey.Providers, ", "))
	case errors.Is(err, agentstore.ErrOfferConnection):
		return api.ErrValidation("the offer's connections may name only providers the agent's own connections use")
	case errors.Is(err, agentstore.ErrCustomerKeyIntegration):
		return api.NewProblem(http.StatusConflict, api.CodeAgentCustomerKeyIntegration, "Agent cannot use customer keys",
			"the agent is offered on the customer's own model key, but this version names no model integration, or one that is not on the provider's own API")
	case errors.Is(err, agentstore.ErrTenantCurrency):
		return api.NewProblem(http.StatusConflict, api.CodeAgentTenantCurrency, "Tenant not billed in USD",
			"the agent's offer is priced in USD, but the tenant's rate card is in another currency, so the run could not be billed")
	case errors.Is(err, agentstore.ErrTenantInactive):
		return api.NewProblem(http.StatusConflict, api.CodeAgentTenantInactive, "Tenant not active", "the tenant is suspended")
	case errors.Is(err, agentstore.ErrCheckoutUnavailable):
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentCheckoutUnavailable, "Checkout unavailable",
			"the account has no such GitHub installation; install the Gregale GitHub App on the repository's owner first")
	case errors.Is(err, agentstore.ErrContextUnavailable):
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentRunContextUnavailable, "Agent context unavailable",
			"the account has no such agent context; create it with `gregale agent context create` first")
	case errors.Is(err, agentstore.ErrGitHubUnavailable):
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentGitHubUnavailable, "GitHub unavailable",
			"the account has no such GitHub installation; install the Gregale GitHub App on the repository's owner first")
	case errors.Is(err, agentstore.ErrDeliveryTargetMissing):
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentDeliveryTargetMissing, "Delivery target missing",
			"the agent version declares a GitHub delivery; name the issue or pull request in github")
	case errors.Is(err, agentstore.ErrDeliveryCheckoutMissing):
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentDeliveryTargetMissing, "Delivery checkout missing",
			"the agent version opens a pull request with the run's changes; name the repository and commit in checkout")
	case errors.Is(err, agentstore.ErrBucketNotFound):
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentBucketNotFound, "Bucket not found",
			"a bucket delivery names a bucket the account does not have")
	case errors.Is(err, agentstore.ErrFinished):
		return api.NewProblem(http.StatusConflict, api.CodeAgentRunFinished, "Run already finished", "a finished run cannot be cancelled")
	}
	return httpkit.CustomerInternalProblem(h.Log, operation, "the agent request could not be completed", "retry the request", err)
}

// notFound names what was missing: a run, or an agent or its version.
func notFound(operation string) *api.Problem {
	switch operation {
	case "agent_run.get", "agent_run.cancel", "agent_run.list", "agent_run.events", "agent_run.content":
		return api.NewProblem(http.StatusNotFound, api.CodeAgentRunNotFound, "Agent run not found", "the account has no such agent run")
	case "agent.memory":
		return api.NewProblem(http.StatusNotFound, api.CodeAgentMemoryNotFound, "Fact not found",
			"the account has no such agent, or the agent remembers no such fact")
	case "agent_run.approval":
		return api.NewProblem(http.StatusNotFound, api.CodeAgentRunApprovalNotFound, "Approval not found",
			"the account has no such agent run, or the run has no such approval")
	case "agent_run.tool_call":
		return api.NewProblem(http.StatusNotFound, api.CodeAgentRunToolCallNotFound, "Tool call not found",
			"the account has no such agent run, or the run has no such tool call")
	}
	return api.NewProblem(http.StatusNotFound, api.CodeAgentNotFound, "Agent not found", "the account has no such agent or version")
}

func firstProblem(problems ...*api.Problem) *api.Problem {
	for _, p := range problems {
		if p != nil {
			return p
		}
	}
	return nil
}
