package api

import (
	"fmt"
	"strings"
	"time"
)

// IssueImpactSummaryWindow is the fixed window used for list-level triage
// summaries. Detailed issue views can still request a plan-bounded window.
const IssueImpactSummaryWindow = 24 * time.Hour

// IssueImpactAlertWindow is the fixed rolling window used by impact alerts.
const IssueImpactAlertWindow = 24 * time.Hour

// IssueOwnershipRulesMax is the number of ordered routing rules an app may
// configure. Rules are evaluated only when a new issue group is created.
const IssueOwnershipRulesMax = 50

// IssueEvent is the instrumentation envelope. Identity and deployment fields
// are resolved from the ingest credential, never accepted from this body.
type IssueEvent struct {
	Breadcrumbs           []IssueBreadcrumb         `json:"breadcrumbs,omitempty"`
	BreadcrumbsDropped    int                       `json:"breadcrumbs_dropped,omitempty"`
	Tags                  map[string]string         `json:"tags,omitempty"`
	SymbolicationStrategy string                    `json:"symbolication_strategy,omitempty"`
	Symbolication         *IssueSymbolicationResult `json:"symbolication,omitempty"`
	Causes                []IssueCause              `json:"causes,omitempty"`
	CausesIncomplete      bool                      `json:"causes_incomplete,omitempty"`
	EventID               string                    `json:"event_id"`
	OccurredAt            time.Time                 `json:"occurred_at"`
	ExceptionType         string                    `json:"exception_type"`
	Message               string                    `json:"message"`
	StackTrace            string                    `json:"stack_trace,omitempty"`
	Frames                []IssueFrame              `json:"frames,omitempty"`
	FingerprintOverride   string                    `json:"fingerprint_override,omitempty"`
	GroupingStrategy      string                    `json:"grouping_strategy,omitempty"`
	FrameOrder            string                    `json:"frame_order,omitempty"`
	ErrorCode             string                    `json:"error_code,omitempty"`
	TraceID               string                    `json:"trace_id,omitempty"`
	SpanID                string                    `json:"span_id,omitempty"`
	RequestID             string                    `json:"request_id,omitempty"`
	InvocationID          string                    `json:"invocation_id,omitempty"`
	Route                 string                    `json:"route,omitempty"`
	HTTPStatus            int                       `json:"http_status,omitempty"`
	SourceKind            string                    `json:"source_kind,omitempty"`
	Redactions            []string                  `json:"redactions,omitempty"`
	// Browser is set only on events a page reported with a browser key.
	Browser *IssueBrowserContext `json:"browser,omitempty"`
}

// IssueCause describes one linear cause, ordered from immediate to deepest.
type IssueCause struct {
	ExceptionType string       `json:"exception_type"`
	Message       string       `json:"message"`
	ErrorCode     string       `json:"error_code,omitempty"`
	Frames        []IssueFrame `json:"frames,omitempty"`
	FrameOrder    string       `json:"frame_order,omitempty"`
}

type IssueFrame struct {
	Column   int    `json:"column,omitempty"`
	File     string `json:"file"`
	Function string `json:"function"`
	Line     int    `json:"line,omitempty"`
	InApp    bool   `json:"in_app"`
}

// IssueUpstreamErrorClass is the gateway's error class for a 502, 503 or 504
// the app itself returned: typically its own proxy or client could not reach
// a service it calls, so it is not a crash in the app's code (r119). The
// app_errors error_class CHECK already allows it.
const IssueUpstreamErrorClass = "upstream_5xx"

type Issue struct {
	SplitSourceIssueID       string              `json:"split_source_issue_id,omitempty"`
	ID                       string              `json:"id"`
	AppID                    string              `json:"app_id"`
	Environment              string              `json:"environment"`
	Fingerprint              string              `json:"fingerprint"`
	GroupingVersion          int                 `json:"grouping_version"`
	Title                    string              `json:"title"`
	State                    string              `json:"state"`
	AssigneeTeamID           string              `json:"assignee_team_id,omitempty"`
	AssigneeAccountID        string              `json:"assignee_account_id,omitempty"`
	FirstSeenAt              time.Time           `json:"first_seen_at"`
	LastSeenAt               time.Time           `json:"last_seen_at"`
	EventCount               int64               `json:"event_count"`
	RegressionCount          int64               `json:"regression_count"`
	Impact24h                *IssueImpactSummary `json:"impact_24h,omitempty"`
	ResolvedAt               *time.Time          `json:"resolved_at,omitempty"`
	FixedDeploymentCreatedAt *time.Time          `json:"fixed_deployment_created_at,omitempty"`
	FixedDeploymentID        string              `json:"fixed_deployment_id,omitempty"`
	IgnoredUntil             *time.Time          `json:"ignored_until,omitempty"`
}

