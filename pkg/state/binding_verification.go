package state

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/lazyregexp"
	"github.com/onebox-faas/faas/pkg/objectreadprobe"
	"github.com/onebox-faas/faas/pkg/workpolicy"
)

// BindingVerificationPin is server-selected metadata atomically admitted with
// a reserved platform canary. Revision hashes binding configuration, private
// credential revision facts and the runtime configuration change stamp.
type BindingVerificationPin struct {
	ManagedService            *api.ManagedServiceProbeSpec  `json:"managed_service,omitempty"`
	TargetDeploymentID        string                        `json:"target_deployment_id,omitempty"`
	Type                      string                        `json:"type"`
	Binding                   string                        `json:"binding"`
	Revision                  string                        `json:"revision"`
	CredentialGeneration      *int64                        `json:"credential_generation,omitempty"`
	OutboundProbe             *api.OutboundBindingProbeSpec `json:"outbound_probe,omitempty"`
	ObjectStorageMode         string                        `json:"object_storage_mode,omitempty"`
	RestoredObjectFingerprint string                        `json:"restored_object_fingerprint,omitempty"`
	RestoredObjectSHA256      string                        `json:"restored_object_sha256,omitempty"`
}

type BindingVerificationTask struct {
	TaskID                              string
	Pin                                 BindingVerificationPin
	DeploymentID, Scope, Status, Stdout string
	CreatedAt                           time.Time
	FinishedAt                          *time.Time
	StartDeadlineAt                     *time.Time
	OutputTruncated                     bool
	ExitCode                            *int
}

func (t BindingVerificationTask) StartDeadlineMissed(now time.Time) bool {
	return (t.Status == string(AppTaskQueued) || t.Status == string(AppTaskRestoring)) && workpolicy.DeadlineMissed(t.StartDeadlineAt, now)
}

type BindingVerificationStore interface {
	ListBindingVerificationTasks(context.Context, string, string, []string, ...BindingVerificationSelection) ([]BindingVerificationTask, error)
}

// BindingVerificationSelection prioritizes evidence for a deployment. Explicit
// selectors never fall back; default inventory may retain stale prior evidence
// when the selected deployment has no admitted probe for a binding.
type BindingVerificationSelection struct {
	ManagedService bool
	ServiceTargets map[string]string
	DeploymentID   string
	AllowFallback  bool
}

func resolveBindingVerificationSelection(selections []BindingVerificationSelection) (BindingVerificationSelection, error) {
	if len(selections) == 0 {
		return BindingVerificationSelection{}, nil
	}
	if len(selections) != 1 {
		return BindingVerificationSelection{}, fmt.Errorf("state: expected one binding verification selection")
	}
	selection := selections[0]
	parsed, err := uuid.Parse(selection.DeploymentID)
	if err != nil {
		return BindingVerificationSelection{}, fmt.Errorf("state: invalid binding verification deployment: %w", err)
	}
	selection.DeploymentID = parsed.String()
	return selection, nil
}

var bindingRevisionPattern = lazyregexp.New(`^[a-f0-9]{64}$`)

