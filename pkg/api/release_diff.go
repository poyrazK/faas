package api

import (
	"context"
	"net/http"
	"net/url"
)

// Release diff change kinds (ADR-20261021101117).
const (
	ReleaseDiffAdded   = "added"
	ReleaseDiffRemoved = "removed"
	ReleaseDiffChanged = "changed"
)

// ReleaseDiff is what changed between two releases of one app. It never
// carries variable values, secret fingerprints or SBOM files.
type ReleaseDiff struct {
	App              string                       `json:"app"`
	From             *ReleaseDiffSide             `json:"from,omitempty"`
	To               ReleaseDiffSide              `json:"to"`
	Baseline         *ReleaseDiffBaseline         `json:"baseline,omitempty"`
	RetainedBaseline *ReleaseDiffRetainedBaseline `json:"retained_baseline,omitempty"`
	// Summary is one line, such as "new code, 2 config keys, 5 packages".
	Summary      string                   `json:"summary"`
	Code         ReleaseDiffCode          `json:"code"`
	Config       ReleaseDiffConfig        `json:"config"`
	Dependencies ReleaseDiffDependencies  `json:"dependencies"`
	Runtime      []ReleaseDiffField       `json:"runtime"`
	Database     ReleaseDiffDatabase      `json:"database"`
	Bindings     *ReleaseDiffBindings     `json:"bindings,omitempty"`
	APIContract  *ReleaseDiffAPIContract  `json:"api_contract,omitempty"`
	RoutePolicy  *ReleaseDiffRoutePolicy  `json:"route_policy,omitempty"`
	FeatureFlags *ReleaseDiffFeatureFlags `json:"feature_flags,omitempty"`
}

const (
	ReleaseDiffFeatureFlagsComplete    = "complete"
	ReleaseDiffFeatureFlagsUnavailable = "unavailable"
	ReleaseDiffFeatureFlagChangesMax   = FlagsMaxPerEnvironment
)

// ReleaseDiffFeatureFlags describes the published project environment flag
// bundles recorded at the selected comparison boundaries.
type ReleaseDiffFeatureFlags struct {
	Status                     string                         `json:"status"`
	Baseline                   ReleaseDiffFeatureFlagEvidence `json:"baseline"`
	Target                     ReleaseDiffFeatureFlagEvidence `json:"target"`
	Changes                    []ReleaseDiffFeatureFlagChange `json:"changes"`
	ChangeCount                int                            `json:"change_count"`
	EnvironmentSettingsChanged bool                           `json:"environment_settings_changed,omitempty"`
	Truncated                  bool                           `json:"truncated,omitempty"`
}

type ReleaseDiffFeatureFlagEvidence struct {
	Version    *int64 `json:"version,omitempty"`
	CapturedAt string `json:"captured_at,omitempty"`
}

type ReleaseDiffFeatureFlagChange struct {
	Key           string                   `json:"key"`
	Change        string                   `json:"change"`
	ChangedFields []string                 `json:"changed_fields,omitempty"`
	Before        *ReleaseDiffFeatureFlag  `json:"before,omitempty"`
	After         *ReleaseDiffFeatureFlag  `json:"after,omitempty"`
	Rollouts      []ReleaseDiffFlagRollout `json:"rollouts,omitempty"`
}

type ReleaseDiffFeatureFlag struct {
	Type           string `json:"type"`
	Enabled        bool   `json:"enabled"`
	Killed         bool   `json:"killed"`
	BooleanDefault *bool  `json:"boolean_default,omitempty"`
}

type ReleaseDiffFlagRollout struct {
	BaselineRule        int `json:"baseline_rule"`
	TargetRule          int `json:"target_rule"`
	BaselineBasisPoints int `json:"baseline_basis_points"`
	TargetBasisPoints   int `json:"target_basis_points"`
}

const (
	ReleaseDiffRoutePolicyComplete    = "complete"
	ReleaseDiffRoutePolicyPartial     = "partial"
	ReleaseDiffRoutePolicyUnavailable = "unavailable"
	ReleaseDiffRoutePolicyChangesMax  = 100
)

// ReleaseDiffRoutePolicy compares the app-owned edge rules captured for the pair.
type ReleaseDiffRoutePolicy struct {
	Status       string                         `json:"status"`
	Baseline     ReleaseDiffRoutePolicyEvidence `json:"baseline"`
	Target       ReleaseDiffRoutePolicyEvidence `json:"target"`
	Changes      []ReleaseDiffRoutePolicyChange `json:"changes"`
	ChangeCount  int                            `json:"change_count"`
	UnknownCount int                            `json:"unknown_count"`
	Truncated    bool                           `json:"truncated,omitempty"`
}

type ReleaseDiffRoutePolicyEvidence struct {
	CapturedAt string `json:"captured_at,omitempty"`
}