// IssueImpactSummary reports verified and unattributed retained occurrences
// in the standard 24-hour inbox window.
type IssueImpactSummary struct {
	IdentifiedCustomers int64 `json:"identified_customers"`
	// IdentifiedUsers counts the distinct end users of verified customers,
	// known by the digest of a JWT rule's sub (ADR-20261209093623). It
	// counts only occurrences whose request was audited.
	IdentifiedUsers    int64 `json:"identified_users,omitempty"`
	ObservedEvents     int64 `json:"observed_events"`
	UnattributedEvents int64 `json:"unattributed_events"`
	// UnknownHTTPBatches is the number of legacy HTTP records whose original
	// folded weight was not stored. ObservedEvents is then a lower bound.
	UnknownHTTPBatches int64 `json:"unknown_http_batches,omitempty"`
}

// IssueImpactAlertPolicy configures one app-level alert for the first point in
// the rolling window where verified distinct customer impact reaches a threshold.
type IssueImpactAlertPolicy struct {
	Enabled          bool  `json:"enabled"`
	MinimumCustomers int64 `json:"minimum_customers"`
	WindowSeconds    int64 `json:"window_seconds"`
}

type UpdateIssueImpactAlertPolicyRequest struct {
	// Zero disables customer-impact alerts; positive values enable the policy.
	MinimumCustomers int64 `json:"minimum_customers"`
}

// IssueOwnershipRule applies when every populated matcher equals the incoming
// event. The first matching rule assigns a newly-created issue to an account or team.
type IssueOwnershipRule struct {
	SourcePathPrefix  string `json:"source_path_prefix,omitempty"`
	Tag               string `json:"tag,omitempty"`
	ExceptionType     string `json:"exception_type,omitempty"`
	SourceKind        string `json:"source_kind,omitempty"`
	RoutePrefix       string `json:"route_prefix,omitempty"`
	AssigneeAccountID string `json:"assignee_account_id,omitempty"`
	AssigneeTeamID    string `json:"assignee_team_id,omitempty"`
}

// IssueOwnershipRules is the complete, ordered app-level routing policy.
type IssueOwnershipRules struct {
	Rules []IssueOwnershipRule `json:"rules"`
}

func validIssueSourceKind(kind string) bool {
	switch kind {
	case "exception", "http", "runtime", "worker", IssueSourceBrowser:
		return true
	}
	return false
}

