package api

import (
	"encoding/json"
	"sort"
	"time"
)

// ProjectReleaseEnvironmentConfigDiff compares published plain variables at the
// two comparison times. Values and configuration hashes are omitted.
type ProjectReleaseEnvironmentConfigDiff struct {
	Coverage ProjectReleaseImpactEvidence            `json:"coverage"`
	Baseline *ProjectReleaseConfigVersion            `json:"baseline,omitempty"`
	Target   *ProjectReleaseConfigVersion            `json:"target,omitempty"`
	Changes  []ProjectReleaseEnvironmentConfigChange `json:"changes"`
}

type ProjectReleaseConfigVersion struct {
	Version     int64      `json:"version"`
	PublishedAt *time.Time `json:"published_at,omitempty"`
}

type ProjectReleaseEnvironmentConfigChange struct {
	Key  string `json:"key"`
	Kind string `json:"kind"`
}

type ProjectReleaseConfigPublicationPage struct {
	Coverage   ProjectReleaseImpactEvidence      `json:"coverage"`
	Items      []ProjectReleaseConfigPublication `json:"items"`
	NextBefore int64                             `json:"next_before,omitempty"`
}

type ProjectReleaseConfigPublication struct {
	Version     int64                                   `json:"version"`
	PublishedAt time.Time                               `json:"published_at"`
	Coverage    ProjectReleaseImpactEvidence            `json:"coverage"`
	Changes     []ProjectReleaseEnvironmentConfigChange `json:"changes"`
}

// CompareProjectReleaseConfigEnv returns redacted changes between the
// environment variables supplied by two project configuration documents.
func CompareProjectReleaseConfigEnv(baseline, target json.RawMessage) ([]ProjectReleaseEnvironmentConfigChange, ProjectReleaseImpactEvidence) {
	oldVars, oldErr := ProjectEnvironmentConfigEnv(baseline)
	newVars, newErr := ProjectEnvironmentConfigEnv(target)
	if oldErr != nil || newErr != nil {
		return []ProjectReleaseEnvironmentConfigChange{}, ProjectReleaseImpactUnavailable
	}
	return ComparePlainVariableKeys(oldVars, newVars), ProjectReleaseImpactComplete
}

// ComparePlainVariableKeys reports only whether each plain variable changed.
func ComparePlainVariableKeys(oldVars, newVars map[string]string) []ProjectReleaseEnvironmentConfigChange {
	changes := []ProjectReleaseEnvironmentConfigChange{}
	for key, oldValue := range oldVars {
		newValue, exists := newVars[key]
		switch {
		case !exists:
			changes = append(changes, ProjectReleaseEnvironmentConfigChange{Key: key, Kind: "removed"})
		case oldValue != newValue:
			changes = append(changes, ProjectReleaseEnvironmentConfigChange{Key: key, Kind: "changed"})
		}
	}
	for key := range newVars {
		if _, exists := oldVars[key]; !exists {
			changes = append(changes, ProjectReleaseEnvironmentConfigChange{Key: key, Kind: "added"})
		}
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].Key < changes[j].Key })
	return changes
}
