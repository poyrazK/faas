package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Agent API (ADR-20261027090010). The routes belong to the internal agents
// capability (ADR-20261023115741); they stay out of the public OpenAPI spec
// and the generated SDKs until launch.

// Agent harness presets Gregale publishes (ADR-20261027090010 §2).
const (
	AgentPresetCodex      = "codex"
	AgentPresetOpenCode   = "opencode"
	AgentPresetClaudeCode = "claude-code"
)

// Model providers a harness may point at the relay (ADR-20261027090010 §3).
const (
	AgentModelOpenAI    = "openai"
	AgentModelAnthropic = "anthropic"
)

// Agent problem codes.
const (
	CodeAgentNotFound    = "agent_not_found"
	CodeAgentNameTaken   = "agent_name_taken"
	CodeAgentBusy        = "agent_busy"
	CodeAgentRunNotFound = "agent_run_not_found"
	CodeAgentRunFinished = "agent_run_finished"
	// CodeAgentToolDenied: the run's version policy does not let it call
	// the tool (ADR-20261027090016 §3: a tool it does not name is denied).
	CodeAgentToolDenied = "agent_tool_denied"
	// CodeAgentRunApprovalNotFound: the run has no such approval;
	// CodeAgentRunApprovalClosed: the tool request is no longer pending
	// (ADR-20261027090016 amendment 2).
	CodeAgentRunApprovalNotFound = "agent_run_approval_not_found"
	CodeAgentRunApprovalClosed   = "agent_run_approval_closed"
	// CodeAgentRunToolCallNotFound: the run has no such call of a caller
	// tool; CodeAgentRunToolCallClosed: nothing waits for its answer any
	// more (ADR-20261227160000 §2).
	CodeAgentRunToolCallNotFound = "agent_run_tool_call_not_found"
	CodeAgentRunToolCallClosed   = "agent_run_tool_call_closed"
	// CodeAgentRunNotFinished: the run has no outputs until it finishes.
	CodeAgentRunNotFinished = "agent_run_not_finished"
	// CodeAgentRunWorkspaceUnavailable: the run to continue left no
	// workspace, or it expired.
	CodeAgentRunWorkspaceUnavailable = "agent_run_workspace_unavailable"
	// CodeAgentRunWorkspacesUnavailable: runs cannot keep or continue
	// workspaces on this platform yet.
	CodeAgentRunWorkspacesUnavailable = "agent_run_workspaces_unavailable"
	// CodeAgentMemoryUnavailable: agents cannot remember on this platform
	// yet. CodeAgentMemoryNotFound: the agent has no such fact.
	// CodeAgentMemoryExists: it already has that fact for the tenant.
	CodeAgentMemoryUnavailable = "agent_memory_unavailable"
	// CodeAgentScoringUnavailable: a model cannot grade this account's runs
	// yet.
	CodeAgentScoringUnavailable = "agent_scoring_unavailable"
	CodeAgentMemoryNotFound     = "agent_memory_not_found"
	CodeAgentMemoryExists       = "agent_memory_exists"
	// CodeAgentRunCheckpointUnavailable: the run in continue_from has no
	// checkpoint of from_step, or it expired.
	CodeAgentRunCheckpointUnavailable = "agent_run_checkpoint_unavailable"
	// CodeAgentRunCheckpointsUnavailable: runs cannot take checkpoints or go
	// back to a step on this platform yet.
	CodeAgentRunCheckpointsUnavailable = "agent_run_checkpoints_unavailable"
	// CodeAgentEnvironmentsUnavailable: a preset cannot run in the agent's own
	// image yet (ADR-20261231150500).
	CodeAgentEnvironmentsUnavailable = "agent_environments_unavailable"
	// CodeAgentRunContentNotFound: the event has no recorded content, or it
	// has expired.
	CodeAgentRunContentNotFound = "agent_run_content_not_found"
	// CodeAgentOutputFileNotFound: the run kept no such output file.
	CodeAgentOutputFileNotFound = "agent_output_file_not_found"
	CodeAgentTenantNotFound     = "agent_tenant_not_found"
	CodeAgentTenantInactive     = "agent_tenant_inactive"
	CodeAgentLimit              = "agent_limit"
	// CodeAgentCallbackRateLimited: a thread got more callbacks in a minute
	// than AgentCallbacksPerMinutePerThread.
	CodeAgentCallbackRateLimited = "agent_callback_rate_limited"
	// CodeAgentWriteRateLimited: an agent connection wrote faster than its
	// writes-per-minute (ADR-20261213183141 §3).
	CodeAgentWriteRateLimited = "agent_write_rate_limited"
	// CodeAgentPaused: the connection's failure breaker paused its writes
	// (ADR-20261213183141 §4).
	CodeAgentPaused = "agent_paused"
	// CodeAgentIntegrationInvalid: a version names an integration that is
	// not an enabled customer AI integration of the account for that provider.
	CodeAgentIntegrationInvalid = "agent_integration_invalid"
	// CodeAgentCheckoutUnavailable: a run asks for a checkout, but the
	// account has no such GitHub installation.
	CodeAgentCheckoutUnavailable = "agent_checkout_unavailable"
	// CodeAgentRunContextUnavailable: a run names an agent context the
	// account does not have (ADR-20261027090019 §3).
	CodeAgentRunContextUnavailable = "agent_run_context_unavailable"
	// CodeAgentGitHubUnavailable: a run names a GitHub delivery target, but
	// the account has no such GitHub installation.
	CodeAgentGitHubUnavailable = "agent_github_unavailable"
	// CodeAgentDeliveryTargetMissing: the version declares a delivery the
	// run gives no destination for.
	CodeAgentDeliveryTargetMissing = "agent_delivery_target_missing"
	// CodeAgentBucketNotFound: a bucket delivery names a bucket the account
	// does not have.
	CodeAgentBucketNotFound = "agent_bucket_not_found"
	// CodeAgentSecretNotLinked: an agent names a secret group value that is
	// missing, or whose group is not linked to the agent's app
	// (ADR-20261226200000 §6).
	CodeAgentSecretNotLinked = "agent_secret_not_linked"
	// CodeAgentManaged: an app's gregale.yaml manages the agent, so only a
	// deploy of that app changes it (ADR-20261223120000 §3).
	CodeAgentManaged = "agent_managed"
	// CodeAgentNotReleased: a run names no version, and no live release of
	// the agent's app includes the agent.
	CodeAgentNotReleased = "agent_not_released"
	// CodeAgentEndpointNotFound: a webhook trigger of a gregale.yaml names
	// an inbound endpoint the app does not have.
	CodeAgentEndpointNotFound = "agent_endpoint_not_found"
	// CodeIssueExplanationIntegration: an explanation needs one usable model
	// integration, and the account has none or did not say which.
	CodeIssueExplanationIntegration = "issue_explanation_integration_required"
	// CodeIssueExplanationNotFound: the issue has no such explanation.
	CodeIssueExplanationNotFound = "issue_explanation_not_found"
	// CodeAgentPromptFixUnavailable: there is no prompt to test, or the fix
	// cannot be applied (ADR-20261227160000 §3).
	CodeAgentPromptFixUnavailable = "agent_prompt_fix_unavailable"
	// CodeAgentFailureGroupNotFound: the agent has no such failure group.
	CodeAgentFailureGroupNotFound = "agent_failure_group_not_found"
	// CodeAgentFailureIntegration: as CodeIssueExplanationIntegration, for an
	// explanation of failed runs.
	CodeAgentFailureIntegration = "agent_failure_integration_required"
)

