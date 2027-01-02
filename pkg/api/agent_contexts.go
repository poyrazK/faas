package api

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Agent context packages (ADR-20261218233807 §1–§2). The wire types of
// /v1/agent-context-packages. pkg/agentcontext aliases the leaf types, so the
// archive rules and the API share one shape.

// AgentContextManifest is a package's context.yaml.
type AgentContextManifest struct {
	Name         string   `yaml:"name" json:"name"`
	Description  string   `yaml:"description,omitempty" json:"description,omitempty"`
	Requires     []string `yaml:"requires,omitempty" json:"requires,omitempty"`
	Pinned       []string `yaml:"pinned,omitempty" json:"pinned,omitempty"`
	Overrides    []string `yaml:"overrides,omitempty" json:"overrides,omitempty"`
	BudgetTokens int      `yaml:"budget_tokens,omitempty" json:"budget_tokens,omitempty"`
}

// AgentContextFile is one file of a package version, without its bytes.
// Tokens is an estimate at four bytes per token.
type AgentContextFile struct {
	Path        string `json:"path"`
	SHA256      string `json:"sha256"`
	Size        int    `json:"size"`
	Tokens      int    `json:"tokens"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
}

// AgentContextPackageRef names one exact package version.
type AgentContextPackageRef struct {
	Name    string `json:"name"`
	Version int    `json:"version"`
}

// AgentContextResolvedFile is one file of a resolution and the package
// version that supplies it. Pinned files are what injection renders.
type AgentContextResolvedFile struct {
	AgentContextFile
	Package string `json:"package"`
	Version int    `json:"version"`
	Pinned  bool   `json:"pinned,omitempty"`
}

// AgentContextPackage is a package and its version pointers.
type AgentContextPackage struct {
	Name                string    `json:"name"`
	Description         string    `json:"description,omitempty"`
	LiveVersion         *int      `json:"live_version,omitempty"`
	PreviousLiveVersion *int      `json:"previous_live_version,omitempty"`
	LatestVersion       int       `json:"latest_version"`
	Versions            int       `json:"versions"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// AgentContextVersion is one immutable package version. Files is empty in
// version lists.
type AgentContextVersion struct {
	Package      string               `json:"package"`
	Version      int                  `json:"version"`
	Digest       string               `json:"digest"`
	Live         bool                 `json:"live"`
	PreviousLive bool                 `json:"previous_live,omitempty"`
	Manifest     AgentContextManifest `json:"manifest"`
	FileCount    int                  `json:"file_count"`
	TotalBytes   int64                `json:"total_bytes"`
	TotalTokens  int                  `json:"total_tokens"`
	Note         string               `json:"note,omitempty"`
	Warnings     []string             `json:"warnings,omitempty"`
	Files        []AgentContextFile   `json:"files,omitempty"`
	CreatedAt    time.Time            `json:"created_at"`
}

// AgentContextPushResult answers a push. Created is false when the push was
// identical to the latest version, which is returned unchanged.
type AgentContextPushResult struct {
	Created bool                `json:"created"`
	Version AgentContextVersion `json:"version"`
}

// AgentContextLiveRequest makes a version live.
type AgentContextLiveRequest struct {
	Version int `json:"version"`
}

// AgentContextList answers GET /v1/agent-context-packages.
type AgentContextList struct {
	Packages []AgentContextPackage `json:"packages"`
}

// AgentContextVersionList answers GET /v1/agent-context-packages/{name}/versions.
type AgentContextVersionList struct {
	Versions []AgentContextVersion `json:"versions"`
}

// AgentContextDiff compares two versions of one package by file path and
// hash.
type AgentContextDiff struct {
	Package         string   `json:"package"`
	From            int      `json:"from"`
	To              int      `json:"to"`
	Added           []string `json:"added"`
	Removed         []string `json:"removed"`
	Changed         []string `json:"changed"`
	ManifestChanged bool     `json:"manifest_changed"`
}

// AgentContextResolution is a package and its dependencies pinned to exact
// versions, with the merged files. ID is stable for the same inputs.
type AgentContextResolution struct {
	ID           string                     `json:"id"`
	Digest       string                     `json:"digest"`
	Root         AgentContextPackageRef     `json:"root"`
	Packages     []AgentContextPackageRef   `json:"packages"`
	Files        []AgentContextResolvedFile `json:"files"`
	TotalTokens  int                        `json:"total_tokens"`
	PinnedTokens int                        `json:"pinned_tokens"`
	BudgetTokens int                        `json:"budget_tokens,omitempty"`
	CreatedAt    time.Time                  `json:"created_at"`
}

// AgentContextIndex answers GET …/index: the resolution's files and the
// rendered INDEX.md.
type AgentContextIndex struct {
	Resolution AgentContextResolution `json:"resolution"`
	Markdown   string                 `json:"markdown"`
}

// AgentContextSearchRequest is a keyword search over a resolution's files.
type AgentContextSearchRequest struct {
	Query string `json:"query"`
	Limit int    `json:"limit,omitempty"`
	// Mode "keyword" leaves search by meaning out for a package that has it.
	Mode string `json:"mode,omitempty"`
}

// How a search was answered (ADR-20261218233807 amendment 13).
const (
	AgentContextSearchKeyword = "keyword"
	AgentContextSearchHybrid  = "hybrid"
)

// AgentContextSemanticSearchRequest turns search by meaning on for a
// package: the account's AI integration and the embedding model it calls.
type AgentContextSemanticSearchRequest struct {
	IntegrationID string `json:"integration_id"`
	Model         string `json:"model"`
}

// AgentContextSemanticSearch is a package's search by meaning. The counts
// are of the live version's files, each different text once.
type AgentContextSemanticSearch struct {
	Package       string `json:"package"`
	IntegrationID string `json:"integration_id"`
	Model         string `json:"model"`
	Files         int    `json:"files"`
	Indexed       int    `json:"indexed"`
	Failed        int    `json:"failed"`
	ErrorCode     string `json:"error_code,omitempty"`
	// Truncated means the version is larger than what is indexed.
	Truncated bool      `json:"truncated,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// AgentContextSearchHit is one matching line, or a run of lines to EndLine
// that is near the query in meaning.
type AgentContextSearchHit struct {
	Path         string `json:"path"`
	Line         int    `json:"line"`
	Text         string `json:"text"`
	MatchedTerms int    `json:"matched_terms"`
	EndLine      int    `json:"end_line,omitempty"`
	// Similarity is the cosine of the hit's text and the query, set on a hit
	// found by meaning.
	Similarity float64 `json:"similarity,omitempty"`
}

// AgentContextSearchResult answers a search.
type AgentContextSearchResult struct {
	ResolutionID string                  `json:"resolution_id"`
	Hits         []AgentContextSearchHit `json:"hits"`
	// Truncated means the resolution's files exceed the search byte bound
	// and some were not searched.
	Truncated bool `json:"truncated,omitempty"`
	// Mode is how the search ran. Indexing means some files have no vector
	// yet, so only keywords find them.
	Mode     string `json:"mode,omitempty"`
	Indexing bool   `json:"indexing,omitempty"`
}

// AgentContextsCapability is the pkg/productcap capability that releases
// agent context packages, runs and the inspector.
const AgentContextsCapability = "agent-contexts"

// AgentContextHeader opts a gateway call into injection with
// <name>@<N|live>; the response carries <name>@<N>;res=<id> for what was
// added (ADR-20261218233807 §3). Context file reads answer with it too.
const AgentContextHeader = "X-Gregale-Agent-Context"

// AgentContextRunHeader names a context run on gateway calls and context
// reads (ADR-20261218233807 §4). The value is the caller's key.
const AgentContextRunHeader = "X-Gregale-Context-Run"

// Context run sources: a key a caller chose, a hosted agent run, or a
// disposable Run (execution).
const (
	AgentContextRunSourceHeader    = "header"
	AgentContextRunSourceAgentRun  = "agent_run"
	AgentContextRunSourceExecution = "execution"
)

// Context run outcomes (ADR-20261218233807 §4).
const (
	AgentContextOutcomeSuccess   = "success"
	AgentContextOutcomeFailure   = "failure"
	AgentContextOutcomeAbandoned = "abandoned"
)

// Segment kinds the inspector records for one model call (§5).
const (
	AgentContextSegmentInjected   = "injected"
	AgentContextSegmentSystem     = "system"
	AgentContextSegmentTool       = "tool"
	AgentContextSegmentMessage    = "message"
	AgentContextSegmentToolResult = "tool_result"
	AgentContextSegmentImage      = "image"
	AgentContextSegmentDocument   = "document"
	AgentContextSegmentOther      = "other"
)

// AgentContextSegment is one part of one model request: its kind, size,
// share of the input tokens and a keyed digest. It never holds text.
type AgentContextSegment struct {
	Kind string `json:"kind"`
	// Role is a message's role; Name a tool's name, for tool definitions
	// and tool results.
	Role  string `json:"role,omitempty"`
	Name  string `json:"name,omitempty"`
	Bytes int64  `json:"bytes"`
	// Tokens is the segment's share of the provider's input tokens.
	// Estimate marks a share Gregale scaled from bytes, not counted.
	Tokens   int64 `json:"tokens"`
	Estimate bool  `json:"estimate,omitempty"`
	// Cached marks a segment inside the provider's cached prefix.
	Cached bool `json:"cached,omitempty"`
	// Digest is an HMAC-SHA-256 of the segment, keyed per account: equal
	// digests are equal segments.
	Digest string `json:"digest"`
	// Folded counts the segments folded into an "other" segment past the
	// per-turn bound.
	Folded int `json:"folded,omitempty"`
	// Change is "added" or "unchanged" against the previous turn, and
	// Duplicate marks a digest seen earlier in the same turn (turn view).
	Change    string `json:"change,omitempty"`
	Duplicate bool   `json:"duplicate,omitempty"`
}

// AgentContextOutcome is a run's recorded result.
type AgentContextOutcome struct {
	Result     string    `json:"result"`
	Score      *float64  `json:"score,omitempty"`
	Note       string    `json:"note,omitempty"`
	RecordedAt time.Time `json:"recorded_at"`
}

// AgentContextOutcomeRequest records a run's outcome.
type AgentContextOutcomeRequest struct {
	Result string   `json:"result"`
	Score  *float64 `json:"score,omitempty"`
	Note   string   `json:"note,omitempty"`
}

// AgentContextRun is one context run's summary.
type AgentContextRun struct {
	Key    string `json:"key"`
	Source string `json:"source"`
	// Resolution is the resolution the run pinned, when a call or read named
	// one; Context its root as name@version.
	Resolution        string               `json:"resolution,omitempty"`
	Context           string               `json:"context,omitempty"`
	Turns             int                  `json:"turns"`
	InputTokens       int64                `json:"input_tokens"`
	CachedInputTokens int64                `json:"cached_input_tokens"`
	OutputTokens      int64                `json:"output_tokens"`
	CostMillicents    int64                `json:"cost_millicents"`
	ContextChanges    int                  `json:"context_changes"`
	Outcome           *AgentContextOutcome `json:"outcome,omitempty"`
	CreatedAt         time.Time            `json:"created_at"`
	LastAt            time.Time            `json:"last_at"`
}

// AgentContextRunList is a page of runs, newest activity first.
type AgentContextRunList struct {
	Runs []AgentContextRun `json:"runs"`
	// Next is the cursor for the next page: pass it as ?before=.
	Next string `json:"next,omitempty"`
}

// AgentContextTurnSummary is one turn on a run's timeline.
type AgentContextTurnSummary struct {
	N                 int       `json:"n"`
	At                time.Time `json:"at"`
	Model             string    `json:"model,omitempty"`
	CallID            string    `json:"call_id,omitempty"`
	InputTokens       int64     `json:"input_tokens"`
	CachedInputTokens int64     `json:"cached_input_tokens"`
	OutputTokens      int64     `json:"output_tokens"`
	CostMillicents    int64     `json:"cost_millicents"`
	// UsageUnknown marks a call whose provider usage could not be read.
	UsageUnknown bool `json:"usage_unknown,omitempty"`
	Segments     int  `json:"segments"`
	// Added and Removed count segments against the previous turn, by digest.
	Added   int `json:"added"`
	Removed int `json:"removed"`
	// DuplicateTokens is what repeated segments cost in this turn.
	DuplicateTokens int64 `json:"duplicate_tokens,omitempty"`
	// OverBudget marks a turn over the pinned package's budget_tokens.
	OverBudget bool `json:"over_budget,omitempty"`
}

// AgentContextRunEvent is a context read, search or change on a run.
type AgentContextRunEvent struct {
	At         time.Time `json:"at"`
	Kind       string    `json:"kind"`
	Resolution string    `json:"resolution,omitempty"`
	Package    string    `json:"package,omitempty"`
	Version    int       `json:"version,omitempty"`
	Path       string    `json:"path,omitempty"`
}

// Context run event kinds.
const (
	AgentContextEventRead    = "read"
	AgentContextEventIndex   = "index"
	AgentContextEventSearch  = "search"
	AgentContextEventPin     = "pin"
	AgentContextEventChange  = "context_change"
	AgentContextEventInject  = "inject"
	AgentContextEventOutcome = "outcome"
	AgentContextEventNeed    = "need"
)

// AgentContextRunDetail is a run's timeline: turns, events, outcome and the
// warnings the inspector derives.
type AgentContextRunDetail struct {
	AgentContextRun
	BudgetTokens int64                     `json:"budget_tokens,omitempty"`
	TurnList     []AgentContextTurnSummary `json:"turn_list"`
	Events       []AgentContextRunEvent    `json:"events"`
	// CachedShare is the run's cached share of input tokens, 0 to 1.
	CachedShare float64  `json:"cached_share"`
	Warnings    []string `json:"warnings,omitempty"`
	// Unread lists the files of the run's resolution that it neither read
	// nor got injected.
	Unread []string `json:"unread,omitempty"`
	// TurnsTruncated and EventsTruncated mark lists cut at their bounds.
	TurnsTruncated  bool `json:"turns_truncated,omitempty"`
	EventsTruncated bool `json:"events_truncated,omitempty"`
}

// AgentContextTurn is one turn with its segments.
type AgentContextTurn struct {
	AgentContextTurnSummary
	Run      string                `json:"run"`
	Segments []AgentContextSegment `json:"segment_list"`
	// RemovedSegments are the previous turn's segments this turn dropped.
	RemovedSegments []AgentContextSegment `json:"removed_segments,omitempty"`
	// ContentKept says whether a capture holds this call's text; the
	// inspector never stores text itself.
	ContentKept bool `json:"content_kept"`
}

// AgentContextRunDiff compares two runs: totals, and the last turn of each
// by segment digest.
type AgentContextRunDiff struct {
	Run     AgentContextRun `json:"run"`
	Against AgentContextRun `json:"against"`
	// OnlyRun and OnlyAgainst are segments of one run's last turn the
	// other's last turn lacks; Shared counts the rest.
	OnlyRun     []AgentContextSegment `json:"only_run"`
	OnlyAgainst []AgentContextSegment `json:"only_against"`
	Shared      int                   `json:"shared"`
	// TokensByKind sums each last turn's tokens per segment kind.
	TokensByKind        map[string]int64 `json:"tokens_by_kind"`
	AgainstTokensByKind map[string]int64 `json:"against_tokens_by_kind"`
}

// Binding opt-in (ADR-20261218233807 §3): an app's AI binding names a
// context the gateway injects into every call the app makes through that
// integration. A call's own X-Gregale-Agent-Context header wins.
const AgentContextInjectPinned = "pinned"

// PutAgentContextBindingRequest names the context a binding injects:
// <name>@<N|live>. Inject is "pinned" (the default and only value).
type PutAgentContextBindingRequest struct {
	Context string `json:"context"`
	Inject  string `json:"inject,omitempty"`
}

// AgentContextBinding is the context one AI binding, or one hosted agent,
// injects. Agent is set instead of App and the integration for an agent.
type AgentContextBinding struct {
	Agent           string `json:"agent,omitempty"`
	App             string `json:"app,omitempty"`
	IntegrationID   string `json:"integration_id,omitempty"`
	IntegrationName string `json:"integration_name,omitempty"`
	Context         string `json:"context"`
	Inject          string `json:"inject"`
	// PinnedTokens is the pinned text's size when the binding was set.
	PinnedTokens int       `json:"pinned_tokens,omitempty"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// AgentContextBindingList lists an account's context bindings.
type AgentContextBindingList struct {
	Bindings []AgentContextBinding `json:"bindings"`
}

// AgentContextRefString spells name@N, or name@live for version 0.
func AgentContextRefString(name string, version int) string {
	return name + "@" + AgentContextVersionRef(version)
}

// Need statuses (ADR-20261218233807 §6).
const (
	AgentContextNeedOpen             = "open"
	AgentContextNeedAnsweredBySearch = "answered_by_search"
	AgentContextNeedAnswered         = "answered"
	AgentContextNeedDismissed        = "dismissed"
)

// AgentContextNeedRequest is an agent saying what its context lacks.
type AgentContextNeedRequest struct {
	Topic    string `json:"topic"`
	Question string `json:"question"`
	Reason   string `json:"reason,omitempty"`
}

// AgentContextNeed is one recorded need. Hits are the run's resolution's
// search hits for the topic; the need is answered_by_search when one of
// its files holds every topic word.
type AgentContextNeed struct {
	ID           string                  `json:"id"`
	RunKey       string                  `json:"run_key"`
	Topic        string                  `json:"topic"`
	TopicKey     string                  `json:"topic_key"`
	Question     string                  `json:"question"`
	Reason       string                  `json:"reason,omitempty"`
	Status       string                  `json:"status"`
	ResolutionID string                  `json:"resolution_id,omitempty"`
	Hits         []AgentContextSearchHit `json:"hits,omitempty"`
	Answer       *AgentContextNeedAnswer `json:"answer,omitempty"`
	CreatedAt    time.Time               `json:"created_at"`
}

// AgentContextNeedAnswer is where an owner's answer went: a draft version
// of a package, never live without a promote.
type AgentContextNeedAnswer struct {
	Context    string    `json:"context"`
	Path       string    `json:"path"`
	AnsweredAt time.Time `json:"answered_at"`
}

// AgentContextNeedGroup is the needs of one normalized topic.
type AgentContextNeedGroup struct {
	TopicKey  string    `json:"topic_key"`
	Topic     string    `json:"topic"`
	Status    string    `json:"status"`
	Count     int       `json:"count"`
	Runs      int       `json:"runs"`
	Questions []string  `json:"questions"`
	FirstAt   time.Time `json:"first_at"`
	LastAt    time.Time `json:"last_at"`
	// Context and Path name the draft an answered group went into.
	Context string `json:"context,omitempty"`
	Path    string `json:"path,omitempty"`
}

// AgentContextNeedGroupList answers GET /v1/agent-context-needs.
type AgentContextNeedGroupList struct {
	Groups []AgentContextNeedGroup `json:"groups"`
}

// AgentContextNeedAnswerRequest answers every open need of a topic by
// adding the answer to path in a draft version of package context.
type AgentContextNeedAnswerRequest struct {
	Topic   string `json:"topic"`
	Context string `json:"context"`
	Path    string `json:"path"`
	Answer  string `json:"answer"`
}

// AgentContextNeedAnswerResult answers an answer: the draft version and
// how many needs it closed.
type AgentContextNeedAnswerResult struct {
	Version  AgentContextVersion `json:"version"`
	Answered int                 `json:"answered"`
	// Proposal is the ready proposal that holds the draft version.
	Proposal string `json:"proposal,omitempty"`
}

// AgentContextNeedDismissRequest dismisses every open need of a topic.
type AgentContextNeedDismissRequest struct {
	Topic string `json:"topic"`
}

// AgentContextNeedDismissResult says how many needs were dismissed.
type AgentContextNeedDismissResult struct {
	Dismissed int `json:"dismissed"`
}

// Proposal statuses (ADR-20261218233807 §8): drafting while a model writes
// the edit, ready once the draft version exists.
const (
	AgentContextProposalDrafting  = "drafting"
	AgentContextProposalReady     = "ready"
	AgentContextProposalFailed    = "failed"
	AgentContextProposalPromoted  = "promoted"
	AgentContextProposalDiscarded = "discarded"
)

// AgentContextCorrectionsPath is where a correction goes without a path.
const AgentContextCorrectionsPath = "instructions/corrections.md"

// AgentContextProposalRequest proposes a correction to a package's live
// version. DraftWith names one of the account's AI integrations and its
// model, to draft the edit as a unified diff.
type AgentContextProposalRequest struct {
	Run        string `json:"run,omitempty"`
	Correction string `json:"correction"`
	Path       string `json:"path,omitempty"`
	DraftWith  string `json:"draft_with,omitempty"`
	Model      string `json:"model,omitempty"`
}

// AgentContextProposal is a proposed draft version.
type AgentContextProposal struct {
	ID          string `json:"id"`
	Package     string `json:"package"`
	BaseVersion int    `json:"base_version"`
	Version     *int   `json:"version,omitempty"`
	Status      string `json:"status"`
	RunKey      string `json:"run_key,omitempty"`
	Correction  string `json:"correction"`
	Path        string `json:"path,omitempty"`
	DraftWith   string `json:"draft_with,omitempty"`
	Model       string `json:"model,omitempty"`
	ErrorCode   string `json:"error_code,omitempty"`
	// PullRequest is the pull request opened with the proposal's changes.
	PullRequest *AgentContextPullRequest `json:"pull_request,omitempty"`
	CreatedAt   time.Time                `json:"created_at"`
	UpdatedAt   time.Time                `json:"updated_at"`
	// BaseRuns counts the runs that used the base version; BaseRunKeys
	// are the most recent, for evaluate (§7).
	BaseRuns    int      `json:"base_runs"`
	BaseRunKeys []string `json:"base_run_keys,omitempty"`
	// Tests is the newest suite that compared the draft version with the
	// base version, without its trials; TestsPending is true until the
	// package's saved tests have started or ended for it, and TestsError
	// says why they did not start.
	Tests        *AgentContextSuite `json:"tests,omitempty"`
	TestsPending bool               `json:"tests_pending,omitempty"`
	TestsError   string             `json:"tests_error,omitempty"`
}

// AgentContextPullRequest is a pull request on GitHub.
type AgentContextPullRequest struct {
	Number int64  `json:"number"`
	URL    string `json:"url"`
}

// AgentContextProposalList answers GET …/proposals.
type AgentContextProposalList struct {
	Proposals []AgentContextProposal `json:"proposals"`
}

// Replay evaluation states (ADR-20261218233807 §7.1).
const (
	AgentContextEvaluationPending = "pending"
	AgentContextEvaluationRunning = "running"
	AgentContextEvaluationDone    = "done"
	AgentContextEvaluationFailed  = "failed"
)

// AgentContextEvaluationRequest compares a candidate version, named by
// number or by a ready proposal, with the live version on real turns that
// had the live version injected. The judge is one of the account's AI
// integrations and a model.
type AgentContextEvaluationRequest struct {
	Version          int    `json:"version,omitempty"`
	Proposal         string `json:"proposal,omitempty"`
	JudgeIntegration string `json:"judge_integration"`
	JudgeModel       string `json:"judge_model"`
	SampleSize       *int   `json:"sample_size,omitempty"`
	MaxLossRate      *int   `json:"max_loss_rate,omitempty"`
}

// Normalized fills omitted settings with their defaults.
func (r AgentContextEvaluationRequest) Normalized() AgentContextEvaluationRequest {
	r.SampleSize = intOrDefault(r.SampleSize, AgentContextEvaluationSampleDefault)
	r.MaxLossRate = intOrDefault(r.MaxLossRate, OutboundAIEvaluationMaxLossRateDefault)
	return r
}

// Valid checks a normalized request's ranges; the versions and the judge
// integration are checked against the store.
func (r AgentContextEvaluationRequest) Valid() bool {
	r = r.Normalized()
	return (r.Version >= 1) != (r.Proposal != "") && r.JudgeIntegration != "" &&
		r.JudgeModel != "" && len(r.JudgeModel) <= 256 &&
		*r.SampleSize >= 1 && *r.SampleSize <= AgentContextEvaluationSampleMax &&
		*r.MaxLossRate >= 0 && *r.MaxLossRate <= 100
}

// AgentContextEvaluationItem is one replayed turn's result. Verdicts are
// the route evaluation's (win, tie, loss, candidate_error, judge_error).
type AgentContextEvaluationItem struct {
	RunKey                  string `json:"run_key"`
	Turn                    int    `json:"turn"`
	Verdict                 string `json:"verdict"`
	CandidateStatus         int    `json:"candidate_status"`
	BaseCostMillicents      int64  `json:"base_cost_millicents"`
	CandidateCostMillicents int64  `json:"candidate_cost_millicents"`
}

// AgentContextEvaluation is a replay evaluation and, once done, its totals.
type AgentContextEvaluation struct {
	ID               string                       `json:"id"`
	Package          string                       `json:"package"`
	BaseVersion      int                          `json:"base_version"`
	CandidateVersion int                          `json:"candidate_version"`
	JudgeIntegration string                       `json:"judge_integration"`
	JudgeModel       string                       `json:"judge_model"`
	SampleSize       int                          `json:"sample_size"`
	MaxLossRate      int                          `json:"max_loss_rate"`
	State            string                       `json:"state"`
	Pass             *bool                        `json:"pass,omitempty"`
	Wins             int                          `json:"wins"`
	Ties             int                          `json:"ties"`
	Losses           int                          `json:"losses"`
	CandidateErrors  int                          `json:"candidate_errors"`
	JudgeErrors      int                          `json:"judge_errors"`
	Skipped          int                          `json:"skipped"`
	ErrorCode        string                       `json:"error_code,omitempty"`
	CreatedAt        time.Time                    `json:"created_at"`
	FinishedAt       *time.Time                   `json:"finished_at,omitempty"`
	Items            []AgentContextEvaluationItem `json:"items,omitempty"`
}

// AgentContextEvaluationList answers GET …/evaluations.
type AgentContextEvaluationList struct {
	Evaluations []AgentContextEvaluation `json:"evaluations"`
}

// Suite evaluation states, runners, arms and trial states
// (ADR-20261218233807 §7.3).
const (
	AgentContextSuitePending   = "pending"
	AgentContextSuiteRunning   = "running"
	AgentContextSuiteDone      = "done"
	AgentContextSuiteFailed    = "failed"
	AgentContextSuiteCancelled = "cancelled"

	AgentContextSuiteRunnerCommand = "command"
	AgentContextSuiteRunnerAgent   = "agent"

	AgentContextSuiteArmLive      = "live"
	AgentContextSuiteArmCandidate = "candidate"

	AgentContextSuiteTrialQueued    = "queued"
	AgentContextSuiteTrialRunning   = "running"
	AgentContextSuiteTrialPassed    = "passed"
	AgentContextSuiteTrialFailed    = "failed"
	AgentContextSuiteTrialError     = "error"
	AgentContextSuiteTrialCancelled = "cancelled"
)

// AgentContextSuiteTask is one task of a suite: a prompt for the runner
// and a check command whose exit status says whether the trial passed.
// Without a check, a trial passes when the runner exits 0.
type AgentContextSuiteTask struct {
	Name   string   `yaml:"name" json:"name"`
	Prompt string   `yaml:"prompt" json:"prompt"`
	Check  []string `yaml:"check,omitempty" json:"check,omitempty"`
	// FromRun is the context run whose failure the task was written for.
	FromRun string `yaml:"from_run,omitempty" json:"from_run,omitempty"`
}

// AgentContextSuiteRequest starts a suite evaluation: every task runs
// Trials times for the live version and Trials times for the candidate.
// Run is the builder's command, run in a sandbox session started from
// Checkpoint for each trial; Agent names a hosted agent instead, whose
// trials are agent runs that deliver nothing and use no tool that acts. Give
// one of them. Without Tasks, a hosted agent runs its own test cases.
type AgentContextSuiteRequest struct {
	Version            int                     `yaml:"version,omitempty" json:"version,omitempty"`
	Proposal           string                  `yaml:"proposal,omitempty" json:"proposal,omitempty"`
	Checkpoint         string                  `yaml:"checkpoint" json:"checkpoint"`
	Run                []string                `yaml:"run,omitempty" json:"run,omitempty"`
	Agent              string                  `yaml:"agent,omitempty" json:"agent,omitempty"`
	Tasks              []AgentContextSuiteTask `yaml:"tasks,omitempty" json:"tasks,omitempty"`
	Trials             *int                    `yaml:"trials,omitempty" json:"trials,omitempty"`
	TimeoutSeconds     *int                    `yaml:"timeout_seconds,omitempty" json:"timeout_seconds,omitempty"`
	MaxSuccessRateDrop *int                    `yaml:"max_success_rate_drop,omitempty" json:"max_success_rate_drop,omitempty"`
}

// Normalized fills omitted settings with their defaults.
func (r AgentContextSuiteRequest) Normalized() AgentContextSuiteRequest {
	r.Trials = intOrDefault(r.Trials, AgentContextSuiteTrialsDefault)
	r.TimeoutSeconds = intOrDefault(r.TimeoutSeconds, AgentContextSuiteTimeoutDefaultSec)
	r.MaxSuccessRateDrop = intOrDefault(r.MaxSuccessRateDrop, 0)
	return r
}

// Runner is the kind of runner the request names.
func (r AgentContextSuiteRequest) Runner() string {
	if r.Agent != "" {
		return AgentContextSuiteRunnerAgent
	}
	return AgentContextSuiteRunnerCommand
}

func validSuiteCommand(argv []string) bool {
	if len(argv) == 0 || len(argv) > AgentContextSuiteCommandArgsMax || argv[0] == "" {
		return false
	}
	n := 0
	for _, a := range argv {
		n += len(a)
		if strings.ContainsRune(a, 0) || !utf8.ValidString(a) {
			return false
		}
	}
	return n <= AgentContextSuiteCommandMaxBytes
}

// Problem says what is wrong with the request's shape, or "" when it is
// well formed; the versions, the checkpoint and the agent are checked
// against the stores.
func (r AgentContextSuiteRequest) Problem() string {
	r = r.Normalized()
	switch {
	case (r.Version >= 1) == (r.Proposal != ""):
		return "name the candidate by version or by proposal"
	case (len(r.Run) > 0) == (r.Agent != ""):
		return "give run (a command) or agent (a hosted agent), not both"
	case len(r.Run) > 0 && (r.Checkpoint == "" || len(r.Checkpoint) > 128):
		return "checkpoint must name the sandbox checkpoint a run command's trials start from"
	case r.Agent != "" && r.Checkpoint != "":
		return "a hosted agent's trials are agent runs and start from no checkpoint; drop checkpoint"
	case len(r.Run) > 0 && !validSuiteCommand(r.Run):
		return fmt.Sprintf("run must be a program and at most %d arguments, %d bytes in all", AgentContextSuiteCommandArgsMax-1, AgentContextSuiteCommandMaxBytes)
	case len(r.Agent) > 63:
		return "agent must name one of the account's agents"
	case len(r.Tasks) == 0 && r.Agent == "" || len(r.Tasks) > AgentContextSuiteTasksMax:
		return fmt.Sprintf("tasks must hold 1 to %d tasks", AgentContextSuiteTasksMax)
	case *r.Trials < 1 || *r.Trials > AgentContextSuiteTrialsPerTaskMax:
		return fmt.Sprintf("trials must be 1 to %d", AgentContextSuiteTrialsPerTaskMax)
	case len(r.Tasks)**r.Trials*2 > AgentContextSuiteTrialsMax:
		return fmt.Sprintf("tasks x trials x 2 versions is %d trials; a suite runs at most %d", len(r.Tasks)**r.Trials*2, AgentContextSuiteTrialsMax)
	case *r.TimeoutSeconds < 1 || *r.TimeoutSeconds > AgentContextSuiteTimeoutMaxSec:
		return fmt.Sprintf("timeout_seconds must be 1 to %d", AgentContextSuiteTimeoutMaxSec)
	case *r.MaxSuccessRateDrop < 0 || *r.MaxSuccessRateDrop > 100:
		return "max_success_rate_drop must be 0 to 100 percentage points"
	}
	seen := map[string]bool{}
	for i, t := range r.Tasks {
		switch {
		case !validSuiteTaskName(t.Name) || seen[t.Name]:
			return fmt.Sprintf("tasks[%d]: name must be a unique name of lowercase letters, digits and inner hyphens", i)
		case strings.TrimSpace(t.Prompt) == "" || len(t.Prompt) > AgentContextSuitePromptMaxBytes || !utf8.ValidString(t.Prompt) || strings.ContainsRune(t.Prompt, 0):
			return fmt.Sprintf("tasks[%d]: prompt must be 1 to %d bytes of UTF-8 text", i, AgentContextSuitePromptMaxBytes)
		case t.FromRun != "" && !validContextRunKey(t.FromRun):
			return fmt.Sprintf("tasks[%d]: from_run must be a context run key", i)
		case len(t.Check) > 0 && r.Agent != "":
			return fmt.Sprintf("tasks[%d]: a hosted agent's trial passes when its run succeeds; check is for run commands", i)
		case len(t.Check) > 0 && !validSuiteCommand(t.Check):
			return fmt.Sprintf("tasks[%d]: check must be a program and at most %d arguments", i, AgentContextSuiteCommandArgsMax-1)
		}
		seen[t.Name] = true
	}
	return ""
}

// validContextRunKey matches agentcontext.ValidRunKey.
func validContextRunKey(key string) bool {
	return len(key) <= AgentContextRunKeyMaxLen && !strings.ContainsFunc(key, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("._:@+=|-", r)
	})
}

func validSuiteTaskName(s string) bool {
	if s == "" || len(s) > 63 || s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	for _, c := range s {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// AgentContextSuiteTrial is one trial: a task run once for one version in
// its own sandbox session. Tokens and cost are those of the trial's context
// run, which exist when the runner's model calls went through the Gregale
// AI gateway with GREGALE_CONTEXT_RUN.
type AgentContextSuiteTrial struct {
	N              int        `json:"n"`
	Task           string     `json:"task"`
	Arm            string     `json:"arm"`
	Version        int        `json:"version"`
	State          string     `json:"state"`
	SandboxID      string     `json:"sandbox_id,omitempty"`
	AgentRunID     string     `json:"agent_run_id,omitempty"`
	RunKey         string     `json:"run_key"`
	RunExitCode    *int       `json:"run_exit_code,omitempty"`
	CheckExitCode  *int       `json:"check_exit_code,omitempty"`
	InputTokens    int64      `json:"input_tokens"`
	CostMillicents int64      `json:"cost_millicents"`
	Error          string     `json:"error,omitempty"`
	StartedAt      *time.Time `json:"started_at,omitempty"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
}

// AgentContextSuiteArm totals one version's finished trials. SuccessRate is
// passed trials in percent of those that passed or failed; trials that
// ended in an error (the platform's, not the task's) are left out of it.
type AgentContextSuiteArm struct {
	Version        int   `json:"version"`
	Trials         int   `json:"trials"`
	Passed         int   `json:"passed"`
	Failed         int   `json:"failed"`
	Errors         int   `json:"errors"`
	SuccessRate    int   `json:"success_rate"`
	InputTokens    int64 `json:"input_tokens"`
	CostMillicents int64 `json:"cost_millicents"`
}

// AgentContextSuite is a suite evaluation and, once done, its verdict: the
// candidate passes when its success rate is not more than
// MaxSuccessRateDrop percentage points below live's.
type AgentContextSuite struct {
	ID                 string                  `json:"id"`
	Package            string                  `json:"package"`
	BaseVersion        int                     `json:"base_version"`
	CandidateVersion   int                     `json:"candidate_version"`
	Checkpoint         string                  `json:"checkpoint,omitempty"`
	Runner             string                  `json:"runner"`
	Run                []string                `json:"run,omitempty"`
	Agent              string                  `json:"agent,omitempty"`
	AgentVersion       int                     `json:"agent_version,omitempty"`
	Tasks              []AgentContextSuiteTask `json:"tasks"`
	Trials             int                     `json:"trials"`
	TimeoutSeconds     int                     `json:"timeout_seconds"`
	MaxSuccessRateDrop int                     `json:"max_success_rate_drop"`
	State              string                  `json:"state"`
	Pass               *bool                   `json:"pass,omitempty"`
	// Automatic suites started by themselves, with a model cost limit.
	Automatic         bool                     `json:"automatic,omitempty"`
	MaxCostMillicents int64                    `json:"max_cost_millicents,omitempty"`
	CancelRequested   bool                     `json:"cancel_requested,omitempty"`
	Live              *AgentContextSuiteArm    `json:"live,omitempty"`
	Candidate         *AgentContextSuiteArm    `json:"candidate,omitempty"`
	ErrorCode         string                   `json:"error_code,omitempty"`
	CreatedAt         time.Time                `json:"created_at"`
	FinishedAt        *time.Time               `json:"finished_at,omitempty"`
	TrialList         []AgentContextSuiteTrial `json:"trial_list,omitempty"`
}

// AgentContextSuiteList answers GET …/suites.
type AgentContextSuiteList struct {
	Suites []AgentContextSuite `json:"suites"`
}

// Package canary states and rollback reasons (ADR-20261218233807 §7.2).
const (
	AgentContextCanaryActive     = "active"
	AgentContextCanaryRolledBack = "rolled_back"
	AgentContextCanaryStopped    = "stopped"
	AgentContextCanaryEnded      = "ended"

	AgentContextCanaryReasonSuccessRate = "success_rate"
	AgentContextCanaryReasonTokens      = "tokens"
	AgentContextCanaryReasonCost        = "cost"
)

// PutAgentContextCanaryRequest starts a package canary, or replaces the
// package's active one and its counts. Omitted settings take defaults.
type PutAgentContextCanaryRequest struct {
	Version                  int  `json:"version"`
	Percent                  int  `json:"percent"`
	MaxSuccessRateDrop       *int `json:"max_success_rate_drop,omitempty"`
	MaxTokensIncreasePercent *int `json:"max_tokens_increase_percent,omitempty"`
	MaxCostIncreasePercent   *int `json:"max_cost_increase_percent,omitempty"`
	MinRuns                  *int `json:"min_runs,omitempty"`
	MinRunsWithOutcome       *int `json:"min_runs_with_outcome,omitempty"`
}

// Normalized fills omitted settings with their defaults.
func (r PutAgentContextCanaryRequest) Normalized() PutAgentContextCanaryRequest {
	r.MaxSuccessRateDrop = intOrDefault(r.MaxSuccessRateDrop, AgentContextCanarySuccessDropDefault)
	r.MaxTokensIncreasePercent = intOrDefault(r.MaxTokensIncreasePercent, AgentContextCanaryIncreaseDefault)
	r.MaxCostIncreasePercent = intOrDefault(r.MaxCostIncreasePercent, AgentContextCanaryIncreaseDefault)
	r.MinRuns = intOrDefault(r.MinRuns, AgentContextCanaryMinRunsDefault)
	r.MinRunsWithOutcome = intOrDefault(r.MinRunsWithOutcome, AgentContextCanaryMinOutcomesDefault)
	return r
}

// Valid checks a normalized request's ranges. The version must also exist
// and not be live, which only the store can tell.
func (r PutAgentContextCanaryRequest) Valid() bool {
	r = r.Normalized()
	return r.Version >= 1 && r.Percent >= 1 && r.Percent <= AgentContextCanaryPercentMax &&
		*r.MaxSuccessRateDrop >= 0 && *r.MaxSuccessRateDrop <= 100 &&
		*r.MaxTokensIncreasePercent >= 0 && *r.MaxTokensIncreasePercent <= AgentContextCanaryIncreaseMax &&
		*r.MaxCostIncreasePercent >= 0 && *r.MaxCostIncreasePercent <= AgentContextCanaryIncreaseMax &&
		*r.MinRuns >= AgentContextCanaryMinRunsMin && *r.MinRuns <= AgentContextCanaryMinRunsMax &&
		*r.MinRunsWithOutcome >= AgentContextCanaryMinOutcomesMin && *r.MinRunsWithOutcome <= AgentContextCanaryMinRunsMax
}

// AgentContextCanaryArm is one arm's runs since the canary started.
// Rates and means are null until the arm has a run (or an outcome).
type AgentContextCanaryArm struct {
	Version              int      `json:"version"`
	Runs                 int64    `json:"runs"`
	RunsWithOutcome      int64    `json:"runs_with_outcome"`
	Successes            int64    `json:"successes"`
	SuccessRate          *float64 `json:"success_rate"`
	TokensPerRun         *int64   `json:"tokens_per_run"`
	CostPerRunMillicents *int64   `json:"cost_per_run_millicents"`
}

// AgentContextCanary is a package's canary with both arms.
type AgentContextCanary struct {
	Package                  string `json:"package"`
	BaseVersion              int    `json:"base_version"`
	Version                  int    `json:"version"`
	Percent                  int    `json:"percent"`
	MaxSuccessRateDrop       int    `json:"max_success_rate_drop"`
	MaxTokensIncreasePercent int    `json:"max_tokens_increase_percent"`
	MaxCostIncreasePercent   int    `json:"max_cost_increase_percent"`
	MinRuns                  int    `json:"min_runs"`
	MinRunsWithOutcome       int    `json:"min_runs_with_outcome"`
	State                    string `json:"state"`
	Reason                   string `json:"reason,omitempty"`
	// OutcomesMissing says success rate is not judged yet: an arm has
	// fewer than MinRunsWithOutcome runs that posted an outcome.
	OutcomesMissing bool                   `json:"outcomes_missing"`
	StartedAt       time.Time              `json:"started_at"`
	DecidedAt       *time.Time             `json:"decided_at,omitempty"`
	Live            *AgentContextCanaryArm `json:"live,omitempty"`
	Candidate       *AgentContextCanaryArm `json:"candidate,omitempty"`
}

// Findings of a usage report's file (amendment 14).
const (
	// AgentContextUsageUnused: no run read the file or got it injected.
	AgentContextUsageUnused = "unused"
	// AgentContextUsagePin: most runs read the file themselves.
	AgentContextUsagePin = "pin"
	// AgentContextUsageLarge: a large file that calls get injected.
	AgentContextUsageLarge = "large"
)

// AgentContextUsage answers GET /v1/agent-context-packages/{name}/usage: how
// the runs of one version used its files.
type AgentContextUsage struct {
	Package string    `json:"package"`
	Version int       `json:"version"`
	Since   time.Time `json:"since"`
	Runs    int64     `json:"runs"`
	// RunsTruncated says that the report reached its run limit: older runs
	// in the window may be missing.
	RunsTruncated   bool  `json:"runs_truncated,omitempty"`
	RunsWithOutcome int64 `json:"runs_with_outcome"`
	Successes       int64 `json:"successes"`
	// SuccessRate is 0 to 1, absent without a run that posted an outcome.
	SuccessRate    *float64                `json:"success_rate,omitempty"`
	Tokens         int64                   `json:"tokens"`
	CostMillicents int64                   `json:"cost_millicents"`
	Files          []AgentContextFileUsage `json:"files"`
	// Unanswered are the open needs of these runs, most asked first.
	Unanswered []AgentContextUsageNeed `json:"unanswered"`
}

// AgentContextFileUsage is one file of a usage report.
type AgentContextFileUsage struct {
	Package string `json:"package"`
	Version int    `json:"version"`
	Path    string `json:"path"`
	Tokens  int    `json:"tokens"`
	Pinned  bool   `json:"pinned"`
	// Runs is how many runs had the file in their context.
	Runs          int64 `json:"runs"`
	RunsInjected  int64 `json:"runs_injected"`
	CallsInjected int64 `json:"calls_injected"`
	// TokensSent is Tokens times CallsInjected, cached or not. For a rule that
	// joined a run, the calls after that count too.
	TokensSent int64 `json:"tokens_sent"`
	RunsRead   int64 `json:"runs_read"`
	// SuccessRateUsed and SuccessRateUnused compare the runs that read the
	// file or got it injected with the runs that did not. Each is absent
	// without a run that posted an outcome.
	SuccessRateUsed   *float64   `json:"success_rate_used,omitempty"`
	SuccessRateUnused *float64   `json:"success_rate_unused,omitempty"`
	LastUsedAt        *time.Time `json:"last_used_at,omitempty"`
	// Finding is unused, pin or large, or empty.
	Finding string `json:"finding,omitempty"`
}

// AgentContextUsageNeed is a topic agents asked about and nobody answered.
type AgentContextUsageNeed struct {
	Topic string `json:"topic"`
	Count int64  `json:"count"`
	Runs  int64  `json:"runs"`
}

// Suggested fixes (ADR-20261218233807 amendment 15).
const (
	// AgentContextSuggestionEstimate marks a dry run's answer: nothing was
	// started or stored.
	AgentContextSuggestionEstimate = "estimate"
	AgentContextSuggestionRunning  = "running"
	AgentContextSuggestionDone     = "done"
	AgentContextSuggestionFailed   = "failed"
)

// AgentContextSuggestionRequest asks a model of one of the account's AI
// integrations for fixes to a package's live version. DryRun answers with
// the estimate only.
type AgentContextSuggestionRequest struct {
	Integration string `json:"integration"`
	Model       string `json:"model"`
	MaxFixes    *int   `json:"max_fixes,omitempty"`
	// TestCalls is how many captured calls each fix is replayed on; 0
	// tests none.
	TestCalls *int `json:"test_calls,omitempty"`
	DryRun    bool `json:"dry_run,omitempty"`
}

// Normalized fills omitted settings with their defaults.
func (r AgentContextSuggestionRequest) Normalized() AgentContextSuggestionRequest {
	r.MaxFixes = intOrDefault(r.MaxFixes, AgentContextSuggestFixesDefault)
	r.TestCalls = intOrDefault(r.TestCalls, AgentContextSuggestTestDefault)
	return r
}

// Valid checks a normalized request's ranges.
func (r AgentContextSuggestionRequest) Valid() bool {
	r = r.Normalized()
	return r.Integration != "" && strings.TrimSpace(r.Model) != "" && len(r.Model) <= 256 &&
		*r.MaxFixes >= 1 && *r.MaxFixes <= AgentContextSuggestFixesMax &&
		*r.TestCalls >= 0 && *r.TestCalls <= AgentContextSuggestTestMax
}

// AgentContextSuggestion is a request for fixes and what came of it.
type AgentContextSuggestion struct {
	ID          string `json:"id,omitempty"`
	Package     string `json:"package"`
	BaseVersion int    `json:"base_version"`
	State       string `json:"state"`
	Integration string `json:"integration"`
	Model       string `json:"model"`
	MaxFixes    int    `json:"max_fixes"`
	TestCalls   int    `json:"test_calls"`
	// Failures and Questions are what the model reads: failed runs that say
	// why, and topics nobody answered.
	Failures  int                         `json:"failures"`
	Questions int                         `json:"questions"`
	Estimate  *AgentContextSuggestionCost `json:"estimate,omitempty"`
	ErrorCode string                      `json:"error_code,omitempty"`
	Fixes     []AgentContextSuggestedFix  `json:"fixes,omitempty"`
	CreatedAt *time.Time                  `json:"created_at,omitempty"`
	EndedAt   *time.Time                  `json:"ended_at,omitempty"`
}

// AgentContextSuggestionCost is the most a request should use.
type AgentContextSuggestionCost struct {
	// UnexplainedFailures are failed runs without a reason, which the model
	// cannot use.
	UnexplainedFailures int64 `json:"unexplained_failures"`
	ModelCallsMax       int64 `json:"model_calls_max"`
	InputTokensMax      int64 `json:"input_tokens_max"`
	OutputTokensMax     int64 `json:"output_tokens_max"`
	// CostMillicentsMax is absent when the model has no known price.
	CostMillicentsMax *int64 `json:"cost_millicents_max,omitempty"`
}

// AgentContextSuggestedFix is one fix: a proposal, what it is based on, and
// its test on past calls.
type AgentContextSuggestedFix struct {
	Reason   string                  `json:"reason,omitempty"`
	Runs     []string                `json:"runs,omitempty"`
	Topics   []string                `json:"topics,omitempty"`
	Proposal AgentContextProposal    `json:"proposal"`
	Test     *AgentContextEvaluation `json:"test,omitempty"`
	// TestError says why the fix was not tested.
	TestError string `json:"test_error,omitempty"`
	// TestPending is true until the test has ended or was skipped.
	TestPending bool `json:"test_pending,omitempty"`
}
