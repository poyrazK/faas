package object

import (
	"cmp"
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
	return s.keylessValuesAt(s.Host.ObjectStorage().PublicEndpoint, prefix, bucketName, withDefaults)
}

func (s *Service) keylessValuesAt(endpoint, prefix, bucketName string, withDefaults bool) []struct{ key, value string } {
	region := s.Host.ObjectStorage().PublicRegion
	uri := api.WorkloadObjectCredentialsURL(bucketName)
	values := []struct{ key, value string }{
		{prefix + "_ENDPOINT", endpoint}, {prefix + "_REGION", region}, {prefix + "_BUCKET", bucketName},
		{prefix + "_ADDRESSING_STYLE", "path"}, {prefix + api.ObjectStorageKeylessCredentialsURISuffix, uri},
	}
	if withDefaults {
		values = append(values, s.keylessAWSDefaultsAt(endpoint, bucketName)...)
	}
	return values
}

// keylessAWSDefaultValues are the AWS SDK defaults for bucketName.
func (s *Service) keylessAWSDefaultValues(bucketName string) []struct{ key, value string } {
	return s.keylessAWSDefaultsAt(s.Host.ObjectStorage().PublicEndpoint, bucketName)
}

func (s *Service) keylessAWSDefaultsAt(endpoint, bucketName string) []struct{ key, value string } {
	return []struct{ key, value string }{
		{api.WorkloadCredentialsEnv, api.WorkloadObjectCredentialsURL(bucketName)},
		{api.WorkloadS3EndpointEnv, endpoint},
		{"AWS_REGION", s.Host.ObjectStorage().PublicRegion},
	}
}

// KeylessBindingValuesAt are a keyless binding's variables on bucketName at
// endpoint, with the AWS SDK defaults when withDefaults: a captured clone's
// copy sets exactly what its source binding set.
func (s *Service) KeylessBindingValuesAt(endpoint, prefix, bucketName string, withDefaults bool) []struct{ key, value string } {
	return s.keylessValuesAt(endpoint, prefix, bucketName, withDefaults)
}