// Agent delivery destinations (ADR-20261027090010 §8).
const (
	// AgentDeliveryGitHubComment posts one comment on the run's GitHub
	// issue or pull request, and updates it on later runs of the agent.
	AgentDeliveryGitHubComment = "github_comment"
	// AgentDeliveryBucket writes the run's output files to one of the
	// account's buckets, under <prefix><run id>/.
	AgentDeliveryBucket = "bucket"
	// AgentDeliveryEmail mails a short summary of the run to the account's
	// own address, through the platform mail outbox.
	AgentDeliveryEmail = "email"
	// AgentDeliveryDefaultField is the result.json string a comment carries
	// when its version names no field.
	AgentDeliveryDefaultField = "comment"
	// AgentDeliveryDefaultEmailField is the result.json string an email
	// carries when its version names no field.
	AgentDeliveryDefaultEmailField = "summary"
	// AgentDeliveryDefaultPrefix is a bucket delivery's key prefix when its
	// version names none.
	AgentDeliveryDefaultPrefix = "agent-runs/"
)

// AgentDelivery is one delivery a version declares. Field names what in
// result.json it carries: a string for a comment or an email, an object for
// a review, a check or a pull request; empty takes AgentDeliveryFieldFor. Bucket and Prefix name a bucket delivery's bucket (an ID) and
// key prefix. Only a run that succeeded delivers.
type AgentDelivery struct {
	Type   string `json:"type"`
	Field  string `json:"field,omitempty"`
	Bucket string `json:"bucket,omitempty"`
	Prefix string `json:"prefix,omitempty"`
}

// AgentGitHubTarget is the issue or pull request a run's GitHub deliveries
// go to. InstallationID 0 takes the account's most recent GitHub
// installation, fixed when the run is admitted.
type AgentGitHubTarget struct {
	Repository     string `json:"repository"`
	Number         int64  `json:"number"`
	InstallationID int64  `json:"installation_id,omitempty"`
}

// Agent run delivery states (ADR-20261027090010 §8).
const (
	AgentDeliveryPending        = "pending"
	AgentDeliverySending        = "sending"
	AgentDeliveryReconciling    = "reconciling"
	AgentDeliveryDelivered      = "delivered"
	AgentDeliveryFailed         = "failed"
	AgentDeliveryOutcomeUnknown = "outcome_unknown"
	AgentDeliverySuperseded     = "superseded"
	AgentDeliveryCancelled      = "cancelled"
	// AgentDeliverySkipped is a team's delivery that had nothing to send or
	// nowhere to send it. No run has one.
	AgentDeliverySkipped = "skipped"
)

// AgentRunDelivery reports one delivery of a run. URL is the destination
// object, such as the comment, once delivered.
type AgentRunDelivery struct {
	Type       string           `json:"type"`
	State      string           `json:"state"`
	Attempts   int              `json:"attempts"`
	URL        string           `json:"url,omitempty"`
	Truncated  bool             `json:"truncated,omitempty"`
	Outcome    *AgentRunOutcome `json:"outcome,omitempty"`
	FinishedAt *time.Time       `json:"finished_at,omitempty"`
}

// AgentCheckout asks for a repository's tree at one commit, unpacked at
// /input/repo in the run's VM with no history and no credentials (ADR-20261027090010
// §3). The account's GitHub installation fetches it; InstallationID 0 takes
// the account's most recent installation.
type AgentCheckout struct {
	Repository     string `json:"repository"`
	Commit         string `json:"commit"`
	InstallationID int64  `json:"installation_id,omitempty"`
}

// AgentHarness is what a version runs: a Gregale preset, or a seller image
// with its command. Models maps a provider to the base-URL variable the
// harness reads.
type AgentHarness struct {
	Preset string            `json:"preset,omitempty"`
	Image  string            `json:"image,omitempty"`
	Run    []string          `json:"run,omitempty"`
	Models map[string]string `json:"models,omitempty"`
}

// AgentVersionSpec is the body of a new agent version. RAMMB 0 sizes runs
// automatically; TimeoutSec 0 takes AgentRunTimeoutDefaultSec.
// Integrations maps a model provider to the account's AI gateway integration
// the harness reaches through the relay (ADR-20261027090010 §7); a provider without
// one gets no base URL. AIBudgetMillicents caps one run's model spend; 0
// takes the plan's AgentRunAIBudgetDefaultMillicents. Deliveries are what a
// succeeded run delivers (ADR-20261027090010 §8). PauseDuringModelCalls
// false opts the version's runs out of the model-wait pause
// (ADR-20261027090012 §1), for a harness whose connections are
// heartbeat-sensitive; omitted means true, and a version always reports it.
type AgentVersionSpec struct {
	Harness               AgentHarness      `json:"harness"`
	PromptTemplate        string            `json:"prompt_template"`
	RAMMB                 int               `json:"ram_mb,omitempty"`
	TimeoutSec            int               `json:"timeout_sec,omitempty"`
	Integrations          map[string]string `json:"integrations,omitempty"`
	AIBudgetMillicents    int64             `json:"ai_budget_millicents,omitempty"`
	Deliveries            []AgentDelivery   `json:"deliveries,omitempty"`
	PauseDuringModelCalls *bool             `json:"pause_during_model_calls,omitempty"`
	// CapabilityPolicy is what a run may do over the capability gateway
	// beyond its models (ADR-20261027090016 amendment 1). A preset version
	// created without one gets the presets' reviewed default, read-only web
	// (amendment 4 rollout step 7), stored in the version; an image version
	// without one, or any version created with an empty policy ({}),
	// reaches nothing but its models.
	CapabilityPolicy *AgentCapabilityPolicy `json:"capability_policy,omitempty"`
	// RecordContent keeps what the version's runs read and wrote, redacted,
	// beside their timelines (ADR-20261222121500 amendment 1). Off by
	// default.
	RecordContent bool `json:"record_content,omitempty"`
	// KeepWorkspace keeps each finished run's files and harness session for
	// api.AgentRunWorkspaceRetentionDays, so a new run can continue it with
	// continue_from (ADR-20261223080000). Off by default.
	KeepWorkspace bool `json:"keep_workspace,omitempty"`
	// LoopLimit stops a run that made the same tool calls with the same
	// results this many times in a row: its model calls are refused from then
	// on (ADR-20261222121500 amendment 5). Omitted, a loop is only marked.
	LoopLimit int `json:"loop_limit,omitempty"`
	// Fanout has each run try the task several times and keep the best
	// result (ADR-20261224162000).
	Fanout *AgentFanout `json:"fanout,omitempty"`
	// Setup prepares the checkout of the version's runs
	// (ADR-20261231150500).
	Setup *AgentSetup `json:"setup,omitempty"`
	// Memory has the version's runs remember facts for later runs
	// (ADR-20261224201500). It needs record_content. Off by default.
	Memory *AgentMemory `json:"memory,omitempty"`
	// Scoring has a model grade a sample of the version's succeeded runs
	// (ADR-20261222121500 amendment 8). Off by default.
	Scoring *AgentScoring `json:"scoring,omitempty"`
	// Checkpoints also keeps the files and the session as they were before
	// each model call, so a new run can go back to one of them with from_step
	// (ADR-20261224211500). It needs KeepWorkspace and a preset harness with
	// its own command. Off by default.
	Checkpoints bool `json:"checkpoints,omitempty"`
	// ResultSchema is a JSON Schema (Draft 2020-12) that result.json must
	// match for a run to succeed (ADR-20261224190100). A preset's agent gets
	// one turn to fix a result that does not.
	ResultSchema json.RawMessage `json:"result_schema,omitempty"`
	// OutcomeChecks are what must be true after a run for it to succeed
	// (ADR-20261225110748). Only gregale.yaml declares them; a request that
	// sets them is refused.
	OutcomeChecks []AgentOutcomeCheck `json:"outcome_checks,omitempty"`
}

// AgentCapabilitySearchMemory is the gateway's tool over what an agent
// remembers. No policy names it: a version with memory has it.
const AgentCapabilitySearchMemory = "gregale_search_memory"

