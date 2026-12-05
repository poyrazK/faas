package api

// ProjectReleaseEffectiveConfigSummary compares the plain inputs resolved from
// the captured graph's saved project configuration and workload overrides.
type ProjectReleaseEffectiveConfigSummary struct {
	Coverage  ProjectReleaseImpactEvidence        `json:"coverage"`
	Workloads []ProjectReleaseEffectiveConfigDiff `json:"workloads"`
}

type ProjectReleaseEffectiveConfigDiff struct {
	AppID             string                             `json:"app_id"`
	AppSlug           string                             `json:"app_slug"`
	Coverage          ProjectReleaseImpactEvidence       `json:"coverage"`
	ChangedCount      int                                `json:"changed_count"`
	SourceChangeCount int                                `json:"source_change_count"`
	MaskedCount       int                                `json:"masked_count"`
	UnknownCount      int                                `json:"unknown_count"`
	Keys              []ProjectReleaseEffectiveConfigKey `json:"keys"`
}

type ProjectReleaseEffectiveConfigKind string

const (
	ProjectEffectiveConfigAdded         ProjectReleaseEffectiveConfigKind = "added"
	ProjectEffectiveConfigRemoved       ProjectReleaseEffectiveConfigKind = "removed"
	ProjectEffectiveConfigChanged       ProjectReleaseEffectiveConfigKind = "changed"
	ProjectEffectiveConfigSourceChanged ProjectReleaseEffectiveConfigKind = "source_changed"
	ProjectEffectiveConfigMasked        ProjectReleaseEffectiveConfigKind = "masked"
	ProjectEffectiveConfigUnknown       ProjectReleaseEffectiveConfigKind = "unknown"
)

// ProjectReleaseEffectiveConfigKey exposes only the key, comparison outcome,
// and source labels for the two resolved plain inputs.
type ProjectReleaseEffectiveConfigKey struct {
	Key        string                            `json:"key"`
	Kind       ProjectReleaseEffectiveConfigKind `json:"kind"`
	FromOrigin ReleaseDiffConfigOrigin           `json:"from_origin,omitempty"`
	ToOrigin   ReleaseDiffConfigOrigin           `json:"to_origin,omitempty"`
}