// CloneBindingSecretValues are the variables an environment clone gives
// its copy of source, a binding in source.ManagedScope, on bucketName at
// endpoint. A keyless source copies as keyless, with the AWS SDK defaults
// when the source binding set them; otherwise the copy carries the new key.
func (s *Service) CloneBindingSecretValues(ctx context.Context, source state.ObjectS3Credential, endpoint, bucketName, accessKeyID, secretAccessKey string) ([]struct{ key, value string }, error) {
	if !source.Keyless {
		return ObjectStorageBindingSecretValues(ObjectStorageBindingSecretKeys(source.ManagedPrefix), endpoint,
			s.Host.ObjectStorage().PublicRegion, bucketName, accessKeyID, secretAccessKey), nil
	}
	rows, err := s.Host.Store().ListAppSecretsInScope(ctx, source.AccountID, source.ManagedAppID, source.ManagedScope)
	if err != nil {
		return nil, fmt.Errorf("read source binding variables: %w", err)
	}
	return s.keylessValuesAt(endpoint, source.ManagedPrefix, bucketName, ownsAWSDefaults(rows, source.ID)), nil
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
// that own the AWS SDK credentials variable among their environment's secrets.
func (s *Service) markAWSSDKDefaults(ctx context.Context, acct state.Account, app state.App, views []api.ObjectStorageComputeBinding) {
	secrets := map[string][]state.AppSecret{}
	for i := range views {
		if !views[i].Keyless {
			continue
		}
		rows, read := secrets[views[i].Scope]
		if !read {
			// The flag is informational; the variables are what the app reads.
			rows, _ = s.Host.Store().ListAppSecretsInScope(ctx, acct.ID, app.ID, views[i].Scope)
			secrets[views[i].Scope] = rows
		}
		views[i].AWSSDKDefaults = ownsAWSDefaults(rows, views[i].ID)
	}
}

// ownsAWSDefaults reports whether bindingID set the AWS SDK defaults in rows,
// its environment's secrets.
func ownsAWSDefaults(rows []state.AppSecret, bindingID string) bool {
	return slices.ContainsFunc(rows, func(row state.AppSecret) bool {
		return row.Key == api.WorkloadCredentialsEnv && row.ManagedObjectStorageCredentialID == bindingID
	})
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

// preferScope drops a bucket's binding in the other production lane when scope
// has its own: while a first production release starts, an app holds one in
// both. An app in a production release (released) uses only scope's own ones, so
// revoking its production binding does not fall back to the replaced one.
func preferScope(held []heldKeylessBucket, scope string, released bool) []heldKeylessBucket {
	scope = cmp.Or(scope, api.DefaultEnvScope)
	own := map[string]bool{}
	for _, h := range held {
		if cmp.Or(h.binding.ManagedScope, api.DefaultEnvScope) == scope {
			own[h.bucket.ID] = true
		}
	}
	return slices.DeleteFunc(held, func(h heldKeylessBucket) bool {
		return (released || own[h.bucket.ID]) && cmp.Or(h.binding.ManagedScope, api.DefaultEnvScope) != scope
	})
}

// ResolveKeylessBinding picks the keyless binding caller holds in scope for
// bucketName (or its only one when bucketName is empty and fallback is
// allowed). found is false when none applies.
func (s *Service) ResolveKeylessBinding(ctx context.Context, acct state.Account, caller state.App, scope, bucketName string, onlyWhenUnnamed bool) (state.ObjectS3Credential, state.ObjectBucket, bool, error) {
	held, err := s.heldKeylessBindings(ctx, acct, caller, scope)
	if err != nil {
		return state.ObjectS3Credential{}, state.ObjectBucket{}, false, err
	}
	released, err := state.AppInProductionRelease(ctx, s.Host.Store(), caller)
	if err != nil {
		return state.ObjectS3Credential{}, state.ObjectBucket{}, false, err
	}
	held = preferScope(held, scope, released)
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
	pending, err := store.PendingObjectS3CredentialRotation(r.Context(), acct.ID, bucket.ID, credential.ID)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	if credential.Keyless {
		s.retryKeylessConversion(w, r, acct, app, bucket, store, credential, pending)
		return
	}
	if pending != "" {
		BucketProblem(w, state.ErrConflict)
		return
	}
	converter, prob, err := s.keylessConversionCheck(r.Context(), acct, app, bucket, store, credential)
	if err != nil || prob != nil {
		writeKeylessCheck(w, prob, err)
		return
	}
	req, defaults, prob, err := s.keylessConversionRequest(r.Context(), acct, app, bucket, credential)
	if err != nil || prob != nil {
		writeKeylessCheck(w, prob, err)
		return
	}
	converted, err := converter.ConvertObjectS3ComputeBindingToKeyless(r.Context(), req)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	view := viewObjectStorageComputeBinding(converted)
	view.AWSSDKDefaults = defaults
	s.refreshBindingRuntime(w, r, acct, app, bucket, store, credential.ID, req.WakeID, view, "object_storage.compute_binding_made_keyless")
}

// retryKeylessConversion answers a conversion of a binding that is already
// keyless. A conversion whose runtime refresh failed after the binding
// changed left its wake pending: deliver it again rather than leave the
// app's instances on the retired key until something else restarts them.
func (s *Service) retryKeylessConversion(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, bucket state.ObjectBucket,
	store state.ObjectS3CredentialBindingStore, credential state.ObjectS3Credential, pending string) {
	if pending == "" {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "object_storage_binding_keyless", "Binding is already keyless",
			"this binding already has no stored key"))
		return
	}
	views := []api.ObjectStorageComputeBinding{viewObjectStorageComputeBinding(credential)}
	s.markAWSSDKDefaults(r.Context(), acct, app, views)
	s.refreshBindingRuntime(w, r, acct, app, bucket, store, credential.ID, pending, views[0], "object_storage.compute_binding_made_keyless")
}

// keylessConversionCheck refuses a conversion the account, the store or the
// bucket's name cannot carry.
func (s *Service) keylessConversionCheck(ctx context.Context, acct state.Account, app state.App, bucket state.ObjectBucket,
	store state.ObjectS3CredentialBindingStore, credential state.ObjectS3Credential) (state.ObjectS3KeylessBindingStore, *api.Problem, error) {
	if prob := s.keylessProblem(acct, app); prob != nil {
		return nil, prob, nil
	}
	converter, ok := store.(state.ObjectS3KeylessBindingStore)
	if !ok || !s.ObjectStorageSecretSealReady() {
		return nil, nil, objectstorage.ErrUnavailable
	}
	prob, err := s.keylessBucketNameProblem(ctx, acct, app, bucket, credential.ID)
	return converter, prob, err
}

