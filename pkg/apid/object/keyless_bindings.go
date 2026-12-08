package object

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/s3gateway"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

// Keyless bucket bindings (ADR-20261208152756): a compute binding whose app
// trades its workload identity for short-lived credentials at the guest's
// loopback endpoint instead of holding a stored key.

// keylessProblem refuses a keyless binding where the preview is not
// released.
func (s *Service) keylessProblem(acct state.Account, app state.App) *api.Problem {
	host, ok := s.Host.(CapabilityHost)
	if !ok || !host.CapabilityEnabledFor(api.ObjectStorageKeylessCapability, acct, app) {
		return api.NewProblem(http.StatusForbidden, "object_storage_keyless_unavailable", "Keyless bindings are not available",
			"keyless bucket bindings are in preview and not available to this account yet; bind with a stored key, or ask support to enable them")
	}
	return nil
}

// KeylessReleased reports whether app's account may use keyless bindings.
func (s *Service) KeylessReleased(acct state.Account, app state.App) bool {
	return s.keylessProblem(acct, app) == nil
}

// keylessBindingSecretValues are a keyless binding's variables: the four
// settings, its credentials URL and, when withDefaults, the AWS SDK defaults.
func (s *Service) keylessBindingSecretValues(prefix, bucketName string, withDefaults bool) []struct{ key, value string } {
	endpoint, region := s.Host.ObjectStorage().PublicEndpoint, s.Host.ObjectStorage().PublicRegion
	uri := api.WorkloadObjectCredentialsURL(bucketName)
	values := []struct{ key, value string }{
		{prefix + "_ENDPOINT", endpoint}, {prefix + "_REGION", region}, {prefix + "_BUCKET", bucketName},
		{prefix + "_ADDRESSING_STYLE", "path"}, {prefix + api.ObjectStorageKeylessCredentialsURISuffix, uri},
	}
	if withDefaults {
		values = append(values, s.keylessAWSDefaultValues(bucketName)...)
	}
	return values
}

// keylessAWSDefaultValues are the AWS SDK defaults for bucketName.
func (s *Service) keylessAWSDefaultValues(bucketName string) []struct{ key, value string } {
	return []struct{ key, value string }{
		{api.WorkloadCredentialsEnv, api.WorkloadObjectCredentialsURL(bucketName)},
		{api.WorkloadS3EndpointEnv, s.Host.ObjectStorage().PublicEndpoint},
		{"AWS_REGION", s.Host.ObjectStorage().PublicRegion},
	}
}

// keylessAWSDefaultsAvailable reports whether a keyless binding may set the
// AWS SDK defaults: the app sets none of them, nor AWS_DEFAULT_REGION, as a
// secret in the environment (rows) or in its manifest env.
func keylessAWSDefaultsAvailable(rows []state.AppSecret, app state.App) bool {
	for _, key := range api.ObjectStorageKeylessAWSDefaultBlockers {
		if _, ok := app.Manifest.Env[key]; ok {
			return false
		}
		if slices.ContainsFunc(rows, func(row state.AppSecret) bool { return row.Key == key }) {
			return false
		}
	}
	return true
}

// markAWSSDKDefaults sets AWSSDKDefaults on the keyless bindings in views
// that own the AWS SDK credentials variable among an environment's secrets.
func (s *Service) markAWSSDKDefaults(ctx context.Context, acct state.Account, app state.App, scope string, views []api.ObjectStorageComputeBinding) {
	if !slices.ContainsFunc(views, func(v api.ObjectStorageComputeBinding) bool { return v.Keyless }) {
		return
	}
	rows, err := s.Host.Store().ListAppSecretsInScope(ctx, acct.ID, app.ID, scope)
	if err != nil {
		// The flag is informational; the variables are what the app reads.
		return
	}
	for i := range views {
		views[i].AWSSDKDefaults = views[i].Keyless && slices.ContainsFunc(rows, func(row state.AppSecret) bool {
			return row.Key == api.WorkloadCredentialsEnv && row.ManagedObjectStorageCredentialID == views[i].ID
		})
	}
}

// SameDeploymentScope compares deployment scopes, reading the production
// lane's names (default, production, empty) as one.
func SameDeploymentScope(a, b string) bool {
	if state.ProductionDeploymentScope(a) || state.ProductionDeploymentScope(b) {
		return state.ProductionDeploymentScope(a) && state.ProductionDeploymentScope(b)
	}
	return a == b
}

// heldKeylessBucket is a keyless binding app holds with its bucket.
type heldKeylessBucket struct {
	binding state.ObjectS3Credential
	bucket  state.ObjectBucket
}

