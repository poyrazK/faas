package api

import "time"

type ProjectReleaseConfigAdoptionStatus string

const (
	ProjectReleaseConfigAdoptionObserved    ProjectReleaseConfigAdoptionStatus = "observed"
	ProjectReleaseConfigAdoptionInactive    ProjectReleaseConfigAdoptionStatus = "inactive_release"
	ProjectReleaseConfigAdoptionUnavailable ProjectReleaseConfigAdoptionStatus = "unavailable"
)

// ProjectReleaseConfigAdoption describes current runtime observations for one
// active graph. Counts are grouped by workload and captured document version.
type ProjectReleaseConfigAdoption struct {
	Status        ProjectReleaseConfigAdoptionStatus     `json:"status"`
	ObservedAt    *time.Time                             `json:"observed_at,omitempty"`
	LatestVersion *int64                                 `json:"latest_version,omitempty"`
	Workloads     []ProjectReleaseConfigAdoptionWorkload `json:"workloads"`
	VersionDiffs  []ProjectReleaseConfigAdoptionDiff     `json:"version_diffs,omitempty"`
}

type ProjectReleaseConfigAdoptionWorkload struct {
	AppID        string                                `json:"app_id"`
	AppSlug      string                                `json:"app_slug"`
	DeploymentID string                                `json:"deployment_id"`
	Running      int64                                 `json:"running"`
	Current      int64                                 `json:"current"`
	Behind       int64                                 `json:"behind"`
	Unknown      int64                                 `json:"unknown"`
	Versions     []ProjectReleaseConfigAdoptionVersion `json:"versions"`
}

type ProjectReleaseConfigAdoptionVersion struct {
	Version   int64 `json:"version"`
	Instances int64 `json:"instances"`
}

// ProjectReleaseConfigAdoptionDiff compares an observed older version to the
// latest version at the same observation.
type ProjectReleaseConfigAdoptionDiff struct {
	FromVersion int64                                   `json:"from_version"`
	Coverage    ProjectReleaseImpactEvidence            `json:"coverage"`
	Changes     []ProjectReleaseEnvironmentConfigChange `json:"changes"`
}

// ProjectReleaseWorkloadConfigAdoption observes the current graph for keys
// with recorded workload edits in a pinned review window.
type ProjectReleaseWorkloadConfigAdoption struct {
	Status     ProjectReleaseConfigAdoptionStatus           `json:"status"`
	ObservedAt *time.Time                                   `json:"observed_at,omitempty"`
	Workloads  []ProjectReleaseWorkloadConfigAdoptionCounts `json:"workloads"`
}

// ProjectReleaseWorkloadConfigAdoptionCounts partitions running instances by
// whether their captured plain inputs match the checked keys.
type ProjectReleaseWorkloadConfigAdoptionCounts struct {
	AppID           string   `json:"app_id"`
	AppSlug         string   `json:"app_slug"`
	Keys            []string `json:"keys"`
	KeyCount        int      `json:"key_count"`
	CheckedKeyCount int      `json:"checked_key_count"`
	Running         int64    `json:"running"`
	Matching        int64    `json:"matching"`
	Different       int64    `json:"different"`
	Unknown         int64    `json:"unknown"`
}
