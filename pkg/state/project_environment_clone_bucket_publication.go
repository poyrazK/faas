package state

import (
	"errors"
	"fmt"
)

// proveCloneBucketPublication proves each bucket a workload binds was copied
// for the stage (ADR-20261103160000 amendment 2026-12-30). For every captured
// bucket:
//   - the clone's resource for it names a ready target that is not the source;
//   - checkBucket finds that target reserved by this clone, private, and
//     holding a verified copy of every object in the pinned manifest;
//   - every credential the bucket had was prepared again on that target, and
//     readCredential still finds the prepared rows unchanged.
//
// checkBucket and readCredential are the checks the stores already run before
// they create a stage credential; they keep the rows locked in PostgreSQL.
func proveCloneBucketPublication(op ProjectEnvironmentCloneOperation, resources []ProjectEnvironmentCloneResource, records []projectCloneWorkloadRecord,
	checkBucket func([]ProjectEnvironmentCloneBindings, ProjectEnvironmentCloneObjectCredentialRequest) error,
	readCredential func(sourceID string) (ProjectEnvironmentCloneObjectCredentialPreparation, error),
) error {
	views, err := cloneBindingViews(records)
	if err != nil {
		return err
	}
	targets := map[string]string{}
	for _, resource := range resources {
		if resource.Kind == "object_storage" {
			targets[resource.SourceID] = resource.TargetID
		}
	}
	for _, view := range views {
		for _, source := range view.Buckets {
			targetID := targets[source.ID]
			if targetID == "" || targetID == source.ID {
				return cloneBucketProofError(source.ID, ErrConflict)
			}
			copied := ProjectEnvironmentCloneObjectCredentialRequest{AppID: view.AppID, SourceBucketID: source.ID}
			copied.Target.Credential.BucketID = targetID
			if err := checkBucket(views, copied); err != nil {
				return cloneBucketProofError(source.ID, err)
			}
			for _, credential := range source.Credentials {
				prepared, err := readCredential(credential.ID)
				if err == nil {
					err = validateCloneObjectCredentialRequest(op, views, cloneObjectCredentialReplayRequest(prepared))
				}
				if err == nil && (prepared.SourceCredentialID != credential.ID || prepared.SourceBucketID != source.ID || prepared.Credential.BucketID != targetID) {
					err = ErrConflict
				}
				if err != nil {
					return cloneBucketProofError(source.ID, err)
				}
			}
		}
	}
	return nil
}

// cloneBucketProofError reports a failed check as a missing proof, and any
// other error, such as a lost connection, as itself.
func cloneBucketProofError(bucketID string, err error) error {
	if errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrInvalidArgument) {
		return fmt.Errorf("clone bucket %q lacks a copy proof: %w", bucketID, ErrProjectEnvironmentCloneResourcePublicationProof)
	}
	return fmt.Errorf("prove clone bucket %q: %w", bucketID, err)
}