// heldKeylessBindings lists app's active keyless bindings in scope with
// their ready buckets.
func (s *Service) heldKeylessBindings(ctx context.Context, acct state.Account, app state.App, scope string) ([]heldKeylessBucket, error) {
	held, ok := s.Host.Store().(state.ObjectS3HeldBindingStore)
	buckets, bucketsOK := s.Host.Store().(state.ObjectBucketStore)
	if !ok || !bucketsOK {
		return nil, objectstorage.ErrUnavailable
	}
	bindings, err := held.ObjectS3ComputeBindingsHeldBy(ctx, acct.ID, app.ID)
	if err != nil {
		return nil, err
	}
	var out []heldKeylessBucket
	for _, h := range bindings {
		c := h.Credential
		if !c.Keyless || c.Status != state.ObjectS3CredentialStatusActive || !SameDeploymentScope(c.ManagedScope, scope) {
			continue
		}
		bucket, err := buckets.GetObjectBucket(ctx, c.AccountID, h.BucketAppID, c.BucketID)
		if err != nil || bucket.State != "ready" {
			continue
		}
		out = append(out, heldKeylessBucket{binding: c, bucket: bucket})
	}
	return out, nil
}

// keylessBucketNameProblem refuses a second keyless binding, in one
// environment, on a different bucket with the same name: the guest endpoint
// selects a credential by bucket name. except is the binding being converted.
func (s *Service) keylessBucketNameProblem(ctx context.Context, acct state.Account, app state.App, bucket state.ObjectBucket, except string) (*api.Problem, error) {
	held, err := s.heldKeylessBindings(ctx, acct, app, bucket.Scope)
	if err != nil {
		return nil, err
	}
	for _, h := range held {
		if h.binding.ID != except && h.bucket.ID != bucket.ID && strings.EqualFold(h.bucket.Name, bucket.Name) {
			return api.NewProblem(http.StatusConflict, "object_storage_keyless_bucket_name_taken", "Bucket name already bound keyless",
				fmt.Sprintf("app %q already holds a keyless binding on another bucket named %q in scope %q; the credential endpoint selects buckets by name", app.Slug, bucket.Name, bucket.Scope)).
				WithHint("Bind one of the two with a stored key instead (omit --keyless)."), nil
		}
	}
	return nil, nil
}

// ResolveKeylessBinding picks the keyless binding caller holds in scope for
// bucketName (or its only one when bucketName is empty and fallback is
// allowed). found is false when none applies.
func (s *Service) ResolveKeylessBinding(ctx context.Context, acct state.Account, caller state.App, scope, bucketName string, onlyWhenUnnamed bool) (state.ObjectS3Credential, state.ObjectBucket, bool, error) {
	held, err := s.heldKeylessBindings(ctx, acct, caller, scope)
	if err != nil {
		return state.ObjectS3Credential{}, state.ObjectBucket{}, false, err
	}
	if bucketName == "" {
		if !onlyWhenUnnamed || len(held) == 0 {
			return state.ObjectS3Credential{}, state.ObjectBucket{}, false, nil
		}
		if len(held) > 1 {
			return state.ObjectS3Credential{}, state.ObjectBucket{}, false, ErrWorkloadBucketAmbiguous
		}
		return held[0].binding, held[0].bucket, true, nil
	}
	for _, h := range held {
		if strings.EqualFold(h.bucket.Name, bucketName) {
			return h.binding, h.bucket, true, nil
		}
	}
	return state.ObjectS3Credential{}, state.ObjectBucket{}, false, nil
}

// ConvertObjectStorageComputeBindingToKeyless handles
// POST /v1/apps/{slug}/buckets/{bucket}/compute-bindings/{binding}/keyless:
// the binding stops carrying a stored key once the app's instances have
// rolled onto its keyless variables (ADR-20261208152756 §1).
func (s *Service) ConvertObjectStorageComputeBindingToKeyless(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	app, bucket, store, credential, ok := s.loadObjectStorageComputeBinding(w, r, acct)
	if !ok {
		return
	}
	if credential.Status != state.ObjectS3CredentialStatusActive {
		BucketProblem(w, state.ErrNotFound)
		return
	}
	if credential.Keyless {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "object_storage_binding_keyless", "Binding is already keyless",
			"this binding already has no stored key"))
		return
	}
	if prob := s.keylessProblem(acct, app); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	converter, ok := store.(state.ObjectS3KeylessBindingStore)
	if !ok || !s.ObjectStorageSecretSealReady() {
		BucketProblem(w, objectstorage.ErrUnavailable)
		return
	}
	if prob, err := s.keylessBucketNameProblem(r.Context(), acct, app, bucket, credential.ID); err != nil || prob != nil {
		writeKeylessCheck(w, prob, err)
		return
	}
	if pending, err := store.PendingObjectS3CredentialRotation(r.Context(), acct.ID, bucket.ID, credential.ID); err != nil || pending != "" {
		if err == nil {
			err = state.ErrConflict
		}
		BucketProblem(w, err)
		return
	}
	recipients, kid, err := s.Host.StorageCredentialRecipients()
	if err != nil {
		BucketProblem(w, objectstorage.ErrUnavailable)
		return
	}
	// The binding keeps a key so every column and inventory keeps its shape,
	// but it is never delivered and never resolves.
	accessKeyID, secretAccessKey, err := api.GenerateObjectS3Credential()
	if err != nil {
		BucketProblem(w, objectstorage.ErrUnavailable)
		return
	}
	sealed, err := secretbox.SealBytesTo(recipients, s3gateway.CredentialSecretNamespace, []byte(secretAccessKey), 64)
	if err != nil {
		BucketProblem(w, objectstorage.ErrUnavailable)
		return
	}
	rows, err := s.Host.Store().ListAppSecretsInScope(r.Context(), acct.ID, app.ID, credential.ManagedScope)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	defaults := keylessAWSDefaultsAvailable(rows, app)
	values := []struct{ key, value string }{{credential.ManagedPrefix + api.ObjectStorageKeylessCredentialsURISuffix, api.WorkloadObjectCredentialsURL(bucket.Name)}}
	if defaults {
		values = append(values, s.keylessAWSDefaultValues(bucket.Name)...)
	}
	secrets, prob := s.SealObjectStorageBindingValues(acct, app, credential.ID, credential.ManagedScope, values, api.MustLimitsFor(acct.Plan))
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	wakeID := uuid.NewString()
	converted, err := converter.ConvertObjectS3ComputeBindingToKeyless(r.Context(), state.ObjectS3KeylessConversionRequest{
		AccountID: acct.ID, BucketID: bucket.ID, BindingID: credential.ID, WakeID: wakeID,
		AccessKeyID: accessKeyID, SecretSealed: sealed, KID: kid, Secrets: secrets,
	})
	if err != nil {
		BucketProblem(w, err)
		return
	}
	view := viewObjectStorageComputeBinding(converted)
	view.AWSSDKDefaults = defaults
	s.refreshBindingRuntime(w, r, acct, app, bucket, store, credential.ID, wakeID, view, "object_storage.compute_binding_made_keyless")
}