type ReleaseDiffRoutePolicyChange struct {
	RuleID        string                `json:"rule_id"`
	Change        string                `json:"change"`
	ChangedFields []string              `json:"changed_fields,omitempty"`
	Before        *ReleaseDiffRouteRule `json:"before,omitempty"`
	After         *ReleaseDiffRouteRule `json:"after,omitempty"`
}

// ReleaseDiffRouteRule is the shareable projection of a captured edge rule.
type ReleaseDiffRouteRule struct {
	Kind                 string   `json:"kind"`
	MatchPath            string   `json:"match_path,omitempty"`
	MatchMethods         []string `json:"match_methods,omitempty"`
	HostScoped           bool     `json:"host_scoped"`
	HeaderConditionCount int      `json:"header_condition_count"`
	Priority             int      `json:"priority"`
	Enabled              bool     `json:"enabled"`
	ValidationMode       string   `json:"validation_mode,omitempty"`
	RequestsPerSecond    *float64 `json:"requests_per_second,omitempty"`
}

const (
	ReleaseDiffContractComplete    = "complete"
	ReleaseDiffContractPartial     = "partial"
	ReleaseDiffContractUnavailable = "unavailable"
	ReleaseDiffContractDocument    = "deployment_document"
	ReleaseDiffContractSnapshot    = "deployment_snapshot"
	ReleaseDiffContractFindingsMax = 100
)

// ReleaseDiffAPIContract describes the recorded HTTP contracts for the exact
// release pair. Counts cover all findings within the supported comparison.
type ReleaseDiffAPIContract struct {
	Status        string                       `json:"status"`
	RequestStatus string                       `json:"request_status"`
	Baseline      ReleaseDiffContractEvidence  `json:"baseline"`
	Target        ReleaseDiffContractEvidence  `json:"target"`
	Breaking      []ReleaseDiffContractFinding `json:"breaking"`
	Additions     []ReleaseDiffContractFinding `json:"additions"`
	Unknowns      []ReleaseDiffContractFinding `json:"unknowns"`
	BreakingCount int                          `json:"breaking_count"`
	AdditionCount int                          `json:"addition_count"`
	UnknownCount  int                          `json:"unknown_count"`
	Truncated     bool                         `json:"truncated,omitempty"`
}

type ReleaseDiffContractEvidence struct {
	Source         string `json:"source"`
	DocumentSource string `json:"document_source,omitempty"`
	CapturedAt     string `json:"captured_at,omitempty"`
}

type ReleaseDiffContractFinding struct {
	Kind           string `json:"kind"`
	Path           string `json:"path,omitempty"`
	Method         string `json:"method,omitempty"`
	ResponseStatus string `json:"response_status,omitempty"`
	MediaType      string `json:"media_type,omitempty"`
	Location       string `json:"location,omitempty"`
	Side           string `json:"side,omitempty"`
	Before         any    `json:"before,omitempty"`
	After          any    `json:"after,omitempty"`
}

// AuthenticationWeakened reports a confirmed weakening of declared authentication.
func (f ReleaseDiffContractFinding) AuthenticationWeakened() bool {
	return f.Kind == "anonymous_access_added" || f.Kind == "security_requirements_weakened"
}

// ReleaseDiffBindings reports managed PostgreSQL inputs for the main workload
// and the release command separately.
type ReleaseDiffBindings struct {
	Runtime   ReleaseDiffPostgresBindings `json:"runtime"`
	Migration ReleaseDiffPostgresBindings `json:"migration"`
}

// ReleaseDiffPostgresBindings retains observed rows even when one side has
// no evidence, so a historical database remains visible.
type ReleaseDiffPostgresBindings struct {
	FromKnown bool                        `json:"from_known"`
	ToKnown   bool                        `json:"to_known"`
	Items     []ReleaseDiffPostgresChange `json:"items"`
}

type ReleaseDiffPostgresChange struct {
	Key              string                  `json:"key"`
	Change           string                  `json:"change"`
	From             *ReleaseDiffPostgresRef `json:"from,omitempty"`
	To               *ReleaseDiffPostgresRef `json:"to,omitempty"`
	DatabaseChanged  bool                    `json:"database_changed,omitempty"`
	AccessChanged    bool                    `json:"access_changed,omitempty"`
	CredentialChange string                  `json:"credential_change,omitempty"`
}

type ReleaseDiffPostgresRef struct {
	DatabaseID   string `json:"database_id"`
	DatabaseName string `json:"database_name,omitempty"`
	Access       string `json:"access"`
}

type ReleaseDiffBaselineSource string

