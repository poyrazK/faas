package api

import "time"

type ProjectReleaseImpactEvidence string

const (
	ProjectReleaseImpactComplete      ProjectReleaseImpactEvidence = "complete"
	ProjectReleaseImpactPartial       ProjectReleaseImpactEvidence = "partial"
	ProjectReleaseImpactUnavailable   ProjectReleaseImpactEvidence = "unavailable"
	ProjectReleaseImpactNotApplicable ProjectReleaseImpactEvidence = "not_applicable"
)

// ProjectReleaseActivationImpact reports observed findings on the existing
// workload changes. Workload app IDs refer to rows in the same comparison.
type ProjectReleaseActivationImpact struct {
	Coverage     ProjectReleaseImpactEvidence   `json:"coverage"`
	FindingCount int                            `json:"finding_count"`
	Workloads    []ProjectReleaseImpactWorkload `json:"workloads"`
}

type ProjectReleaseImpactWorkload struct {
	AppID             string                               `json:"app_id"`
	Coverage          ProjectReleaseImpactCoverage         `json:"coverage"`
	APIBreakingCount  int                                  `json:"api_breaking_count"`
	APIBreaking       []ProjectReleaseImpactBreakingChange `json:"api_breaking,omitempty"`
	PostgresSwitches  []ProjectReleaseImpactPostgresSwitch `json:"postgres_switches,omitempty"`
	ReleaseTaskStatus ReleaseDiffDatabaseRunStatus         `json:"release_task_status,omitempty"`
}

type ProjectReleaseImpactCoverage struct {
	APIContract       ProjectReleaseImpactEvidence `json:"api_contract"`
	RuntimePostgres   ProjectReleaseImpactEvidence `json:"runtime_postgres"`
	MigrationPostgres ProjectReleaseImpactEvidence `json:"migration_postgres"`
	ReleaseTask       ProjectReleaseImpactEvidence `json:"release_task"`
}

type ProjectReleaseImpactBreakingChange struct {
	Kind   string `json:"kind"`
	Method string `json:"method,omitempty"`
	Path   string `json:"path,omitempty"`
}

type ProjectReleaseImpactPostgresSwitch struct {
	Scope string                 `json:"scope"`
	Key   string                 `json:"key"`
	From  ReleaseDiffPostgresRef `json:"from"`
	To    ReleaseDiffPostgresRef `json:"to"`
}

// ProjectReleaseImpactTimeline reviews the target and intervening activations
// in descending order. A continuation page contains intervening events only.
type ProjectReleaseImpactTimeline struct {
	BaselineMembership    ProjectReleaseImpactEvidence             `json:"baseline_membership"`
	Items                 []ProjectReleaseImpactTimelineTransition `json:"items"`
	NextBefore            string                                   `json:"next_before,omitempty"`
	FlagPublications      *ProjectReleaseFlagPublicationPage       `json:"flag_publications,omitempty"`
	GatewayEdits          *ProjectReleaseGatewayEditPage           `json:"gateway_edits,omitempty"`
	ConfigPublications    *ProjectReleaseConfigPublicationPage     `json:"config_publications,omitempty"`
	SealedVariableChanges *ProjectReleaseSealedVariableChangePage  `json:"sealed_variable_changes,omitempty"`
}

// ProjectReleaseImpactTimelineTransition compares an activation with the graph
// it replaced. Restored workloads are relative to the selected timeline baseline.
type ProjectReleaseImpactTimelineTransition struct {
	Activation        ProjectReleaseActivation                   `json:"activation"`
	Membership        ProjectReleaseImpactEvidence               `json:"membership"`
	Workloads         []ProjectReleaseActivationChange           `json:"workloads"`
	RestoredWorkloads []ProjectReleaseActivationRestoredWorkload `json:"restored_workloads,omitempty"`
	Impact            *ProjectReleaseActivationImpact            `json:"impact"`
}

// ProjectReleaseFlagPublicationPage describes recorded flag publications
// between the selected activations in descending environment version order.
type ProjectReleaseFlagPublicationPage struct {
	Coverage   ProjectReleaseImpactEvidence    `json:"coverage"`
	Items      []ProjectReleaseFlagPublication `json:"items"`
	NextBefore int64                           `json:"next_before,omitempty"`
}

type ProjectReleaseFlagPublication struct {
	Version      int64                   `json:"version"`
	PublishedAt  time.Time               `json:"published_at"`
	RestoredFrom int64                   `json:"restored_from,omitempty"`
	Diff         ReleaseDiffFeatureFlags `json:"diff"`
}

// ProjectReleaseGatewayEditPage contains retained app-owned rule mutations.
type ProjectReleaseGatewayEditPage struct {
	Coverage        ProjectReleaseImpactEvidence     `json:"coverage"`
	Items           []ProjectReleaseGatewayEdit      `json:"items"`
	NextBefore      string                           `json:"next_before,omitempty"`
	RetentionCutoff *time.Time                       `json:"retention_cutoff,omitempty"`
	PolicyBatches   []ProjectReleaseGatewayEditBatch `json:"policy_batches,omitempty"`
}

type ProjectReleaseGatewayEdit struct {
	ID            string                        `json:"id"`
	AppID         string                        `json:"app_id"`
	AppSlug       string                        `json:"app_slug"`
	RuleID        string                        `json:"rule_id"`
	Operation     string                        `json:"operation"`
	RecordedAt    time.Time                     `json:"recorded_at"`
	PolicyBatchID string                        `json:"policy_batch_id,omitempty"`
	Rollout       *ProjectReleaseGatewayRollout `json:"rollout,omitempty"`
}

type ProjectReleaseGatewayRolloutStatus string

const (
	ProjectReleaseGatewayRolloutObserved    ProjectReleaseGatewayRolloutStatus = "observed"
	ProjectReleaseGatewayRolloutUnavailable ProjectReleaseGatewayRolloutStatus = "unavailable"
)

// ProjectReleaseGatewayRollout summarizes fresh replay progress for one saved
// edit across the gateways registered to serve traffic at observation time.
type ProjectReleaseGatewayRollout struct {
	Status     ProjectReleaseGatewayRolloutStatus `json:"status"`
	ObservedAt *time.Time                         `json:"observed_at,omitempty"`
	Serving    int                                `json:"serving"`
	CaughtUp   int                                `json:"caught_up"`
	Behind     int                                `json:"behind"`
	Unknown    int                                `json:"unknown"`
}

// ProjectReleaseGatewayEditBatch is the net policy change committed in one
// transaction for an app. Old or pruned rule-set versions leave the diff unavailable.
type ProjectReleaseGatewayEditBatch struct {
	ID            string                 `json:"id"`
	AppID         string                 `json:"app_id"`
	BeforeVersion int                    `json:"before_version,omitempty"`
	AfterVersion  int                    `json:"after_version"`
	Diff          ReleaseDiffRoutePolicy `json:"diff"`
}