// NormalizeIssueOwnershipRules validates a replacement routing policy and
// canonicalizes account UUIDs and surrounding whitespace before persistence.
func NormalizeIssueOwnershipRules(rules []IssueOwnershipRule) ([]IssueOwnershipRule, error) {
	if len(rules) > IssueOwnershipRulesMax {
		return nil, fmt.Errorf("rules may contain at most %d entries", IssueOwnershipRulesMax)
	}
	out := make([]IssueOwnershipRule, len(rules))
	for i, rule := range rules {
		rule.ExceptionType = strings.TrimSpace(rule.ExceptionType)
		rule.SourceKind = strings.TrimSpace(rule.SourceKind)
		rule.RoutePrefix = strings.TrimSpace(rule.RoutePrefix)
		if rule.ExceptionType == "" && rule.SourceKind == "" && rule.RoutePrefix == "" && rule.SourcePathPrefix == "" && rule.Tag == "" {
			return nil, fmt.Errorf("rules[%d] must include at least one matcher", i)
		}
		if len(rule.ExceptionType) > IssueMaxTypeBytes {
			return nil, fmt.Errorf("rules[%d].exception_type exceeds %d bytes", i, IssueMaxTypeBytes)
		}
		if rule.SourceKind != "" && !validIssueSourceKind(rule.SourceKind) {
			return nil, fmt.Errorf("rules[%d].source_kind must be exception, http, runtime, worker, or browser", i)
		}
		if rule.RoutePrefix != "" && (len(rule.RoutePrefix) > IssueMaxTypeBytes || !strings.HasPrefix(rule.RoutePrefix, "/") || strings.ContainsAny(rule.RoutePrefix, "?#")) {
			return nil, fmt.Errorf("rules[%d].route_prefix must be a path prefix starting with / and contain no query or fragment", i)
		}
		if rule.SourcePathPrefix != "" {
			prefix, err := NormalizeIssueSourcePathPrefix(rule.SourcePathPrefix)
			if err != nil {
				return nil, fmt.Errorf("rules[%d]: %w", i, err)
			}
			rule.SourcePathPrefix = prefix
		}
		if _, err := ParseIssueTagFilter(rule.Tag); err != nil {
			return nil, fmt.Errorf("rules[%d]: %w", i, err)
		}
		account, team, err := NormalizeIssueAssignment(rule.AssigneeAccountID, rule.AssigneeTeamID)
		if err != nil || account == "" && team == "" {
			return nil, fmt.Errorf("rules[%d] require exactly one account or team UUID", i)
		}
		rule.AssigneeAccountID, rule.AssigneeTeamID = account, team
		out[i] = rule
	}
	return out, nil
}

type IssueOccurrence struct {
	ID                   string `json:"id"`
	OriginalIssueID      string `json:"original_issue_id,omitempty"`
	OccurrenceCount      int64  `json:"occurrence_count"`
	OccurrenceCountExact bool   `json:"occurrence_count_exact"`
	IssueEvent
	DeploymentID             string                    `json:"deployment_id"`
	ReceivedAt               time.Time                 `json:"received_at"`
	VerifiedConsumerID       string                    `json:"verified_consumer_id,omitempty"`
	VerifiedPlatformTenantID string                    `json:"verified_platform_tenant_id,omitempty"`
	DebugRequestID           string                    `json:"debug_request_id,omitempty"`
	Attribution              string                    `json:"attribution"`
	GroupingExplanation      *IssueGroupingExplanation `json:"grouping_explanation,omitempty"`
	// RuntimeLogs are the instance's last log lines before a runtime failure
	// (ADR-20261215205834). Only occurrence detail carries them; webhooks,
	// Slack and email never do.
	RuntimeLogs *IssueRuntimeLogs `json:"runtime_logs,omitempty"`
}

// Runtime log evidence states.
const (
	IssueRuntimeLogsPending  = "pending"
	IssueRuntimeLogsAttached = "attached"
	IssueRuntimeLogsNone     = "none"
)

// IssueRuntimeLogs is a runtime occurrence's log evidence: pending until the
// archive is read, then attached with lines, or none when nothing was
// archived in time.
type IssueRuntimeLogs struct {
	Status string                `json:"status"`
	Lines  []IssueRuntimeLogLine `json:"lines"`
}

// IssueRuntimeLogLine is one redacted line, oldest first.
type IssueRuntimeLogLine struct {
	At     time.Time `json:"at"`
	Stream string    `json:"stream"`
	Line   string    `json:"line"`
}

// IssueGroupingFrame is canonical evidence selected from an occurrence's frames.
// FrameIndex is zero-based. Line numbers never participate in identity.
type IssueGroupingFrame struct {
	FrameIndex int    `json:"frame_index"`
	File       string `json:"file"`
	Function   string `json:"function"`
}

// IssueGroupingExplanation is returned only when the selected sanitized evidence
// reproduces the saved issue fingerprint under its saved grouping version.
type IssueGroupingExplanation struct {
	CauseIndex         *int                 `json:"cause_index,omitempty"`
	GroupingVersion    int                  `json:"grouping_version"`
	Strategy           string               `json:"strategy"`
	Basis              string               `json:"basis"`
	SourceKind         string               `json:"source_kind"`
	ExceptionType      string               `json:"exception_type"`
	Frames             []IssueGroupingFrame `json:"frames,omitempty"`
	Route              string               `json:"route,omitempty"`
	HTTPStatus         int                  `json:"http_status,omitempty"`
	DiscriminatorKind  string               `json:"discriminator_kind"`
	DiscriminatorValue string               `json:"discriminator_value,omitempty"`
}

