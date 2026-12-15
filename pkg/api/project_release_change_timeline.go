package api

import "time"

type ProjectReleaseChangeKind string

const (
	ProjectReleaseChangeActivation     ProjectReleaseChangeKind = "activation"
	ProjectReleaseChangeConfig         ProjectReleaseChangeKind = "config"
	ProjectReleaseChangeFlag           ProjectReleaseChangeKind = "flag"
	ProjectReleaseChangeGateway        ProjectReleaseChangeKind = "gateway"
	ProjectReleaseChangeSealed         ProjectReleaseChangeKind = "sealed"
	ProjectReleaseChangeWorkloadConfig ProjectReleaseChangeKind = "workload_config"
)

func (kind ProjectReleaseChangeKind) Valid() bool {
	switch kind {
	case ProjectReleaseChangeActivation, ProjectReleaseChangeConfig, ProjectReleaseChangeFlag, ProjectReleaseChangeGateway, ProjectReleaseChangeSealed, ProjectReleaseChangeWorkloadConfig:
		return true
	default:
		return false
	}
}

type ProjectReleaseChangeTimeline struct {
	Through                *time.Time                            `json:"through,omitempty"`
	Items                  []ProjectReleaseChangeEvent           `json:"items"`
	Sources                []ProjectReleaseChangeSource          `json:"sources"`
	GatewayPolicies        []ProjectReleaseGatewayEditBatch      `json:"gateway_policies,omitempty"`
	RuntimeConfigAdoption  *ProjectReleaseConfigAdoption         `json:"runtime_config_adoption,omitempty"`
	WorkloadConfig         *ProjectReleaseWorkloadConfigSummary  `json:"workload_config,omitempty"`
	WorkloadConfigAdoption *ProjectReleaseWorkloadConfigAdoption `json:"workload_config_adoption,omitempty"`
	EffectiveConfig        *ProjectReleaseEffectiveConfigSummary `json:"effective_config,omitempty"`
	NextBefore             string                                `json:"next_before,omitempty"`
}

type ProjectReleaseChangeSource struct {
	Kind          ProjectReleaseChangeKind     `json:"kind"`
	Coverage      ProjectReleaseImpactEvidence `json:"coverage"`
	AvailableFrom *time.Time                   `json:"available_from,omitempty"`
}

type ProjectReleaseChangeEvent struct {
	ID             string                                  `json:"id"`
	Kind           ProjectReleaseChangeKind                `json:"kind"`
	RecordedAt     time.Time                               `json:"recorded_at"`
	Activation     *ProjectReleaseImpactTimelineTransition `json:"activation,omitempty"`
	Config         *ProjectReleaseConfigPublication        `json:"config,omitempty"`
	Flag           *ProjectReleaseFlagPublication          `json:"flag,omitempty"`
	Gateway        *ProjectReleaseGatewayEdit              `json:"gateway,omitempty"`
	Sealed         *ProjectReleaseSealedVariableChange     `json:"sealed,omitempty"`
	WorkloadConfig *ProjectReleaseWorkloadConfigDiff       `json:"workload_config,omitempty"`
}

// ProjectReleaseWorkloadConfigSummary compares saved plain overrides in the
// captured graph at activation and at the pinned cutoff.
type ProjectReleaseWorkloadConfigSummary struct {
	Coverage  ProjectReleaseImpactEvidence       `json:"coverage"`
	Workloads []ProjectReleaseWorkloadConfigDiff `json:"workloads"`
}

// ProjectReleaseWorkloadConfigDiff contains variable names and operations only.
// ChangeCount includes names omitted from the bounded Changes list.
type ProjectReleaseWorkloadConfigDiff struct {
	AppID        string                                  `json:"app_id"`
	AppSlug      string                                  `json:"app_slug"`
	Scope        string                                  `json:"scope,omitempty"`
	Coverage     ProjectReleaseImpactEvidence            `json:"coverage"`
	FromRevision int64                                   `json:"from_revision,omitempty"`
	ToRevision   int64                                   `json:"to_revision,omitempty"`
	ChangeCount  int                                     `json:"change_count"`
	Changes      []ProjectReleaseEnvironmentConfigChange `json:"changes"`
}
