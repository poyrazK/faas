package object

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// CopyComputeBindingToProduction gives app its own production key on the
// bucket of its default binding from, with the same permission, variables and
// key scope (ADR-20261223170000). The bucket keeps its scope and its objects.
// Nothing serves from production yet, so no instance is refreshed.
func (s *Service) CopyComputeBindingToProduction(ctx context.Context, acct state.Account, app state.App, from state.HeldObjectS3ComputeBinding) (state.ObjectS3Credential, *api.Problem) {
	source := from.Credential
	buckets, ok := s.Host.Store().(state.ObjectBucketStore)
	if !ok || !s.ObjectStorageEnabled() {
		return state.ObjectS3Credential{}, api.ErrCapacity("object storage is unavailable")
	}
	bucket, err := buckets.GetObjectBucket(ctx, app.AccountID, from.BucketAppID, source.BucketID)
	if err != nil {
		return state.ObjectS3Credential{}, borrowProblem(source.ManagedPrefix, source.BucketID, err)
	}
	opts := computeBindingOptions{scope: "production"}
	if source.Keyless {
		rows, err := s.Host.Store().ListAppSecretsInScope(ctx, app.AccountID, app.ID, source.ManagedScope)
		if err != nil {
			return state.ObjectS3Credential{}, borrowProblem(source.ManagedPrefix, bucket.Name, err)
		}
		defaults := ownsAWSDefaults(rows, source.ID)
		opts.awsDefaults = &defaults
	}
	credential, prob, err := s.newObjectStorageComputeBinding(ctx, acct, app, bucket, api.CreateObjectStorageComputeBindingRequest{
		Label: source.Label, Permission: source.Permission, Prefix: source.ManagedPrefix, KeyPrefix: source.KeyPrefix, Keyless: source.Keyless,
	}, opts)
	if prob != nil {
		return state.ObjectS3Credential{}, prob
	}
	if err != nil {
		return state.ObjectS3Credential{}, borrowProblem(source.ManagedPrefix, bucket.Name, err)
	}
	s.Host.EmitAudit(ctx, "object_storage.compute_binding_created", &acct.ID, map[string]any{"app_id": app.ID, "bucket_id": bucket.ID,
		"binding_id": credential.ID, "scope": credential.ManagedScope, "prefix": credential.ManagedPrefix, "key_prefix": credential.KeyPrefix, "release_start_of": source.ID})
	return credential, nil
}

// ReleaseStartKeyRevoked records that a failed release start revoked a key
// CopyComputeBindingToProduction created.
func (s *Service) ReleaseStartKeyRevoked(ctx context.Context, app state.App, key state.ProjectReleaseStartBucketKey) {
	s.emitRevocation(ctx, "object_storage.compute_binding_revoked", app.AccountID, map[string]any{"app_id": app.ID, "bucket_id": key.BucketID, "binding_id": key.ID})
}