type IssueRelease struct {
	DeploymentID string    `json:"deployment_id"`
	CommitSHA    string    `json:"commit_sha,omitempty"`
	ImageDigest  string    `json:"image_digest,omitempty"`
	EventCount   int64     `json:"event_count"`
	FirstSeenAt  time.Time `json:"first_seen_at"`
	LastSeenAt   time.Time `json:"last_seen_at"`
}

type IssueActivity struct {
	ID              string            `json:"id"`
	OriginalIssueID string            `json:"original_issue_id,omitempty"`
	Action          string            `json:"action"`
	ActorAccountID  string            `json:"actor_account_id,omitempty"`
	CreatedAt       time.Time         `json:"created_at"`
	Details         map[string]string `json:"details"`
}

type IssueImpact struct {
	WindowStart         time.Time `json:"window_start"`
	WindowEnd           time.Time `json:"window_end"`
	IdentifiedCustomers int64     `json:"identified_customers"`
	IdentifiedUsers     int64     `json:"identified_users,omitempty"`
	ObservedEvents      int64     `json:"observed_events"`
	UnattributedEvents  int64     `json:"unattributed_events"`
	UnknownHTTPBatches  int64     `json:"unknown_http_batches,omitempty"`
	Coverage            string    `json:"coverage"`
}

type IssueDetail struct {
	SplitRules []IssueSplitRule `json:"split_rules,omitempty"`
	// Routes counts the window's retained occurrences per route, busiest
	// first, at most IssueRoutesMax. HTTP issues span every route that
	// returned their status.
	Routes             []IssueRouteCount `json:"routes,omitempty"`
	Issue              Issue             `json:"issue"`
	GroupMembers       []Issue           `json:"group_members,omitempty"`
	Events             []IssueOccurrence `json:"events"`
	Releases           []IssueRelease    `json:"releases"`
	Activity           []IssueActivity   `json:"activity"`
	Impact             IssueImpact       `json:"impact"`
	NextReleaseCursor  string            `json:"next_release_cursor,omitempty"`
	NextActivityCursor string            `json:"next_activity_cursor,omitempty"`
	NextEventCursor    string            `json:"next_event_cursor,omitempty"`
}

// IssueRouteCount is one route's share of an issue's occurrences.
type IssueRouteCount struct {
	Route  string `json:"route"`
	Events int64  `json:"events"`
}

// IssueRoutesMax bounds the routes an issue detail lists.
const IssueRoutesMax = 20

type ListIssuesResponse struct {
	Items      []Issue `json:"items"`
	NextCursor string  `json:"next_cursor,omitempty"`
	// AutomaticCapture is absent where the account cannot use it.
	AutomaticCapture *IssueAutomaticCapture `json:"automatic_capture,omitempty"`
}

// IssueAutomaticCapture is the app's issue_capture setting beside its issues
// (ADR-20261223211542).
type IssueAutomaticCapture struct {
	// Setting is auto or off; empty means the owner never chose, which is off.
	Setting string `json:"setting,omitempty"`
	// Suggested is true when nobody chose and this page has an open HTTP 5xx
	// issue, whose exception and stack trace capture could have recorded.
	Suggested bool `json:"suggested"`
}

type IssueEventResponse struct {
	IssueID   string `json:"issue_id"`
	EventID   string `json:"event_id"`
	Duplicate bool   `json:"duplicate"`
	Regressed bool   `json:"regressed"`
	// AttachedToException: a gateway HTTP record for a request the app
	// already reported as an exception; it joined that issue and opened no
	// HTTP issue. Never set on the public ingest API.
	AttachedToException bool `json:"-"`
}

type IssueActionRequest struct {
	Action            string     `json:"action"`
	TargetIssueID     string     `json:"target_issue_id,omitempty"`
	MemberIssueID     string     `json:"member_issue_id,omitempty"`
	AssigneeAccountID string     `json:"assignee_account_id,omitempty"`
	AssigneeTeamID    string     `json:"assignee_team_id,omitempty"`
	FixedDeploymentID string     `json:"fixed_deployment_id,omitempty"`
	IgnoredUntil      *time.Time `json:"ignored_until,omitempty"`
}

