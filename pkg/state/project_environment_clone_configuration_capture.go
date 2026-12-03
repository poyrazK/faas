package state

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/onebox-faas/faas/pkg/api"
)

// ErrProjectEnvironmentCloneSourceNotDeployed refuses a capture whose source
// environment exists but holds a workload with no live deployment to copy.
var ErrProjectEnvironmentCloneSourceNotDeployed = fmt.Errorf("a source workload has no live deployment to clone: %w", ErrConflict)

// This request intentionally has no caller-supplied source revision or release.
// The state transaction selects and captures the actual source configuration.
//
// RequireCompleteInventory is set by public admission: the capture then fails
// with a ProjectEnvironmentCloneInventoryError, before any operation exists,
// when the source holds rows the clone cannot copy into an isolated target
// (ADR-20261024123122). The data-checkpoint machinery's own tests capture
// sources that admission cannot accept yet, so it stays opt-in.
type ProjectEnvironmentCloneCaptureRequest struct {
	AccountID, ProjectID, SourceEnvironment, TargetEnvironment, IdempotencyKey string
	RequireCompleteInventory                                                   bool
	// AdmissionSwitches names global runtime switches that must each be
	// stored as true. The capture share-locks their rows until it commits, so
	// a replica whose cache is stale cannot admit after a switch went off, and
	// turning one off waits for the admissions already deciding on it.
	AdmissionSwitches []string
	// QualifiedObjectBackends names the storage backends whose buckets a
	// clone may copy. With RequireCompleteInventory, a source bucket on any
	// other backend, or without versioning, refuses the capture.
	QualifiedObjectBackends []string
	// CheckObjectCapacity, with RequireCompleteInventory, is given the IDs of
	// the source's buckets once the capture holds them; an error refuses the
	// capture. Admission uses it to refuse a clone whose copy would take the
	// account past its object storage limits.
	CheckObjectCapacity func(ctx context.Context, bucketIDs []string) error
	// CronLimits, with RequireCompleteInventory, are the plan limits the
	// source's crons are counted against: the clone copies them paused, and
	// copies count like any other cron (ADR-20261104120000 amendment
	// 2026-11-12). A copy past a limit refuses the capture with a
	// CronQuotaError.
	CronLimits *api.Limits
	// WorkflowLimits, with RequireCompleteInventory, are the plan limits the
	// captured stored workflows count against: a copy past WorkflowMaxPerApp
	// refuses the capture with a StoredWorkflowQuotaError instead of failing
	// the clone later (ADR-20261104120000 amendment 2026-11-29).
	WorkflowLimits *api.Limits
}

// ErrProjectEnvironmentCloneAdmissionClosed refuses a capture whose admission
// switches are not all stored as on.
var ErrProjectEnvironmentCloneAdmissionClosed = fmt.Errorf("full environment clone admission is closed: %w", ErrConflict)

// The root covers the current frozen configuration catalogue. Complete mode
// still requires coverage of the remaining resource kinds and a data checkpoint.
type ProjectEnvironmentCloneConfigurationCapture struct {
	OperationID, Hash      string
	Version, WorkloadCount int
}

type ProjectEnvironmentCloneConfigurationCaptureStore interface {
	CreateCapturedProjectEnvironmentCloneOperation(context.Context, ProjectEnvironmentCloneCaptureRequest) (ProjectEnvironmentCloneOperation, error)
	ProjectEnvironmentCloneConfigurationForLease(context.Context, ProjectEnvironmentCloneLease) (ProjectEnvironmentCloneConfigurationCapture, error)
}

// Validation reads today's source in one control-plane snapshot and compares
// it with the immutable root. It is not a persistent configuration write fence
// or a common data checkpoint: later source edits still require coordination.
type ProjectEnvironmentCloneConfigurationValidationStore interface {
	ValidateProjectEnvironmentCloneSourceConfigurationForLease(context.Context, ProjectEnvironmentCloneLease) (ProjectEnvironmentCloneConfigurationCapture, error)
}