func writeKeylessCheck(w http.ResponseWriter, prob *api.Problem, err error) {
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	BucketProblem(w, err)
}

// refreshBindingRuntime delivers a binding's staged change (a rotation or a
// keyless conversion) to the app: it stamps the runtime configuration,
// invalidates snapshots and queues the rolling refresh that retires the
// previous key, or retires it at once when nothing runs. It writes view as
// the response and emits event.
func (s *Service) refreshBindingRuntime(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, bucket state.ObjectBucket, store state.ObjectS3CredentialBindingStore, bindingID, wakeID string, view api.ObjectStorageComputeBinding, event string) {
	audit := map[string]any{"app_id": app.ID, "bucket_id": bucket.ID, "binding_id": bindingID, "wake_id": wakeID}
	if err := store.StampObjectS3CredentialRotation(r.Context(), app.ID, wakeID); err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not stamp runtime configuration change; retry"))
		return
	}
	if _, err := state.InvalidateAppSnapshotsAtExistingStamp(r.Context(), s.Host.Store(), app.ID); err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not invalidate application snapshots"))
		return
	}
	running, err := s.appHoldsRuntime(r.Context(), app.ID)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	// Resident instances without a live deployment still hold the previous
	// credential: queue the same rolling runtime refresh a live app gets, as
	// managed PostgreSQL rotation does, instead of refusing on every retry
	// while the staged credential waits.
	if !running {
		if err := store.FinalizeObjectS3CredentialRotationsForApp(r.Context(), app.ID, wakeID); err != nil {
			BucketProblem(w, err)
			return
		}
		s.Host.EmitAudit(r.Context(), event, &acct.ID, audit)
		httpkit.WriteJSON(w, http.StatusOK, view)
		return
	}
	claimed := false
	if app.Status == state.AppActive {
		claimed, err = s.Host.ClaimAppRestart(r.Context(), s.Host.Store(), app.ID)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not claim runtime configuration refresh"))
			return
		}
	}
	payload, err := json.Marshal(map[string]string{"app_id": app.ID, "wake_id": wakeID})
	if err == nil {
		err = s.Host.Notify(r.Context(), db.NotifyRuntimeConfigRestart, string(payload))
	}
	if err != nil {
		if claimed {
			if releaseErr := s.Host.ReleaseAppRestartClaim(context.WithoutCancel(r.Context()), s.Host.Store(), app.ID); releaseErr != nil {
				s.Host.Logger().Error("binding refresh: release failed restart claim", "app", app.ID, "err", releaseErr)
			}
		}
		api.WriteProblem(w, api.ErrCapacity("could not queue runtime configuration refresh; retry"))
		return
	}
	s.Host.EmitAudit(r.Context(), event, &acct.ID, audit)
	view.RotationPending = true
	httpkit.WriteJSON(w, http.StatusOK, view)
}

// appHoldsRuntime reports whether app has a live deployment or a resident
// instance that still holds the previous credential.
func (s *Service) appHoldsRuntime(ctx context.Context, appID string) (bool, error) {
	deployments, err := s.Host.Store().ListDeploymentsForApp(ctx, appID, 0, 0)
	if err != nil {
		return false, err
	}
	for _, deployment := range deployments {
		if deployment.Status == state.DeployLive {
			return true, nil
		}
	}
	instances, err := s.Host.Store().ListInstancesForApp(ctx, appID)
	if err != nil {
		return false, err
	}
	for _, instance := range instances {
		if state.State(instance.State).CountsForRAM() {
			return true, nil
		}
	}
	return false, nil
}