type CreateIssueIngestTokenRequest struct {
	DeploymentID string    `json:"deployment_id"`
	Environment  string    `json:"environment,omitempty"`
	Name         string    `json:"name"`
	ExpiresAt    time.Time `json:"expires_at"`
}

type IssueIngestToken struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	AppID        string     `json:"app_id"`
	DeploymentID string     `json:"deployment_id"`
	Environment  string     `json:"environment"`
	ExpiresAt    time.Time  `json:"expires_at"`
	RevokedAt    *time.Time `json:"revoked_at,omitempty"`
	Token        string     `json:"token,omitempty"` // returned once, only at creation
}

type ListIssueIngestTokensResponse struct {
	Items []IssueIngestToken `json:"items"`
}

// IssueSplitMatcher compares every populated field to sanitized stored evidence.
// Empty fields are wildcards; at least one field is required.
type IssueSplitMatcher struct {
	ExceptionType string `json:"exception_type,omitempty"`
	ErrorCode     string `json:"error_code,omitempty"`
	Route         string `json:"route,omitempty"`
	SourceKind    string `json:"source_kind,omitempty"`
}

func (m IssueSplitMatcher) Validate() error {
	if m.ExceptionType == "" && m.ErrorCode == "" && m.Route == "" && m.SourceKind == "" {
		return fmt.Errorf("at least one split matcher is required")
	}
	for _, value := range []string{m.ExceptionType, m.ErrorCode, m.Route} {
		if len(value) > IssueMaxTypeBytes {
			return fmt.Errorf("split matcher exceeds %d bytes", IssueMaxTypeBytes)
		}
	}
	if m.SourceKind != "" && !validIssueSourceKind(m.SourceKind) {
		return fmt.Errorf("source_kind must be exception, http, runtime, worker, or browser")
	}
	return nil
}

// IssueSplitPreview accounts only for one original identity, never its siblings.
type IssueSplitPreview struct {
	EligibleEventCount           int64             `json:"eligible_event_count"`
	ShadowedEventCount           int64             `json:"shadowed_event_count"`
	EligibleEventIDs             []string          `json:"eligible_event_ids"`
	ApplicationStatus            string            `json:"application_status"`
	ExistingRuleID               string            `json:"existing_rule_id,omitempty"`
	ExistingTargetIssueID        string            `json:"existing_target_issue_id,omitempty"`
	OriginalIssueID              string            `json:"original_issue_id"`
	CanonicalIssueID             string            `json:"canonical_issue_id"`
	Matcher                      IssueSplitMatcher `json:"matcher"`
	LifetimeEventCount           int64             `json:"lifetime_event_count"`
	RetainedEventCount           int64             `json:"retained_event_count"`
	MatchingEventCount           int64             `json:"matching_event_count"`
	NonmatchingEventCount        int64             `json:"nonmatching_event_count"`
	UnavailableHistoryEventCount int64             `json:"unavailable_history_event_count"`
	MatchingEventIDs             []string          `json:"matching_event_ids"`
}

// IssueSplitRule is immutable except for its enabled state. Lower priority wins.
type IssueSplitRule struct {
	ID                           string            `json:"id"`
	SourceIssueID                string            `json:"source_issue_id"`
	TargetIssueID                string            `json:"target_issue_id"`
	Priority                     int               `json:"priority"`
	Matcher                      IssueSplitMatcher `json:"matcher"`
	Enabled                      bool              `json:"enabled"`
	InitialMovedEventCount       int64             `json:"initial_moved_event_count"`
	UnavailableHistoryEventCount int64             `json:"unavailable_history_event_count"`
	CreatedAt                    time.Time         `json:"created_at"`
	UpdatedAt                    time.Time         `json:"updated_at"`
}

// IssueSplitRuleUndoRequest binds undo to the reviewed canonical destination.
type IssueSplitRuleUndoRequest struct {
	CanonicalSourceIssueID string `json:"canonical_source_issue_id"`
}

type IssueSplitRuleUpdate struct {
	Enabled bool `json:"enabled"`
}