const (
	ReleaseDiffExplicitPair                ReleaseDiffBaselineSource = "explicit_pair"
	ReleaseDiffRecordedAtFirstTraffic      ReleaseDiffBaselineSource = "recorded_at_first_traffic"
	ReleaseDiffRecordedAtProjectActivation ReleaseDiffBaselineSource = "recorded_at_project_activation"
	ReleaseDiffInferredFromHistory         ReleaseDiffBaselineSource = "inferred_from_history"
)

// ReleaseDiffBaseline explains how the comparison pair was chosen.
type ReleaseDiffBaseline struct {
	Source            ReleaseDiffBaselineSource     `json:"source"`
	RecordedAt        string                        `json:"recorded_at,omitempty"`
	ServingBefore     []ReleaseDiffServingRelease   `json:"serving_before,omitempty"`
	ProjectActivation *ReleaseDiffProjectActivation `json:"project_activation,omitempty"`
	// Internal proof that the first publication sent all traffic to the target.
	EnteredAtFullTraffic bool `json:"-"`
}

// ReleaseDiffProjectActivation identifies a committed switch of the default
// project graph for a workload. PreviousDeploymentID comes from that graph's
// prior member. Before the first graph, weighted routes are in ServingBefore.
type ReleaseDiffProjectActivation struct {
	ID                   string `json:"id"`
	ReleaseID            string `json:"release_id"`
	Environment          string `json:"environment"`
	PreviousReleaseID    string `json:"previous_release_id,omitempty"`
	PreviousDeploymentID string `json:"previous_deployment_id,omitempty"`
	PreviousActivationID string `json:"previous_activation_id,omitempty"`
}

// Recorded reports whether a serving change established this baseline.
func (b *ReleaseDiffBaseline) Recorded() bool {
	return b != nil && (b.Source == ReleaseDiffRecordedAtFirstTraffic || b.Source == ReleaseDiffRecordedAtProjectActivation)
}

// PriorDeploymentID identifies the recorded baseline when the receipt names
// exactly one previous serving deployment.
func (b ReleaseDiffBaseline) PriorDeploymentID() string {
	if a := b.ProjectActivation; a != nil && a.PreviousDeploymentID != "" {
		return a.PreviousDeploymentID
	}
	if len(b.ServingBefore) == 1 {
		return b.ServingBefore[0].DeploymentID
	}
	return ""
}

// ReleaseDiffRetainedBaseline describes the evidence used after a deployment
// is pruned. From is absent because the historical side is not actionable.
type ReleaseDiffRetainedBaseline struct {
	Release             ReleaseDiffSide `json:"release"`
	RuntimeFields       []string        `json:"runtime_fields"`
	UnavailableSections []string        `json:"unavailable_sections"`
}

// ReleaseDiffServingRelease identifies a release that already held traffic.
type ReleaseDiffServingRelease struct {
	DeploymentID   string `json:"deployment_id"`
	Revision       int    `json:"revision"`
	Scope          string `json:"scope"`
	TrafficPercent int    `json:"traffic_percent"`
}

// ReleaseDiffSide identifies one of the two releases.
type ReleaseDiffSide struct {
	DeploymentID string `json:"deployment_id"`
	Revision     int    `json:"revision,omitempty"`
	CreatedAt    string `json:"created_at"`
	DeployedBy   string `json:"deployed_by,omitempty"`
	Reason       string `json:"reason,omitempty"`
	Tag          string `json:"tag,omitempty"`
	PRNumber     int    `json:"pr_number,omitempty"`
	Commit       string `json:"commit,omitempty"`
}

// ReleaseDiffCode compares the releases' source and image.
type ReleaseDiffCode struct {
	Changed      bool   `json:"changed"`
	FromCommit   string `json:"from_commit,omitempty"`
	ToCommit     string `json:"to_commit,omitempty"`
	CompareURL   string `json:"compare_url,omitempty"`
	ImageChanged bool   `json:"image_changed"`
}

// ReleaseDiffKey is one configuration key that changed.
type ReleaseDiffKey struct {
	Key        string                  `json:"key"`
	Change     string                  `json:"change"`
	FromOrigin ReleaseDiffConfigOrigin `json:"from_origin,omitempty"`
	ToOrigin   ReleaseDiffConfigOrigin `json:"to_origin,omitempty"`
}

type ReleaseDiffConfigOrigin string

const (
	ReleaseDiffAppConfig                ReleaseDiffConfigOrigin = "app"
	ReleaseDiffProjectEnvironmentConfig ReleaseDiffConfigOrigin = "project_environment"
)

type ReleaseDiffConfigEvidenceSource string

const (
	ReleaseDiffConfigRecorded    ReleaseDiffConfigEvidenceSource = "recorded_at_startup"
	ReleaseDiffConfigInferred    ReleaseDiffConfigEvidenceSource = "inferred_from_history"
	ReleaseDiffConfigUnavailable ReleaseDiffConfigEvidenceSource = "unavailable"
)

