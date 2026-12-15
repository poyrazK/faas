package api

import "time"

// ProjectReleaseSealedVariableChange describes a committed change to a shared
// project environment variable. It contains only mutation metadata.
type ProjectReleaseSealedVariableChange struct {
	ID         string    `json:"id"`
	Key        string    `json:"key"`
	Operation  string    `json:"operation"`
	RecordedAt time.Time `json:"recorded_at"`
}

type ProjectReleaseSealedVariableChangePage struct {
	Coverage           ProjectReleaseImpactEvidence         `json:"coverage"`
	RecordingStartedAt *time.Time                           `json:"recording_started_at,omitempty"`
	Items              []ProjectReleaseSealedVariableChange `json:"items"`
	NextBefore         string                               `json:"next_before,omitempty"`
}

const ProjectReleaseSealedVariableSummaryMaxKeys = 100

// ProjectReleaseSealedVariableSummary groups journal metadata across the
// whole pinned activation window.
type ProjectReleaseSealedVariableSummary struct {
	Coverage           ProjectReleaseImpactEvidence           `json:"coverage"`
	RecordingStartedAt *time.Time                             `json:"recording_started_at,omitempty"`
	KeyCount           int64                                  `json:"key_count"`
	Items              []ProjectReleaseSealedVariableActivity `json:"items"`
}

// ProjectReleaseSealedVariableActivity describes the recorded mutations of
// one key. Lifecycle is populated when the full window establishes it.
type ProjectReleaseSealedVariableActivity struct {
	Key              string    `json:"key"`
	Additions        int64     `json:"additions"`
	Rotations        int64     `json:"rotations"`
	Removals         int64     `json:"removals"`
	LatestOperation  string    `json:"latest_operation"`
	LatestRecordedAt time.Time `json:"latest_recorded_at"`
	Lifecycle        string    `json:"lifecycle,omitempty"`
}