func validateBindingVerificationPin(params CreateAppTaskParams) error {
	pin := params.BindingVerification
	objectRead := api.IsObjectStorageReadProbeCommand(params.Command, params.CommandShell)
	if objectRead && (!params.RequireLiveDeployment || pin == nil || pin.Type != api.BindingTypeRestoredObject) {
		return fmt.Errorf("%w: restored-object check requires an exact deployment and verification pin", ErrAppTaskInvalid)
	}
	if pin == nil {
		_, migration := api.ParseMigrationDependenciesCommand(params.Command, params.CommandShell)
		smoke := api.IsServiceBindingSmokeCommand(params.Command, params.CommandShell)
		if params.RequireLiveDeployment && (params.Kind != AppTaskKindManual || params.ExclusiveOperationID != "" || params.FailureRules != nil || params.OccurrenceID != "" || params.StartDeadlineAt != nil || (!smoke && !migration)) {
			return fmt.Errorf("%w: explicit deployment selection requires a verification pin or a reserved binding smoke command", ErrAppTaskInvalid)
		}
		return nil
	}
	command := api.AppTaskServiceBindingProbeCommand
	switch pin.Type {
	case api.BindingTypePostgres:
		command = api.AppTaskPostgresBindingProbeCommand
	case api.BindingTypeObjectStorage:
		command = api.AppTaskObjectStorageBindingProbeCommand
	case api.BindingTypeOutbound:
		command = api.AppTaskOutboundBindingProbeCommand
	}
	commandLen := 2
	if pin.Type == api.BindingTypeRestoredObject {
		spec, _ := objectreadprobe.Parse(params.Command, params.CommandShell)
		if !objectRead || pin.RestoredObjectFingerprint != spec.Fingerprint() || pin.RestoredObjectSHA256 != spec.SHA256 ||
			pin.ObjectStorageMode != "" || pin.ManagedService != nil {
			return fmt.Errorf("%w: invalid restored-object verification pin", ErrAppTaskInvalid)
		}
		command, commandLen = objectreadprobe.Command, len(spec.Args())
	} else if pin.RestoredObjectFingerprint != "" || pin.RestoredObjectSHA256 != "" {
		return fmt.Errorf("%w: unexpected restored-object verification facts", ErrAppTaskInvalid)
	}
	if pin.ObjectStorageMode != "" {
		if pin.Type != api.BindingTypeObjectStorage || !api.IsObjectStorageWriteProbeCommand(params.Command, params.CommandShell) || params.Command[2] != pin.ObjectStorageMode {
			return fmt.Errorf("%w: invalid object-storage verification mode", ErrAppTaskInvalid)
		}
		command, commandLen = api.AppTaskObjectStorageWriteProbeCommand, 3
	}
	if pin.TargetDeploymentID != "" {
		if pin.Type != api.BindingTypeService || !api.IsServiceBindingTargetProbeCommand(params.Command, params.CommandShell) || params.Command[2] != pin.TargetDeploymentID || !params.RequireLiveDeployment {
			return fmt.Errorf("%w: invalid service target verification pin", ErrAppTaskInvalid)
		}
		command, commandLen = api.AppTaskServiceBindingTargetProbeCommand, 3
	}
	if pin.Type == api.BindingTypeOutbound {
		commandLen = 3
		var spec api.OutboundBindingProbeSpec
		if pin.OutboundProbe == nil || !pin.OutboundProbe.Valid() || pin.OutboundProbe.IntegrationID != pin.Binding || len(params.Command) != 3 || json.Unmarshal([]byte(params.Command[2]), &spec) != nil || spec != *pin.OutboundProbe {
			return fmt.Errorf("%w: invalid outbound verification spec", ErrAppTaskInvalid)
		}
	} else if pin.OutboundProbe != nil {
		return fmt.Errorf("%w: unexpected outbound verification spec", ErrAppTaskInvalid)
	}
	if pin.ManagedService != nil && (!pin.ManagedService.Valid() || pin.Type != api.BindingTypeService || pin.ManagedService.Service != pin.Binding || pin.ManagedService.CallerDeploymentID != params.DeploymentID || pin.ManagedService.TargetDeploymentID != pin.TargetDeploymentID || pin.ManagedService.ContextRevision != pin.Revision || pin.CredentialGeneration != nil || pin.ObjectStorageMode != "") {
		return fmt.Errorf("%w: invalid managed service verification context", ErrAppTaskInvalid)
	}
	if (pin.Type != api.BindingTypeService && pin.Type != api.BindingTypePostgres && pin.Type != api.BindingTypeObjectStorage && pin.Type != api.BindingTypeOutbound && pin.Type != api.BindingTypeRestoredObject) ||
		pin.Binding == "" || !bindingRevisionPattern.MatchString(pin.Revision) ||
		params.Kind != AppTaskKindManual || params.ExclusiveOperationID != "" || params.FailureRules != nil || params.OccurrenceID != "" || params.StartDeadlineAt != nil || params.CommandShell || len(params.Command) != commandLen ||
		params.Command[0] != command || params.Command[1] != pin.Binding ||
		(pin.CredentialGeneration != nil && *pin.CredentialGeneration < 1) {
		return fmt.Errorf("%w: invalid binding verification pin", ErrAppTaskInvalid)
	}
	return nil
}

func cloneBindingVerificationPin(pin *BindingVerificationPin) *BindingVerificationPin {
	if pin == nil {
		return nil
	}
	copy := *pin
	if pin.ManagedService != nil {
		spec := *pin.ManagedService
		copy.ManagedService = &spec
	}
	if pin.OutboundProbe != nil {
		spec := *pin.OutboundProbe
		copy.OutboundProbe = &spec
	}
	if pin.CredentialGeneration != nil {
		value := *pin.CredentialGeneration
		copy.CredentialGeneration = &value
	}
	return &copy
}