type projectCloneConfigurationRoot struct {
	Version                 int                                 `json:"version"`
	AccountID               string                              `json:"account_id"`
	ProjectID               string                              `json:"project_id"`
	SourceEnvironment       string                              `json:"source_environment"`
	SourceReleaseSetID      string                              `json:"source_release_set_id"`
	ProjectConfigHash       string                              `json:"project_config_hash"`
	ProjectConfigValuesHash string                              `json:"project_config_values_hash"`
	FeatureFlagsHash        string                              `json:"feature_flags_hash,omitempty"`
	Workloads               []projectCloneConfigurationWorkload `json:"workloads"`
}

type projectCloneConfigurationWorkload struct {
	AppID        string `json:"app_id"`
	Name         string `json:"name"`
	Scope        string `json:"scope"`
	DeploymentID string `json:"deployment_id"`
	SnapshotHash string `json:"snapshot_hash"`
	SettingsHash string `json:"settings_hash"`
	ValuesHash   string `json:"values_hash"`
	BindingsHash string `json:"bindings_hash"`
	PoliciesHash string `json:"policies_hash"`
}

func validateCloneCaptureRequest(request ProjectEnvironmentCloneCaptureRequest) error {
	if !validCloneCredentialSourceID(request.AccountID) || !validCloneCredentialSourceID(request.ProjectID) ||
		!api.ValidProjectEnvironmentSlug(request.SourceEnvironment) || !api.ValidProjectEnvironmentSlug(request.TargetEnvironment) ||
		request.SourceEnvironment == request.TargetEnvironment || len(request.IdempotencyKey) < 1 || len(request.IdempotencyKey) > 255 {
		return ErrInvalidProjectEnvironmentCloneOperation
	}
	return nil
}

func cloneConfigurationRoot(op ProjectEnvironmentCloneOperation, records []projectCloneWorkloadRecord) (ProjectEnvironmentCloneConfigurationCapture, []byte, error) {
	config, err := capturedCloneProjectConfig(records)
	if err != nil {
		return ProjectEnvironmentCloneConfigurationCapture{}, nil, err
	}
	_, configValuesHash, err := api.NormalizeProjectEnvironmentConfig(config.Values)
	if err != nil {
		return ProjectEnvironmentCloneConfigurationCapture{}, nil, ErrConflict
	}
	root := projectCloneConfigurationRoot{Version: 1, AccountID: op.AccountID, ProjectID: op.ProjectID, SourceEnvironment: op.SourceEnvironment,
		SourceReleaseSetID: op.SourceReleaseSetID, ProjectConfigHash: config.Hash, ProjectConfigValuesHash: configValuesHash, FeatureFlagsHash: cloneFeatureFlagsHash(config.FeatureFlags),
		Workloads: make([]projectCloneConfigurationWorkload, 0, len(records))}
	apps, names := map[string]bool{}, map[string]bool{}
	for _, record := range records {
		record, err = copyCloneWorkloadRecord(record)
		if err != nil || record.OperationID != op.ID || apps[record.AppID] || names[record.WorkloadSlug] ||
			record.SourceValuesHash == "" || record.SourceBindingsHash == "" || record.SourcePoliciesHash == "" {
			return ProjectEnvironmentCloneConfigurationCapture{}, nil, ErrConflict
		}
		apps[record.AppID], names[record.WorkloadSlug] = true, true
		root.Workloads = append(root.Workloads, projectCloneConfigurationWorkload{AppID: record.AppID, Name: record.WorkloadSlug, Scope: record.SourceScope,
			DeploymentID: record.SourceDeploymentID, SnapshotHash: record.SourceHash, SettingsHash: record.SourceSettingsHash, ValuesHash: record.SourceValuesHash,
			BindingsHash: record.SourceBindingsHash, PoliciesHash: record.SourcePoliciesHash})
	}
	sort.Slice(root.Workloads, func(i, j int) bool { return root.Workloads[i].AppID < root.Workloads[j].AppID })
	raw, err := json.Marshal(root)
	if err != nil {
		return ProjectEnvironmentCloneConfigurationCapture{}, nil, err
	}
	hash := sha256.Sum256(raw)
	return ProjectEnvironmentCloneConfigurationCapture{OperationID: op.ID, Hash: hex.EncodeToString(hash[:]), Version: 1, WorkloadCount: len(root.Workloads)}, raw, nil
}

var _ ProjectEnvironmentCloneConfigurationCaptureStore = (*PgStore)(nil)
var _ ProjectEnvironmentCloneConfigurationValidationStore = (*PgStore)(nil)
