package state

import (
	"errors"
	"fmt"
	"sort"

	"github.com/onebox-faas/faas/pkg/api"
)

func capturedCloneManagedObjectCredentials(captured map[string]projectCloneWorkloadValues) []string {
	ids := map[string]bool{}
	for _, values := range captured {
		for _, secret := range values.Secrets {
			if secret.ManagedObjectStorageCredentialID != "" {
				ids[secret.ManagedObjectStorageCredentialID] = true
			}
		}
	}
	result := make([]string, 0, len(ids))
	for id := range ids {
		result = append(result, id)
	}
	sort.Strings(result)
	return result
}

func validateClonePreparedObjectIdentity(clone ProjectEnvironmentClone, sourceID string, prepared ProjectEnvironmentCloneObjectCredentialPreparation) error {
	if prepared.OperationID != clone.CloneOperationID || prepared.SourceCredentialID != sourceID || prepared.Credential.ManagedAppID != prepared.AppID ||
		prepared.Credential.ManagedScope != clone.TargetSlug || !cloneObjectBindingSecretCount(prepared.Credential, len(prepared.Secrets)) {
		return ErrProjectEnvironmentCloneManagedValueProof
	}
	for _, id := range clone.PreparedManagedBindingIDs {
		if id == prepared.Credential.ID {
			return nil
		}
	}
	return ErrProjectEnvironmentCloneManagedValueProof
}

// cloneObjectBindingSecretCount reports whether n is the size of c's variable
// set: six for a keyed binding, and for a keyless one its keyless variables
// alone or with the AWS SDK defaults (ADR-20261208152756 amendment 1).
// validObjectS3ComputeBindingRequest checks the keys themselves.
func cloneObjectBindingSecretCount(c ObjectS3Credential, n int) bool {
	if !c.Keyless {
		return n == 6
	}
	keyless := len(api.ObjectStorageKeylessBindingSuffixes)
	return n == keyless || n == keyless+len(api.ObjectStorageKeylessAWSDefaults)
}

func cloneObjectPreparationProofError(sourceID string, cause ...error) error {
	if len(cause) > 0 && cause[0] != nil && !errors.Is(cause[0], ErrNotFound) && !errors.Is(cause[0], ErrConflict) && !errors.Is(cause[0], ErrInvalidArgument) {
		return cause[0]
	}
	// This identity is a source catalogue ID, never credential material.
	return fmt.Errorf("clone object binding %q lacks an authentic target preparation: %w", sourceID, ErrProjectEnvironmentCloneManagedValueProof)
}

func (m *MemStore) checkCapturedCloneObjectPreparationsLocked(clone ProjectEnvironmentClone) error {
	ids := capturedCloneManagedObjectCredentials(clone.capturedValues)
	if len(ids) == 0 {
		return nil
	}
	op := m.projectEnvironmentCloneOperations[clone.CloneOperationID]
	records := make([]projectCloneWorkloadRecord, 0, len(m.projectEnvironmentCloneWorkloads[op.ID]))
	for _, record := range m.projectEnvironmentCloneWorkloads[op.ID] {
		records = append(records, record)
	}
	preparations, err := m.capturedCloneObjectPreparationsLocked(op, records, clone.capturedValues)
	if err != nil {
		return err
	}
	for _, sourceID := range ids {
		if validateClonePreparedObjectIdentity(clone, sourceID, preparations[sourceID]) != nil {
			return cloneObjectPreparationProofError(sourceID)
		}
	}
	return nil
}

func (m *MemStore) capturedCloneObjectPreparationsLocked(op ProjectEnvironmentCloneOperation, records []projectCloneWorkloadRecord, captured map[string]projectCloneWorkloadValues) (map[string]ProjectEnvironmentCloneObjectCredentialPreparation, error) {
	result := map[string]ProjectEnvironmentCloneObjectCredentialPreparation{}
	ids := capturedCloneManagedObjectCredentials(captured)
	if len(ids) == 0 {
		return result, nil
	}
	views, err := cloneBindingViews(records)
	if err != nil {
		return nil, err
	}
	for _, sourceID := range ids {
		prepared, exists := m.projectEnvironmentCloneObjectCredentials[cloneObjectManifestKey(op.ID, sourceID)]
		if !exists {
			return nil, cloneObjectPreparationProofError(sourceID)
		}
		request := cloneObjectCredentialReplayRequest(prepared)
		if err := validateCloneObjectCredentialRequest(op, views, request); err != nil {
			return nil, cloneObjectPreparationProofError(sourceID)
		}
		if err := m.validateCloneCredentialBucketLocked(op, views, request); err != nil {
			return nil, cloneObjectPreparationProofError(sourceID)
		}
		prepared, err = m.verifyPreparedCloneObjectCredentialLocked(prepared)
		if err != nil {
			return nil, cloneObjectPreparationProofError(sourceID)
		}
		result[sourceID] = prepared
	}
	return result, nil
}