type ReleaseDiffConfigEvidence struct {
	Source     ReleaseDiffConfigEvidenceSource `json:"source"`
	Scope      string                          `json:"scope"`
	ObservedAt string                          `json:"observed_at,omitempty"`
}

// ReleaseDiffConfig compares the releases' effective startup configuration
// or their retained history. Note explains gaps in comparable evidence.
type ReleaseDiffConfig struct {
	Known        bool                       `json:"known"`
	Note         string                     `json:"note,omitempty"`
	FromEvidence *ReleaseDiffConfigEvidence `json:"from_evidence,omitempty"`
	ToEvidence   *ReleaseDiffConfigEvidence `json:"to_evidence,omitempty"`
	Variables    []ReleaseDiffKey           `json:"variables"`
	Secrets      []ReleaseDiffKey           `json:"secrets"`
}

// ReleaseDiffPackage is one package that changed between the builds.
type ReleaseDiffPackage struct {
	Name string `json:"name"`
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

// ReleaseDiffDependencies compares the builds' SBOMs. Each list holds at
// most ReleaseDiffPackagesMax entries; Truncated reports a cut.
type ReleaseDiffDependencies struct {
	Known     bool                 `json:"known"`
	Note      string               `json:"note,omitempty"`
	Added     []ReleaseDiffPackage `json:"added"`
	Removed   []ReleaseDiffPackage `json:"removed"`
	Changed   []ReleaseDiffPackage `json:"changed"`
	Truncated bool                 `json:"truncated,omitempty"`
}

// ReleaseDiffField is one runtime setting that changed.
type ReleaseDiffField struct {
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// ReleaseDiffDatabase compares the command text and reports the task outcomes
// separately. Changed refers to the command, as in earlier responses.
type ReleaseDiffDatabase struct {
	Changed            bool                    `json:"changed"`
	FromReleaseCommand string                  `json:"from_release_command,omitempty"`
	ToReleaseCommand   string                  `json:"to_release_command,omitempty"`
	FromRun            *ReleaseDiffDatabaseRun `json:"from_run,omitempty"`
	ToRun              *ReleaseDiffDatabaseRun `json:"to_run,omitempty"`
}

type ReleaseDiffDatabaseRunStatus string

const (
	ReleaseDiffRunNotConfigured ReleaseDiffDatabaseRunStatus = "not_configured"
	ReleaseDiffRunPending       ReleaseDiffDatabaseRunStatus = "pending"
	ReleaseDiffRunNotRun        ReleaseDiffDatabaseRunStatus = "not_run"
	ReleaseDiffRunUnavailable   ReleaseDiffDatabaseRunStatus = "unavailable"
	ReleaseDiffRunQueued        ReleaseDiffDatabaseRunStatus = "queued"
	ReleaseDiffRunRestoring     ReleaseDiffDatabaseRunStatus = "restoring"
	ReleaseDiffRunRunning       ReleaseDiffDatabaseRunStatus = "running"
	ReleaseDiffRunSucceeded     ReleaseDiffDatabaseRunStatus = "succeeded"
	ReleaseDiffRunFailed        ReleaseDiffDatabaseRunStatus = "failed"
	ReleaseDiffRunTimedOut      ReleaseDiffDatabaseRunStatus = "timed_out"
	ReleaseDiffRunCancelled     ReleaseDiffDatabaseRunStatus = "cancelled"
)

// ReleaseDiffDatabaseRun describes the control-plane task, including a
// declared command that never started or a run whose evidence is unavailable.
type ReleaseDiffDatabaseRun struct {
	Status     ReleaseDiffDatabaseRunStatus `json:"status"`
	TaskID     string                       `json:"task_id,omitempty"`
	StartedAt  string                       `json:"started_at,omitempty"`
	FinishedAt string                       `json:"finished_at,omitempty"`
}

// GetReleaseDiff compares a release with the one before it, or with
// against when set.
func (c *Client) GetReleaseDiff(ctx context.Context, deploymentID, against string) (ReleaseDiff, error) {
	values := url.Values{}
	if against != "" {
		values.Set("against", against)
	}
	return c.getReleaseDiff(ctx, deploymentID, values)
}

// GetReleaseDiffForActivation selects a committed project activation by
// receipt ID or project release ID.
func (c *Client) GetReleaseDiffForActivation(ctx context.Context, deploymentID, activationID string) (ReleaseDiff, error) {
	return c.getReleaseDiff(ctx, deploymentID, url.Values{"activation": {activationID}})
}

func (c *Client) getReleaseDiff(ctx context.Context, deploymentID string, values url.Values) (ReleaseDiff, error) {
	var out ReleaseDiff
	path := "/v1/deployments/" + url.PathEscape(deploymentID) + "/diff"
	if len(values) != 0 {
		path += "?" + values.Encode()
	}
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}