// AgentCapabilityAskUser is the gateway's tool with which a conversation's
// turn asks its user. No policy names it: only turns have it.
const AgentCapabilityAskUser = "gregale_ask_user"

// AgentMemory names the model that reads a succeeded run's recorded content
// for facts to keep. Provider is a key of the version's integrations and may
// be left out when there is one; the call runs on, and is billed to, that
// integration.
type AgentMemory struct {
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model"`
}

// The states of a remembered fact. A pending one came from a run that read
// content an outsider may have written; no run sees it until a person
// accepts it.
const (
	AgentMemoryActive  = "active"
	AgentMemoryPending = "pending"
	// AgentMemoryOwnRuns names the account's own runs where a tenant ID is
	// expected.
	AgentMemoryOwnRuns = "none"
)

// AgentRunMemory is one fact an agent remembers between runs.
type AgentRunMemory struct {
	ID       string `json:"id"`
	TenantID string `json:"tenant_id,omitempty"`
	Text     string `json:"text"`
	State    string `json:"state"`
	RunID    string `json:"run_id"`
	// Replaces is the fact this pending one takes the place of when
	// accepted.
	Replaces    string    `json:"replaces,omitempty"`
	DecidedBy   string    `json:"decided_by,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	ConfirmedAt time.Time `json:"confirmed_at"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// AgentRunMemoryList is a page of facts, newest first.
type AgentRunMemoryList struct {
	Items     []AgentRunMemory `json:"items"`
	NextAfter string           `json:"next_after,omitempty"`
}

// ChangeAgentRunMemoryRequest edits a fact, accepts a pending one with
// state "active", or both.
type ChangeAgentRunMemoryRequest struct {
	Text  string `json:"text,omitempty"`
	State string `json:"state,omitempty"`
}

// DeletedAgentRunMemories is how many facts were forgotten.
type DeletedAgentRunMemories struct {
	Deleted int64 `json:"deleted"`
}

// Capability tool modes (ADR-20261027090016 §3). A tool in approve mode
// waits for the seller's decision on each call (amendment 2).
const (
	AgentCapabilityAllow   = "allow"
	AgentCapabilityDeny    = "deny"
	AgentCapabilityApprove = "approve"
)

// AgentCapabilityWebFetch is the capability gateway's web_fetch tool
// (ADR-20261027090018 tier 1).
const AgentCapabilityWebFetch = "web_fetch"

// AgentCapabilityWebSearch is opt-in on both apid and outboundd.
const AgentCapabilityWebSearch = "web_search"

// AgentCapabilityReadResult is the capability gateway's own tool that reads
// a large result it returned only in part (ADR-20261027090016 amendment 6).
// No policy names it: a run has it with any tool whose results are kept.
const AgentCapabilityReadResult = "gregale_read_result"

// AgentCapabilityMCPPath is the capability gateway's MCP endpoint under
// GREGALE_OUTBOUND_URL, and AgentCapabilityMCPURLEnv the variable that gives
// a run its full URL when its version allows a tool.
const (
	AgentCapabilityMCPPath   = "/mcp"
	AgentCapabilityMCPURLEnv = "GREGALE_CAPABILITY_MCP_URL"
)

// What a run knows about its own limits (ADR-20261027090010 amendment 2): how
// long it may take, the Unix time it is stopped at, and what its model calls
// may cost.
const (
	// AgentRunIDEnv names the run, so the agent can mark what it writes for
	// an outcome check to find (ADR-20261225110748).
	AgentRunIDEnv       = "GREGALE_RUN_ID"
	AgentRunTimeoutEnv  = "GREGALE_RUN_TIMEOUT_SEC"
	AgentRunDeadlineEnv = "GREGALE_RUN_DEADLINE"
	AgentRunBudgetEnv   = "GREGALE_RUN_BUDGET_USD"
)

// AgentCapabilityBrowse is the capability gateway's gregale_browse tool
// (ADR-20261027090016 amendment 4): the agent tool catalog's browse, which
// apid admits as a browser sandbox task for the run.
const AgentCapabilityBrowse = "gregale_browse"

// AgentCapabilityBrowser is the capability gateway's gregale_browser tool
// (amendment 4, rollout step 5): the catalog's browser, one action per
// call on a session the run opens. It can send and submit, so the catalog
// marks it sensitive.
const AgentCapabilityBrowser = "gregale_browser"

// AgentCapabilitySandbox is the capability gateway's gregale_sandbox tool
// (amendment 4, rollout step 5): the catalog's sandbox, a second microVM
// the run opens for commands and files it wants apart from its own. The
// catalog marks it sensitive.
const AgentCapabilitySandbox = "gregale_sandbox"

// AgentCapabilityDesktop is the capability gateway's gregale_desktop tool
// (amendment 4, rollout step 5): the catalog's desktop, one mouse or
// keyboard action per call on a Linux desktop the run opens. Its result
// carries the screen as a picture. The catalog marks it sensitive.
const AgentCapabilityDesktop = "gregale_desktop"

// AgentRunToolCallsPath is apid's route that admits a run's catalog tool
// call for the capability gateway (ADR-20261027090016 amendment 4). It is
// host-to-host: the run's lease authenticates it.
const AgentRunToolCallsPath = "/v1/agent-tools/run-calls"

// AgentRunScreenshotsPath is apid's route that serves the gateway the
// screenshot an action of a run's gregale_desktop session kept, as a JPEG.
// It is host-to-host and authenticated as AgentRunToolCallsPath is.
const AgentRunScreenshotsPath = "/v1/agent-tools/run-screenshots"

// AgentCapabilityTools are the tools the capability gateway has. A policy
// names only these, so a typo is refused rather than silently matching
// nothing.
var AgentCapabilityTools = []string{AgentCapabilityWebFetch, AgentCapabilityBrowse, AgentCapabilityBrowser, AgentCapabilitySandbox,
	AgentCapabilityDesktop}

// AgentCapabilityPolicy is a version's capability policy (ADR-20261027090016
// §3, amendment 1). Sensitive names tools to treat as sensitive besides the
// catalog's, and TaintMode is what happens to a sensitive call that acts
// once the run is tainted: approve (the default) or deny (amendment 5). Data
// names the MCP servers a run may call (ADR-20261027090017 amendment 1).
type AgentCapabilityPolicy struct {
	Tools     []AgentCapabilityTool   `json:"tools,omitempty"`
	Budgets   *AgentCapabilityBudgets `json:"budgets,omitempty"`
	Sensitive []string                `json:"sensitive,omitempty"`
	TaintMode string                  `json:"taint_mode,omitempty"`
	Web       json.RawMessage         `json:"web,omitempty"`
	Data      *AgentCapabilityData    `json:"data,omitempty"`
	// CallerTools are the tools the account's own code runs
	// (ADR-20261227160000 §2).
	CallerTools []AgentCallerTool `json:"caller_tools,omitempty"`
	// Rules decide a call from its arguments, and Limits bound a tool's use
	// in one run (ADR-20261228090000).
	Rules  []AgentToolRule  `json:"rules,omitempty"`
	Limits []AgentToolLimit `json:"limits,omitempty"`
	// Private is what runs reach directly, outside the tools: the account's
	// internal apps and services behind a connector (ADR-20261230130000).
	Private *AgentPrivateAccess `json:"private,omitempty"`
	// Unattended: nobody can decide, as in a test run, so a call that a rule
	// or a limit would hold is refused. The platform sets it; a version that
	// carries it is refused.
	Unattended bool `json:"unattended,omitempty"`
	// CodeTools are the tools of an agent written in code, which run in its
	// own microVM (ADR-20261226200000 §5). The build says what they are; a
	// version sent to the API that carries them is refused.
	CodeTools []AgentCodeTool `json:"code_tools,omitempty"`
}

// AgentCapabilityTool sets one tool's mode.
type AgentCapabilityTool struct {
	Name string `json:"name"`
	Mode string `json:"mode"`
	// Approver is who may decide a call that waits: only the seller, or also
	// the platform tenant the run is for (ADR-20261222164500 §8). Empty is
	// the seller.
	Approver string `json:"approver,omitempty"`
}

// Who decides a tool's approvals.
const (
	AgentApproverSeller   = "seller"
	AgentApproverCustomer = "customer"
)

// Approver is who may decide a waiting call of the tool.
func (p *AgentCapabilityPolicy) Approver(tool string) string {
	if p != nil {
		for _, t := range p.Tools {
			if t.Name == tool && t.Approver == AgentApproverCustomer {
				return AgentApproverCustomer
			}
		}
	}
	return AgentApproverSeller
}

// AgentCapabilityBudgets are a run's capability budgets. ToolCalls 0 takes
// the plan's AgentToolCallsPerRunMax.
type AgentCapabilityBudgets struct {
	ToolCalls int `json:"tool_calls,omitempty"`
}

// Mode is the tool's mode under the policy: allow, approve or deny. A tool
// the policy does not name is denied.
func (p *AgentCapabilityPolicy) Mode(tool string) string {
	if p == nil {
		return AgentCapabilityDeny
	}
	for _, t := range p.Tools {
		if t.Name == tool {
			return t.Mode
		}
	}
	if _, t, ok := p.ConnectionTool(tool); ok {
		return t.EffectiveMode()
	}
	if t, ok := p.CallerTool(tool); ok {
		return t.EffectiveMode()
	}
	if t, ok := p.CodeTool(tool); ok {
		return t.EffectiveMode()
	}
	return AgentCapabilityDeny
}

// Allows reports whether the policy allows the tool without approval.
func (p *AgentCapabilityPolicy) Allows(tool string) bool { return p.Mode(tool) == AgentCapabilityAllow }

// Lists reports whether a run may call the tool at all: allowed, or
// allowed once the seller approves the call.
func (p *AgentCapabilityPolicy) Lists(tool string) bool {
	m := p.Mode(tool)
	return m == AgentCapabilityAllow || m == AgentCapabilityApprove
}

// AgentRunToolCallRequest asks apid to admit one tool call of an agent run
// (ADR-20261027090016 amendment 4). It is host-to-host: the capability
// gateway sends it after it has verified the run, applied the version's
// policy and counted the call.
type AgentRunToolCallRequest struct {
	Run AgentRunToolCaller `json:"run"`
	// Tool is a catalog tool of class call (pkg/agenttools).
	Tool string `json:"tool"`
	// CallID is the gateway's ID of the call, unique in the run: a retry
	// with the same ID finds what the first attempt admitted.
	CallID    string          `json:"call_id"`
	Arguments json.RawMessage `json:"arguments"`
	// ApprovalID is the seller's approval the gateway held the call for,
	// when the version sets the tool to approve. apid admits such a call
	// only with an approved approval of this run, tool and arguments.
	ApprovalID string `json:"approval_id,omitempty"`
}

// AgentRunToolCaller is the run a gateway call belongs to, as the gateway
// verified it. LeaseToken is agentd's lease on the run: internal capability
// material that never reaches a guest and is never logged.
type AgentRunToolCaller struct {
	AccountID    string `json:"account_id"`
	RunID        string `json:"run_id"`
	LeaseToken   string `json:"lease_token"`
	TenantID     string `json:"platform_tenant_id,omitempty"`
	AgentID      string `json:"agent_id"`
	AgentVersion int    `json:"agent_version"`
}

// AgentRunScreenshotRequest asks apid for the screenshot action Seq of
// SandboxID kept, on behalf of Run, which must have opened the session with
// gregale_desktop. Fit is WIDTHxHEIGHT, the box to scale it into, and Crop
// X,Y,WIDTH,HEIGHT, a region of it in its own pixels; both may be empty.
type AgentRunScreenshotRequest struct {
	Run       AgentRunToolCaller `json:"run"`
	SandboxID string             `json:"sandbox_id"`
	Seq       int                `json:"seq"`
	Fit       string             `json:"fit,omitempty"`
	Crop      string             `json:"crop,omitempty"`
}

// AgentRunToolCall is what a run's tool call admitted: the sandbox session
// whose end is the call's result, or, when ActionSeq is set, the session and
// its action whose end is. Existing is set when a retried call found what
// its first attempt admitted. Result, when set, is the call's whole answer:
// apid answered at once and there is nothing to wait for.
type AgentRunToolCall struct {
	SandboxID string `json:"sandbox_id"`
	Existing  bool   `json:"existing"`
	ActionSeq int    `json:"action_seq,omitempty"`
	Result    string `json:"result,omitempty"`
	// Crop goes with Result: the answer shows this region, X,Y,WIDTH,HEIGHT,
	// of the screenshot action ActionSeq kept (gregale_desktop's zoom).
	Crop string `json:"crop,omitempty"`
}

// Agent run approval states and decisions (ADR-20261027090016 amendment 2).
const (
	AgentRunApprovalPending  = "pending"
	AgentRunApprovalApproved = "approved"
	AgentRunApprovalDenied   = "denied"
	AgentRunApprovalExpired  = "expired"
	AgentRunApprovalClosed   = "closed"

	AgentRunApprovalDecisionApprove = "approve"
	AgentRunApprovalDecisionDeny    = "deny"

	// Why a call waits (amendment 5): its tool is in approve mode, or the
	// run is tainted and the call acts.
	AgentRunApprovalReasonPolicy = "policy"
	AgentRunApprovalReasonTaint  = "taint"
	// A rule on the call's arguments, or the tool's limit for one run
	// (ADR-20261228090000).
	AgentRunApprovalReasonRule  = "rule"
	AgentRunApprovalReasonLimit = "limit"
)

// What taints a run before any tool does (amendment 5): input the seller
// marked untrusted, or a GitHub issue or pull request, which others write.
const (
	AgentRunTaintInput  = "input"
	AgentRunTaintGitHub = "github"
)

// AgentRunApproval is one call of a run waiting for, or holding, the
// seller's decision. ArgumentsSummary is untrusted agent text.
type AgentRunApproval struct {
	ID               string `json:"id"`
	RunID            string `json:"run_id"`
	Tool             string `json:"tool"`
	ArgumentsSHA256  string `json:"arguments_sha256"`
	ArgumentsSummary string `json:"arguments_summary"`
	// ArgumentsIncomplete says the summary is not all of what the call sends.
	ArgumentsIncomplete bool `json:"arguments_incomplete,omitempty"`
	// Reason is why the call waits: policy, taint, rule or limit. Detail is
	// what the rule or the limit says.
	Reason    string     `json:"reason,omitempty"`
	Detail    string     `json:"detail,omitempty"`
	State     string     `json:"state"`
	Note      string     `json:"note,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	DecidedAt *time.Time `json:"decided_at,omitempty"`
}

// AgentRunApprovalList is a run's approvals, oldest first.
type AgentRunApprovalList struct {
	Items []AgentRunApproval `json:"items"`
}

// DecideAgentRunApprovalRequest is the body of
// POST /v1/agent-runs/{id}/approvals/{approval_id}.
type DecideAgentRunApprovalRequest struct {
	Decision string `json:"decision"`
	Note     string `json:"note,omitempty"`
}

// AgentRunApprovalRequestedWebhookPayload is agent_run.approval_requested.
type AgentRunApprovalRequestedWebhookPayload struct {
	ApprovalID string `json:"approval_id"`
	RunID      string `json:"run_id"`
	// ConversationID is set when the run is a conversation's turn.
	ConversationID   string `json:"conversation_id,omitempty"`
	AgentID          string `json:"agent_id"`
	Tenant           string `json:"tenant,omitempty"`
	Tool             string `json:"tool"`
	ArgumentsSHA256  string `json:"arguments_sha256"`
	ArgumentsSummary string `json:"arguments_summary"`
	// ArgumentsIncomplete says the summary is not all of what the call sends.
	ArgumentsIncomplete bool   `json:"arguments_incomplete,omitempty"`
	Reason              string `json:"reason,omitempty"`
	Detail              string `json:"detail,omitempty"`
	// Approver is customer when the run's tenant may decide the call too.
	Approver  string    `json:"approver,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}

// AgentRunArgumentsIncomplete reports whether an approval's summary differs
// from the arguments its digest names: it was cut at
// AgentRunApprovalSummaryMaxBytes, or it held bytes that cannot be shown. The
// approver must know, because the call sends all of them.
func AgentRunArgumentsIncomplete(summary, argumentsSHA256 string) bool {
	sum := sha256.Sum256([]byte(summary))
	return hex.EncodeToString(sum[:]) != argumentsSHA256
}

// ToolCallBudget is the run's tool-call budget on plan: the policy's, capped
// at the plan's maximum, or the maximum when the policy names none.
func (p *AgentCapabilityPolicy) ToolCallBudget(plan Plan) int {
	ceiling := AgentToolCallsPerRunMax[plan.PlanIndex()]
	if p == nil || p.Budgets == nil || p.Budgets.ToolCalls <= 0 {
		return ceiling
	}
	return min(p.Budgets.ToolCalls, ceiling)
}

// CreateAgentRequest is the body of POST /v1/agents: the agent and its
// first version.
type CreateAgentRequest struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	AgentVersionSpec
}

// AgentVersion is one immutable agent version.
type AgentVersion struct {
	Version int `json:"version"`
	AgentVersionSpec
	CreatedAt time.Time `json:"created_at"`
}

// Agent is an agent definition with its latest version.
type Agent struct {
	ID            string        `json:"id"`
	Name          string        `json:"name"`
	Description   string        `json:"description,omitempty"`
	LatestVersion int           `json:"latest_version"`
	Version       *AgentVersion `json:"version,omitempty"`
	CreatedAt     time.Time     `json:"created_at"`
	UpdatedAt     time.Time     `json:"updated_at"`
	// AppID is the app whose gregale.yaml manages the agent
	// (ADR-20261223120000 §3).
	AppID string `json:"app_id,omitempty"`
}

// IssueExplainerAgentPrefix names the agents the platform makes to explain
// issues.
const IssueExplainerAgentPrefix = "gregale-issue-explainer-"

// IssueFixerAgentPrefix names those that draft fixes for issues.
const IssueFixerAgentPrefix = "gregale-issue-fixer-"

// FailureExplainerAgentPrefix names those that explain failed agent runs.
const FailureExplainerAgentPrefix = "gregale-failure-explainer-"

// PlatformAgent reports whether the platform made the agent, not the
// customer.
func PlatformAgent(name string) bool {
	return strings.HasPrefix(name, IssueExplainerAgentPrefix) || strings.HasPrefix(name, IssueFixerAgentPrefix) || strings.HasPrefix(name, FailureExplainerAgentPrefix)
}

// AgentList is a page of agents by name; NextAfter continues it.
type AgentList struct {
	Items     []Agent `json:"items"`
	NextAfter string  `json:"next_after,omitempty"`
}

// CreateAgentRunRequest is the body of POST /v1/agents/{agent}/runs.
// Version 0 runs the latest version. Tenant is a platform tenant ID. GitHub
// is where the version's github_comment deliveries go.
type CreateAgentRunRequest struct {
	Tenant    string          `json:"tenant,omitempty"`
	Version   int             `json:"version,omitempty"`
	Prompt    *string         `json:"prompt,omitempty"`
	Inputs    json.RawMessage `json:"inputs,omitempty"`
	DedupeKey string          `json:"dedupe_key,omitempty"`
	Checkout  *AgentCheckout  `json:"checkout,omitempty"`
	// Context names an agent context, "name" or "name@version", whose
	// source and dependencies the run finds in its working directory
	// (ADR-20261027090019 §3). Without a version the run gets the newest
	// ready one. A run takes a context or a checkout, not both.
	Context string             `json:"context,omitempty"`
	GitHub  *AgentGitHubTarget `json:"github,omitempty"`
	// InputUntrusted marks the prompt and inputs as text an outsider may
	// have written: the run starts tainted (ADR-20261027090016 amendment 5).
	InputUntrusted bool `json:"input_untrusted,omitempty"`
	// ContinueFrom is a finished run of the same agent to continue: the new
	// run starts from its workspace and needs a prompt
	// (ADR-20261223080000). Version, tenant, checkout and github come from
	// that run and must be omitted; so do its inputs unless given.
	ContinueFrom string `json:"continue_from,omitempty"`
	// Fanout replaces the version's fan-out for this run; count 1 runs once.
	Fanout *AgentFanout `json:"fanout,omitempty"`
	// FromStep goes back to a step of that run instead of its end: the new
	// run starts from the files and the conversation as they were just before
	// that model call was answered (ADR-20261224211500).
	FromStep *int `json:"from_step,omitempty"`
	// AIBudgetMillicents caps this run's model spend in place of its
	// version's cap, for example to continue a run that reached it.
	AIBudgetMillicents int64 `json:"ai_budget_millicents,omitempty"`
}

// AgentRunWorkspace says whether a finished run can be continued. Status is
// kept, not_kept with a Reason, or expired.
type AgentRunWorkspace struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	Bytes  int64  `json:"bytes,omitempty"`
	// Session: the harness's conversation was kept too, so a follow-up run
	// resumes it. Otherwise a follow-up starts a new one on the same files.
	Session   bool       `json:"session,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// AgentRunCheckpoints are the steps a run can be taken back to with
// from_step (ADR-20261224211500). A step is a model call, numbered from 1; 0
// is the run's start. Stopped says why a run took no more before it ended:
// max_steps, too_large, timeout or failed.
type AgentRunCheckpoints struct {
	Steps     []int      `json:"steps"`
	Stopped   string     `json:"stopped,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// Statuses of an AgentRunWorkspace.
const (
	AgentRunWorkspaceKept    = "kept"
	AgentRunWorkspaceNotKept = "not_kept"
	AgentRunWorkspaceExpired = "expired"
)

// AgentRunFinishedWebhookPayload is the agent_run.finished delivery body:
// the run, its outcome and, for a run that succeeded, its outputs. A result
// over AgentRunWebhookResultMaxBytes is left out and ResultOmitted set; the
// outputs endpoint returns it whole.
type AgentRunFinishedWebhookPayload struct {
	RunID         string             `json:"run_id"`
	Agent         string             `json:"agent"`
	AgentID       string             `json:"agent_id"`
	AgentVersion  int                `json:"agent_version"`
	Tenant        string             `json:"tenant,omitempty"`
	Trigger       string             `json:"trigger"`
	State         string             `json:"state"`
	Outcome       *AgentRunOutcome   `json:"outcome,omitempty"`
	ExitCode      *int               `json:"exit_code,omitempty"`
	Result        json.RawMessage    `json:"result,omitempty"`
	ResultOmitted bool               `json:"result_omitted,omitempty"`
	NoResult      bool               `json:"no_result,omitempty"`
	Files         []AgentOutputFile  `json:"files,omitempty"`
	LogTruncated  bool               `json:"log_truncated,omitempty"`
	Deliveries    []AgentRunDelivery `json:"deliveries,omitempty"`
	// OutcomeChecks are the run's outcome checks. An advisory one may still
	// be pending.
	OutcomeChecks []AgentRunOutcomeCheck `json:"outcome_checks,omitempty"`
	FinishedAt    time.Time              `json:"finished_at"`
}

// AgentOutputFile is one output file's manifest entry.
type AgentOutputFile struct {
	Name   string `json:"name"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
}

// AgentRunOutputs is a finished run's stored outputs.
type AgentRunOutputs struct {
	// Partial marks what a run that did not succeed left behind: it may be
	// incomplete, and it is never delivered.
	Partial      bool               `json:"partial,omitempty"`
	Result       json.RawMessage    `json:"result,omitempty"`
	Files        []AgentOutputFile  `json:"files"`
	LogTail      string             `json:"log_tail"`
	LogTruncated bool               `json:"log_truncated"`
	Deliveries   []AgentRunDelivery `json:"deliveries,omitempty"`
}

// AgentRunOutcome explains how a finished run ended.
type AgentRunOutcome struct {
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

// AgentRunCaller is the W3C trace context a run was started with.
type AgentRunCaller struct {
	TraceID string `json:"trace_id"`
	SpanID  string `json:"span_id"`
}

// AgentRun is one agent run.
type AgentRun struct {
	ID                string             `json:"id"`
	Agent             string             `json:"agent"`
	AgentID           string             `json:"agent_id"`
	AgentVersion      int                `json:"agent_version"`
	Tenant            string             `json:"tenant,omitempty"`
	Trigger           string             `json:"trigger"`
	DedupeKey         string             `json:"dedupe_key,omitempty"`
	Checkout          *AgentCheckout     `json:"checkout,omitempty"`
	Context           string             `json:"context,omitempty"`
	GitHub            *AgentGitHubTarget `json:"github,omitempty"`
	State             string             `json:"state"`
	RAMMB             int                `json:"ram_mb,omitempty"`
	TimeoutSec        int                `json:"timeout_sec"`
	Attempt           int                `json:"attempt"`
	CancelRequestedAt *time.Time         `json:"cancel_requested_at,omitempty"`
	Outcome           *AgentRunOutcome   `json:"outcome,omitempty"`
	// NoResult: the run succeeded but wrote no result.json and no output
	// file. A conversation turn never sets it: its answer is its reply.
	NoResult   bool       `json:"no_result,omitempty"`
	QueuedAt   time.Time  `json:"queued_at"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	RunningAt  *time.Time `json:"running_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	// Caller is the trace context of the request that started the run.
	Caller *AgentRunCaller `json:"caller,omitempty"`
	// ContinuedFrom is the run this one continues, and Workspace what this
	// one left for the next, when its version keeps workspaces.
	ContinuedFrom string             `json:"continued_from,omitempty"`
	Workspace     *AgentRunWorkspace `json:"workspace,omitempty"`
	// ContinuedFromStep is the step of ContinuedFrom this run went back to.
	// ToolCallsAfterStep counts the tool calls that run finished after the
	// step, which going back did not undo; it is absent when its timeline
	// cannot tell.
	ContinuedFromStep  *int   `json:"continued_from_step,omitempty"`
	ToolCallsAfterStep *int64 `json:"tool_calls_after_step,omitempty"`
	// Checkpoints are the steps this run can be taken back to; only reading
	// one run sets them.
	Checkpoints *AgentRunCheckpoints `json:"checkpoints,omitempty"`
	// Usage is what the run has used so far; only reading one run sets it.
	Usage *AgentRunUsage `json:"usage,omitempty"`
	// OutcomeCheckStatus sums up the run's required outcome checks: passed,
	// failed, unavailable, pending, skipped or cancelled. A run without any
	// has none, so its success says only that the agent finished.
	OutcomeCheckStatus string `json:"outcome_check_status,omitempty"`
	// OutcomeChecks are the run's checks; only reading one run sets them.
	OutcomeChecks []AgentRunOutcomeCheck `json:"outcome_checks,omitempty"`
	// Fanout is set on a run that fans out, and FanoutMember on the runs it
	// started; only reading one run sets them. A run that fans out has no VM:
	// its usage is its members' and its outputs are the winner's.
	Fanout       *AgentRunFanout       `json:"fanout,omitempty"`
	FanoutMember *AgentRunFanoutMember `json:"fanout_member,omitempty"`
	// InputUntrusted: the run started with text an outsider may have written,
	// or on a pull request or issue, so it was tainted before its first call;
	// only reading one run sets it.
	InputUntrusted bool `json:"input_untrusted,omitempty"`
	// Setup is the run's setup, when its agent has one; only reading one run
	// sets it. A queued run whose setup is preparing waits for it.
	Setup *AgentRunSetup `json:"setup,omitempty"`
}

// AgentRunUsage is what a run has used so far (ADR-20261222121500).
type AgentRunUsage struct {
	ModelSpendMillicents int64 `json:"model_spend_millicents"`
	// ModelBudgetMillicents is the run's model spend cap, once it is running.
	ModelBudgetMillicents int64 `json:"model_budget_millicents,omitempty"`
	ModelCalls            int64 `json:"model_calls"`
	ToolCalls             int   `json:"tool_calls"`
	RefusedToolCalls      int   `json:"refused_tool_calls"`
	BootMS                *int  `json:"boot_ms,omitempty"`
	// PeakMemoryMB is set once the run's VM has stopped.
	PeakMemoryMB *int64 `json:"peak_memory_mb,omitempty"`
}

// Types of a run's timeline events (ADR-20261222121500). The database's
// CHECK on agent_run_events.type lists the same ones.
const (
	AgentRunEventState             = "state"
	AgentRunEventBoot              = "boot"
	AgentRunEventCancelRequested   = "cancel_requested"
	AgentRunEventOutput            = "output"
	AgentRunEventToolStarted       = "tool_started"
	AgentRunEventToolFinished      = "tool_finished"
	AgentRunEventToolRefused       = "tool_refused"
	AgentRunEventApprovalRequested = "approval_requested"
	AgentRunEventApprovalClosed    = "approval_closed"
	AgentRunEventTainted           = "tainted"
	AgentRunEventModelCall         = "model_call"
	AgentRunEventLoopDetected      = "loop_detected"
	AgentRunEventSetupStarted      = "setup_started"
	AgentRunEventSetupFinished     = "setup_finished"
)

// AgentRunEvent is one entry of a run's timeline. Data is metadata: it never
// holds a prompt, a tool's arguments or result, or output text. HasContent:
// the version records content, and AgentRunEventContent holds this event's.
type AgentRunEvent struct {
	Seq  int64           `json:"seq"`
	Type string          `json:"type"`
	At   time.Time       `json:"at"`
	Data json.RawMessage `json:"data"`

	HasContent bool `json:"has_content,omitempty"`
}

// Whether a failure group still happens.
const (
	AgentFailureOpen     = "open"
	AgentFailureResolved = "resolved"
)

// AgentRunFailures are an agent's failed runs of the last Days, grouped by
// how they failed (ADR-20261224201600). GroupedRuns is below FailedRuns when
// there are more failures or groups than one view holds.
type AgentRunFailures struct {
	Agent        string                 `json:"agent"`
	Days         int                    `json:"days"`
	FinishedRuns int64                  `json:"finished_runs"`
	FailedRuns   int64                  `json:"failed_runs"`
	GroupedRuns  int64                  `json:"grouped_runs"`
	Groups       []AgentRunFailureGroup `json:"groups"`
}

// AgentRunFailureGroup is runs that ended the same way, after the same tool
// call went wrong if any did. Message is the newest run's, and RunIDs are
// the newest runs. Resolved means enough runs of newer versions finished
// since without this failure.
type AgentRunFailureGroup struct {
	ID           string    `json:"id"`
	Status       string    `json:"status"`
	State        string    `json:"state"`
	OutcomeCode  string    `json:"outcome_code,omitempty"`
	Message      string    `json:"message,omitempty"`
	ExitCode     *int      `json:"exit_code,omitempty"`
	Tool         string    `json:"tool,omitempty"`
	ToolStatus   string    `json:"tool_status,omitempty"`
	Runs         int64     `json:"runs"`
	Tenants      int64     `json:"tenants"`
	FirstSeenAt  time.Time `json:"first_seen_at"`
	LastSeenAt   time.Time `json:"last_seen_at"`
	FirstVersion int       `json:"first_version"`
	LastVersion  int       `json:"last_version"`
	RunIDs       []string  `json:"run_ids"`
}

// AgentRunEventContent is what one event of a run read and wrote, redacted:
// a tool's arguments (Input, on tool_started) or result (Output, on
// tool_finished), a model call's new messages and answer, or the text the
// harness printed (Output, on output). A nil side was not recorded.
type AgentRunEventContent struct {
	Seq             int64     `json:"seq"`
	Type            string    `json:"type"`
	Input           *string   `json:"input,omitempty"`
	InputTruncated  bool      `json:"input_truncated,omitempty"`
	Output          *string   `json:"output,omitempty"`
	OutputTruncated bool      `json:"output_truncated,omitempty"`
	ExpiresAt       time.Time `json:"expires_at"`
}

// AgentRunEventList is a page of a run's timeline, oldest first. NextAfter
// is the cursor of the next page. Finished: the run has ended and this page
// reaches the end of its timeline. Dropped counts events left out because
// the timeline was full, and ContentDropped events kept without their
// content because a content limit was reached.
type AgentRunEventList struct {
	Items     []AgentRunEvent `json:"items"`
	NextAfter int64           `json:"next_after"`
	Dropped   int64           `json:"dropped"`

	ContentDropped int64 `json:"content_dropped,omitempty"`
	Finished       bool  `json:"finished"`
}

// ErrAgentRunEventStreams refuses following one more run live.
func ErrAgentRunEventStreams(plan Plan, max int) *Problem {
	return NewProblem(http.StatusTooManyRequests, CodeAgentLimit, "Too many followed runs",
		fmt.Sprintf("The %s plan follows %d agent runs live at once (AgentRunEventStreamsPerAccount). Close one, or read the events as pages.", plan, max)).
		WithLimit(int64(max), int64(max+1)).
		WithDocs(docsBase + "/plans")
}

// AgentRunList is a page of runs, newest first; NextBefore continues it.
type AgentRunList struct {
	Items      []AgentRun `json:"items"`
	NextBefore string     `json:"next_before,omitempty"`
}

// ErrAgentLimit is the problem for an agent write that a plan limit refuses.
// limit names the pkg/api/limits.go entry.
func ErrAgentLimit(plan Plan, limit string, max, observed int) *Problem {
	status := http.StatusForbidden
	if limit == "AgentRunsPerDay" || limit == "AgentRunQueuedPerAccount" || limit == "SandboxDesktopRunsActiveMax" || limit == "SandboxBrowserRunsActiveMax" || limit == "IssueExplanationsPerDay" ||
		limit == "IssueFixesPerDay" || limit == "AgentPromptFixesPerDay" ||
		limit == "AgentInsightExplanationsPerDay" {
		status = http.StatusTooManyRequests
	}
	title := "Agent limit reached"
	switch {
	case strings.HasPrefix(limit, "Sandbox"):
		title = "Sandbox limit reached"
	case agentLimitShared[limit]:
		// These bound sandbox sessions as much as agent runs, and a sandbox
		// create that met one read "Agent limit reached".
		title = "Plan limit reached"
	}
	return NewProblem(status, CodeAgentLimit, title, agentLimitDetail(plan, limit, max, observed)).
		WithLimit(int64(max), int64(observed)).
		WithDocs(docsBase + "/plans")
}

// agentLimitShared are the Agent-named limits that sandbox sessions and
// agent runs share, or that only a sandbox's own image meets.
var agentLimitShared = map[string]bool{
	"AgentRunQueuedPerAccount": true, "AgentRunConcurrentPerAccount": true, "AgentRunMemoryMBPerAccount": true,
	"AgentRunRAMMBMax": true, "AgentImageLayerMaxMB": true, "AgentImagesPerAccount": true,
}

// agentLimitBytes are the limits counted in bytes, which a customer reads in
// MiB: the limit rounded down, what the request needs rounded up.
var agentLimitBytes = map[string]bool{"SandboxSnapshotBytesPerAccount": true}

// agentLimitWords says a limit in a customer's words: what the plan allows
// (with the limit's value), the feature when the plan has none of it, and,
// for a limit counted against what the account already holds, what is held
// now. A limit without an entry is named by its limits.go entry alone.
var agentLimitWords = map[string]struct{ allows, feature, held string }{
	"AgentRunQueuedPerAccount":       {allows: "%d sandboxes and agent runs waiting to start", held: "%d are waiting now; try again when one starts"},
	"AgentRunConcurrentPerAccount":   {allows: "%d sandboxes and agent runs at once", feature: "sandboxes or agent runs"},
	"AgentRunsPerDay":                {allows: "%d agent runs a day", feature: "agent runs", held: "%d ran today"},
	"AgentRunRAMMBMax":               {allows: "%d MB of memory for a sandbox or agent run"},
	"AgentRunTimeoutMaxSec":          {allows: "an agent run of %d seconds"},
	"AgentPromptFixesPerDay":         {allows: "%d tested prompt fixes a day", feature: "prompt fixes", held: "%d were tested today"},
	"AgentsPerAccount":               {allows: "%d agents", feature: "agents"},
	"SandboxMaxLifetimeSec":          {allows: "a sandbox lifetime of %d seconds", feature: "sandboxes"},
	"SandboxPersistentMax":           {allows: "%d persistent sandboxes", feature: "persistent sandboxes"},
	"SandboxForkMax":                 {allows: "%d forks in one request", feature: "forks"},
	"SandboxBatchCreateMax":          {allows: "%d sandboxes in one request", feature: "batch creates"},
	"SandboxExposedPortsMax":         {allows: "%d exposed ports on a sandbox", feature: "exposed ports"},
	"SandboxTCPPublicPortsMax":       {allows: "%d public TCP ports", feature: "public TCP ports"},
	"SandboxExecTimeoutMaxSec":       {allows: "a command timeout of %d seconds"},
	"SandboxTemplatesMax":            {allows: "%d sandbox templates", feature: "sandbox templates"},
	"SandboxCheckpointsMax":          {allows: "%d checkpoints", feature: "checkpoints"},
	"SandboxToolsMax":                {allows: "%d sandbox tools", feature: "sandbox tools"},
	"SandboxNamedVolumesMax":         {allows: "%d volumes", feature: "volumes"},
	"SandboxNamedVolumeMaxGB":        {allows: "a volume of %d GB", feature: "volumes"},
	"SandboxVolumeMaxGB":             {allows: "a workspace volume of %d GB", feature: "persistent sandboxes"},
	"SandboxEgressProxiesMax":        {allows: "%d egress proxies", feature: "egress proxies"},
	"SandboxBrowserProfilesMax":      {allows: "%d browser profiles", feature: "browser profiles"},
	"SandboxDesktopEnabled":          {feature: "desktop sandboxes"},
	"SandboxDockerEnabled":           {feature: "Docker in a sandbox"},
	"SandboxWebDistinctDomains":      {allows: "%d web domains for a sandbox", feature: "the web network mode"},
	"SandboxBrowserActionsMax":       {allows: "%d browser actions in a sandbox", feature: "the sandbox browser"},
	"SandboxSnapshotBytesPerAccount": {allows: "%d MiB of saved sandbox snapshots", feature: "sandbox snapshots"},
	"AgentImageLayerMaxMB":           {allows: "an image layer of %d MB", feature: "your own images"},
	"SandboxIdentity":                {feature: "sandbox identities"},
	"SandboxBrokeredCredentials":     {feature: "brokered credentials"},
	"SandboxStaticEgressShared":      {feature: "a shared static egress address"},
	"SandboxStaticEgressDedicated":   {feature: "a dedicated static egress address"},
}

func agentLimitDetail(plan Plan, limit string, max, observed int) string {
	w, known := agentLimitWords[limit]
	if known && agentLimitBytes[limit] {
		const mib = 1 << 20
		max, observed = max/mib, (observed+mib-1)/mib
	}
	switch {
	case known && max == 0 && w.feature != "":
		return fmt.Sprintf("The %s plan does not include %s (limit %s).", plan, w.feature, limit)
	case known && w.allows != "" && w.held != "":
		return fmt.Sprintf("The %s plan allows "+w.allows+", and "+w.held+" (limit %s).", plan, max, observed, limit)
	case known && w.allows != "":
		return fmt.Sprintf("The %s plan allows "+w.allows+"; this request needs %d (limit %s).", plan, max, observed, limit)
	}
	return fmt.Sprintf("The %s plan allows %s of %d; this request needs %d.", plan, limit, max, observed)
}

// ErrAgentSandboxCap refuses a session past an agent connection's own cap,
// or its keyless CI run's (ADR-20261213183141 §1, §2): a 429 that clears as
// its sessions end.
func ErrAgentSandboxCap(limit string, max, observed int) *Problem {
	who := "This agent connection"
	if limit == "KeylessRunSandboxes" {
		who = "This keyless CI run"
	}
	return NewProblem(http.StatusTooManyRequests, CodeAgentLimit, "Agent sandbox limit reached",
		fmt.Sprintf("%s may hold %d open sandboxes (%s); this request needs %d. Close one first, or a person raises the cap with gregale mcp connection limits.", who, max, limit, observed)).
		WithLimit(int64(max), int64(observed)).
		WithDocs(AgentGuardrailsDocsURL)
}

// ErrSandboxCreateRate refuses new sandbox sessions past the account's pace
// (SandboxCreatesPerMinute): a 429 that clears by itself.
func ErrSandboxCreateRate(plan Plan, perMinute int, retryAfter time.Duration) *Problem {
	secs := int64((retryAfter + time.Second - 1) / time.Second)
	if secs < 1 {
		secs = 1
	}
	return NewProblem(http.StatusTooManyRequests, CodeAgentLimit, "Sandbox limit reached",
		fmt.Sprintf("The %s plan starts %d new sandbox sessions a minute; retry after %d s (limit SandboxCreatesPerMinute). Open sessions are not affected.", plan, perMinute, secs)).
		WithLimit(int64(perMinute), int64(perMinute)+1).
		WithHeader("Retry-After", strconv.FormatInt(secs, 10)).
		WithDocs(docsBase + "/plans")
}

// ErrAgentWriteRateLimited refuses an agent connection's write beyond its
// per-minute rate (ADR-20261213183141 §3).
func ErrAgentWriteRateLimited(perMinute int, retryAfter time.Duration) *Problem {
	secs := int64((retryAfter + time.Second - 1) / time.Second)
	if secs < 1 {
		secs = 1
	}
	return NewProblem(http.StatusTooManyRequests, CodeAgentWriteRateLimited, "Agent write rate reached",
		fmt.Sprintf("This agent connection may make %d writes a minute; retry after %d s. Reads are not limited. A person can raise the rate with gregale mcp connection limits.", perMinute, secs)).
		WithLimit(int64(perMinute), int64(perMinute)+1).
		WithHeader("Retry-After", strconv.FormatInt(secs, 10)).
		WithDocs(AgentGuardrailsDocsURL)
}

// ErrAgentPaused refuses a write while the connection's failure breaker
// holds it paused (ADR-20261213183141 §4).
func ErrAgentPaused(failures int, until, now time.Time) *Problem {
	secs := int64(until.Sub(now).Round(time.Second) / time.Second)
	if secs < 1 {
		secs = 1
	}
	return NewProblem(http.StatusTooManyRequests, CodeAgentPaused, "Agent connection paused",
		fmt.Sprintf("%d writes in a row failed, so this agent connection's writes are paused until %s. Reads still work: look at what failed (gregale mcp connection activity). A person can resume it with gregale mcp connection limits --resume.", failures, until.UTC().Format(time.RFC3339))).
		WithLimit(int64(AgentFailureBreakerThreshold), int64(failures)).
		WithHeader("Retry-After", strconv.FormatInt(secs, 10)).
		WithDocs(AgentGuardrailsDocsURL)
}

// AgentGuardrailsDocsURL explains an agent connection's runaway guardrails.
const AgentGuardrailsDocsURL = docsBase + "/agent-guardrails"

// ErrAgentCallbackRateLimited refuses a callback beyond the thread's limit.
func ErrAgentCallbackRateLimited(limit, observed int) *Problem {
	return NewProblem(http.StatusTooManyRequests, CodeAgentCallbackRateLimited, "Callback rate limit reached",
		fmt.Sprintf("The thread got %d callbacks this minute; AgentCallbacksPerMinutePerThread allows %d. Retry after the minute.", observed, limit)).
		WithLimit(int64(limit), int64(observed)).
		WithDocs(docsBase + "/plans")
}

// AgentInboxChannel is the realtime channel of a stateless agent app's inbox
// (ADR-20261030125501 §2). Its consumer group orders messages by thread_id.
const AgentInboxChannel = "agent-inbox"

// AgentSchedulePrefix names recurring inbox events from gregale_create_schedule.
const AgentSchedulePrefix = "agent-sched-"

// Agent callback message kinds (ADR-20261030125501 §3).
const (
	AgentCallbackKindToolResult = "tool_result"
	AgentCallbackKindEvent      = "event"
)

// CreateAgentCallbackRequest asks for a callback URL that posts into one
// thread of an endpoint's agent inbox. Kinds defaults to tool_result and
// TTLSeconds to AgentCallbackTokenTTLSec.
type CreateAgentCallbackRequest struct {
	EndpointID string   `json:"endpoint_id"`
	ThreadID   string   `json:"thread_id"`
	Kinds      []string `json:"kinds,omitempty"`
	TTLSeconds int      `json:"ttl_seconds,omitempty"`
}

// AgentCallbackResponse is an issued callback URL. The URL is the only
// credential a tool needs.
type AgentCallbackResponse struct {
	URL       string    `json:"url"`
	ThreadID  string    `json:"thread_id"`
	Kinds     []string  `json:"kinds"`
	ExpiresAt time.Time `json:"expires_at"`
}

// AgentCallbackPost is what a tool posts to a callback URL: one message for
// the thread. MessageID makes a retried post land once.
type AgentCallbackPost struct {
	MessageID string          `json:"message_id"`
	Kind      string          `json:"kind"`
	Data      json.RawMessage `json:"data"`
}

// RevokeAgentCallbacksRequest closes one thread of an endpoint's agent
// inbox to every callback URL issued for it until now.
type RevokeAgentCallbacksRequest struct {
	EndpointID string `json:"endpoint_id"`
	ThreadID   string `json:"thread_id"`
}

// AgentCallbackRevocation answers a revocation.
type AgentCallbackRevocation struct {
	EndpointID string    `json:"endpoint_id"`
	ThreadID   string    `json:"thread_id"`
	RevokedAt  time.Time `json:"revoked_at"`
}

// AgentCallbackReceipt answers an accepted post with the inbox message's
// sequence. A retried post gets the first post's sequence.
type AgentCallbackReceipt struct {
	Sequence string `json:"sequence"`
	ThreadID string `json:"thread_id"`
}