// keylessConversionRequest mints the binding's undelivered key and seals its
// keyless variables. defaults reports whether they include the AWS SDK ones.
func (s *Service) keylessConversionRequest(ctx context.Context, acct state.Account, app state.App, bucket state.ObjectBucket,
	credential state.ObjectS3Credential) (req state.ObjectS3KeylessConversionRequest, defaults bool, prob *api.Problem, err error) {
	rows, err := s.Host.Store().ListAppSecretsInScope(ctx, acct.ID, app.ID, credential.ManagedScope)
	if err != nil {
		return req, false, nil, err
	}
	uriKey := credential.ManagedPrefix + api.ObjectStorageKeylessCredentialsURISuffix
	if slices.ContainsFunc(rows, func(row state.AppSecret) bool { return row.Key == uriKey }) {
		return req, false, api.NewProblem(http.StatusConflict, "object_storage_binding_secret_conflict", "Binding variable already exists",
			fmt.Sprintf("The app already has %s in scope %q, so this binding's keyless variables would collide.", uriKey, credential.ManagedScope)).
			WithHint("Remove the existing variable, or bind the bucket again with another prefix and --keyless."), nil
	}
	recipients, kid, err := s.Host.StorageCredentialRecipients()
	if err != nil {
		return req, false, nil, objectstorage.ErrUnavailable
	}
	// The binding keeps a key so every column and inventory keeps its shape,
	// but it is never delivered and never resolves.
	accessKeyID, secretAccessKey, err := api.GenerateObjectS3Credential()
	if err != nil {
		return req, false, nil, objectstorage.ErrUnavailable
	}
	sealed, err := secretbox.SealBytesTo(recipients, s3gateway.CredentialSecretNamespace, []byte(secretAccessKey), 64)
	if err != nil {
		return req, false, nil, objectstorage.ErrUnavailable
	}
	defaults = keylessAWSDefaultsAvailable(rows, app)
	values := []struct{ key, value string }{{uriKey, api.WorkloadObjectCredentialsURL(bucket.Name)}}
	if defaults {
		values = append(values, s.keylessAWSDefaultValues(bucket.Name)...)
	}
	secrets, prob := s.SealObjectStorageBindingValues(acct, app, credential.ID, credential.ManagedScope, values, api.MustLimitsFor(acct.Plan))
	if prob != nil {
		return req, false, prob, nil
	}
	return state.ObjectS3KeylessConversionRequest{
		AccountID: acct.ID, BucketID: bucket.ID, BindingID: credential.ID, WakeID: uuid.NewString(),
		AccessKeyID: accessKeyID, SecretSealed: sealed, KID: kid, Secrets: secrets,
	}, defaults, nil, nil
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
	if prob := s.queueBindingRefresh(r.Context(), app, wakeID); prob != nil {
		api.WriteProblem(w, prob)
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

// queueBindingRefresh claims the app's restart when it is active and queues
// the rolling runtime refresh for wakeID, releasing the claim if it cannot.
func (s *Service) queueBindingRefresh(ctx context.Context, app state.App, wakeID string) *api.Problem {
	claimed := false
	if app.Status == state.AppActive {
		var err error
		claimed, err = s.Host.ClaimAppRestart(ctx, s.Host.Store(), app.ID)
		if err != nil {
			return api.ErrCapacity("could not claim runtime configuration refresh")
		}
	}
	payload, err := json.Marshal(map[string]string{"app_id": app.ID, "wake_id": wakeID})
	if err == nil {
		err = s.Host.Notify(ctx, db.NotifyRuntimeConfigRestart, string(payload))
	}
	if err != nil {
		if claimed {
			if releaseErr := s.Host.ReleaseAppRestartClaim(context.WithoutCancel(ctx), s.Host.Store(), app.ID); releaseErr != nil {
				s.Host.Logger().Error("binding refresh: release failed restart claim", "app", app.ID, "err", releaseErr)
			}
		}
		return api.ErrCapacity("could not queue runtime configuration refresh; retry")
	}
	return nil
}
