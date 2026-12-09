// adr: 20261208152756 — a keyless bucket binding gives an app the bucket
// without a stored key: its instances trade their workload identity for a
// 30-minute credential, only in the binding's environment, and revoking the
// binding stops every credential issued from it.
package apidserver_test

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
)

func TestKeylessBucketBindingIssuesInItsEnvironment(t *testing.T) {
	_, restore := apidserver.WithTestIdentities(t)
	defer restore()
	e := apidserver.SetupSecrets(t, api.PlanPro)
	server, store, acct := *e.S(), *e.Store(), *e.Acct()
	ctx := t.Context()
	if err := (*server.RuntimeConfig()).Apply(apidserver.RuntimeConfigS3, json.RawMessage("true")); err != nil {
		t.Fatal(err)
	}
	server.WithObjectStorage(apidserver.ObjectRegistry(t, newStorageTestObjectProvider(map[string][]byte{}, nil), newStorageTestObjectProvider(nil, nil), "external"))
	if rec := e.Do(t, http.MethodPost, "/v1/apps", api.CreateAppRequest{Slug: "web"}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create app: %d %s", rec.Code, rec.Body.String())
	}
	app, err := store.AppBySlug(ctx, "web")
	if err != nil {
		t.Fatal(err)
	}
	assets := apidserver.BucketResponse(t, e.Do(t, http.MethodPost, "/v1/apps/web/buckets", map[string]any{"name": "assets"}, nil), 201)
	logs := apidserver.BucketResponse(t, e.Do(t, http.MethodPost, "/v1/apps/web/buckets", map[string]any{"name": "logs"}, nil), 201)
	bind := func(bucketID string, req api.CreateObjectStorageComputeBindingRequest) (int, api.ObjectStorageComputeBinding, api.Problem) {
		t.Helper()
		rec := e.Do(t, http.MethodPost, "/v1/apps/web/buckets/"+bucketID+"/compute-bindings", req, nil)
		var binding api.ObjectStorageComputeBinding
		var problem api.Problem
		_ = json.Unmarshal(rec.Body.Bytes(), &binding)
		_ = json.Unmarshal(rec.Body.Bytes(), &problem)
		return rec.Code, binding, problem
	}
	keyless := api.CreateObjectStorageComputeBindingRequest{Permission: api.ObjectBucketPermissionReadWrite, Keyless: true}

	// A preview capability: refused until it is released to the account.
	if err := server.InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.WithCapabilityGate(nil) })
	if code, _, problem := bind(assets.ID, keyless); code != http.StatusForbidden || problem.Code != "object_storage_keyless_unavailable" {
		t.Fatalf("unreleased keyless bind: %d %+v", code, problem)
	}
	server.SeedPlatformFlag(capabilityFlag(t, api.ObjectStorageKeylessCapability), platformflags.FromAccountList(true, false, []string{acct.ID}))

	code, created, problem := bind(assets.ID, keyless)
	if code != http.StatusCreated || !created.Keyless || !created.AWSSDKDefaults || created.SecretKeys.AccessKeyID != "" ||
		created.SecretKeys.SecretAccessKey != "" || created.SecretKeys.CredentialsURI != "GREGALE_S3_ASSETS_CREDENTIALS_URI" {
		t.Fatalf("keyless bind: %d %+v %+v", code, created, problem)
	}
	values := scopeSecretKeys(t, store, acct.ID, app.ID)
	for _, want := range []string{"GREGALE_S3_ASSETS_ENDPOINT", "GREGALE_S3_ASSETS_REGION", "GREGALE_S3_ASSETS_BUCKET", "GREGALE_S3_ASSETS_ADDRESSING_STYLE",
		"GREGALE_S3_ASSETS_CREDENTIALS_URI", api.WorkloadCredentialsEnv, api.WorkloadS3EndpointEnv, "AWS_REGION"} {
		if !slices.Contains(values, want) {
			t.Errorf("keyless binding did not set %s (have %v)", want, values)
		}
	}
	if slices.Contains(values, "GREGALE_S3_ASSETS_ACCESS_KEY_ID") || slices.Contains(values, "GREGALE_S3_ASSETS_SECRET_ACCESS_KEY") {
		t.Fatalf("keyless binding delivered a key: %v", values)
	}
	// The row keeps a key for its shape, but that key never authenticates.
	if _, _, err := store.ResolveObjectS3Credential(ctx, created.Credential.AccessKeyID); err == nil {
		t.Fatal("a keyless binding's stored key resolves")
	}
	if rec := e.Do(t, http.MethodPost, "/v1/apps/web/buckets/"+assets.ID+"/compute-bindings/"+created.ID+"/rotate", struct{}{}, nil); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), "object_storage_binding_keyless") {
		t.Fatalf("rotate keyless binding: %d %s", rec.Code, rec.Body.String())
	}

	// A keyed binding switches in place; the AWS defaults already belong to
	// the first keyless binding, so this one leaves them alone.
	code, keyed, problem := bind(logs.ID, api.CreateObjectStorageComputeBindingRequest{Permission: api.ObjectBucketPermissionRead})
	if code != http.StatusCreated || keyed.Keyless {
		t.Fatalf("keyed bind: %d %+v %+v", code, keyed, problem)
	}
	rec := e.Do(t, http.MethodPost, "/v1/apps/web/buckets/"+logs.ID+"/compute-bindings/"+keyed.ID+"/keyless", struct{}{}, nil)
	var converted api.ObjectStorageComputeBinding
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &converted) != nil || !converted.Keyless || converted.AWSSDKDefaults ||
		converted.SecretKeys.CredentialsURI != "GREGALE_S3_LOGS_CREDENTIALS_URI" {
		t.Fatalf("convert to keyless: %d %s", rec.Code, rec.Body.String())
	}
	values = scopeSecretKeys(t, store, acct.ID, app.ID)
	if slices.Contains(values, "GREGALE_S3_LOGS_ACCESS_KEY_ID") || !slices.Contains(values, "GREGALE_S3_LOGS_CREDENTIALS_URI") {
		t.Fatalf("converted binding variables: %v", values)
	}
	// Nothing ran, so the old key retired at once.
	if _, _, err := store.ResolveObjectS3Credential(ctx, keyed.Credential.AccessKeyID); err == nil {
		t.Fatal("the switched binding's old key still resolves")
	}
	if rec := e.Do(t, http.MethodPost, "/v1/apps/web/buckets/"+logs.ID+"/compute-bindings/"+keyed.ID+"/keyless", struct{}{}, nil); rec.Code != http.StatusConflict {
		t.Fatalf("convert twice: %d %s", rec.Code, rec.Body.String())
	}

	// A live production instance trades its workload identity for a
	// credential scoped like the binding, with no uses: grant and the
	// cross-app-bindings flag off.
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
		ImageDigest: "sha256:" + uuid.NewString(), Status: state.DeployLive})
	if err != nil {
		t.Fatal(err)
	}
	instance, err := store.CreateInstanceWithMode(ctx, app.ID, dep.ID, string(state.StateRunning), 256, "default-local", "", "")
	if err != nil {
		t.Fatal(err)
	}
	signer := workloadSigner(t, server.WorkloadVerifier())
	issue := func(environment, bucket string) (int, api.ObjectWorkloadCredentialResponse, api.Problem) {
		t.Helper()
		token, err := signer.MintEnvironment(time.Now(), acct.ID, app.ID, instance.ID, environment, workloadidentity.BindingsAudience)
		if err != nil {
			t.Fatal(err)
		}
		rec := e.Do(t, http.MethodPost, "/v1/workload/object-storage/credentials", api.ObjectWorkloadCredentialRequest{Bucket: bucket},
			map[string]string{"Authorization": "Bearer " + token.AccessToken})
		var resp api.ObjectWorkloadCredentialResponse
		var problem api.Problem
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		_ = json.Unmarshal(rec.Body.Bytes(), &problem)
		return rec.Code, resp, problem
	}
	code, resp, problem := issue("", "assets")
	if code != http.StatusOK || !strings.HasPrefix(resp.AccessKeyID, state.ObjectWorkloadCredentialAccessKeyPrefix) || resp.Bucket != "assets" ||
		time.Until(resp.Expiration) > api.WorkloadObjectCredentialTTL || time.Until(resp.Expiration) < api.WorkloadObjectCredentialTTL-time.Minute {
		t.Fatalf("issue: %d %+v %+v", code, resp, problem)
	}
	credential, resolved, err := store.ResolveObjectS3Credential(ctx, resp.AccessKeyID)
	if err != nil || resolved.ID != assets.ID || credential.Permission != api.ObjectBucketPermissionReadWrite || credential.ManagedAppID != app.ID {
		t.Fatalf("resolved = %+v on %s (%v)", credential, resolved.ID, err)
	}
	if code, resp, problem := issue("production", "logs"); code != http.StatusOK || resp.Bucket != "logs" {
		t.Fatalf("issue for the switched binding: %d %+v %+v", code, resp, problem)
	}
	// Two keyless bindings and no bucket named: the request is ambiguous.
	if code, _, problem := issue("", ""); code != http.StatusBadRequest || problem.Code != api.CodeWorkloadBucketRequired {
		t.Fatalf("unnamed with two bindings: %d %+v", code, problem)
	}
	if code, _, problem := issue("", "thumbnails"); code != http.StatusForbidden || problem.Code != apidserver.CodeBindingNotGranted {
		t.Fatalf("unbound bucket: %d %+v", code, problem)
	}
	// The token's environment must be the one the instance runs.
	if code, _, _ := issue("staging", "assets"); code != http.StatusForbidden {
		t.Fatalf("staging token for a production instance: %d", code)
	}

	// Revoking the binding stops its credentials at once.
	if rec := e.Do(t, http.MethodDelete, "/v1/apps/web/buckets/"+assets.ID+"/compute-bindings/"+created.ID, nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke: %d %s", rec.Code, rec.Body.String())
	}
	if _, _, err := store.ResolveObjectS3Credential(ctx, resp.AccessKeyID); err == nil {
		t.Fatal("a credential outlived its keyless binding")
	}
}

// A staging deployment's keyless binding serves its staging instances, and
// never a production one.
func TestKeylessBucketBindingStaysInItsEnvironment(t *testing.T) {
	_, restore := apidserver.WithTestIdentities(t)
	defer restore()
	e := apidserver.SetupSecrets(t, api.PlanPro)
	server, store, acct := *e.S(), *e.Store(), *e.Acct()
	ctx := t.Context()
	if err := (*server.RuntimeConfig()).Apply(apidserver.RuntimeConfigS3, json.RawMessage("true")); err != nil {
		t.Fatal(err)
	}
	server.WithObjectStorage(apidserver.ObjectRegistry(t, newStorageTestObjectProvider(map[string][]byte{}, nil), newStorageTestObjectProvider(nil, nil), "external"))
	if rec := e.Do(t, http.MethodPost, "/v1/apps", api.CreateAppRequest{Slug: "web"}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create app: %d %s", rec.Code, rec.Body.String())
	}
	app, err := store.AppBySlug(ctx, "web")
	if err != nil {
		t.Fatal(err)
	}
	bucket := apidserver.BucketResponse(t, e.Do(t, http.MethodPost, "/v1/apps/web/buckets", map[string]any{"name": "uploads", "scope": "staging"}, nil), 201)
	rec := e.Do(t, http.MethodPost, "/v1/apps/web/buckets/"+bucket.ID+"/compute-bindings",
		api.CreateObjectStorageComputeBindingRequest{Permission: api.ObjectBucketPermissionWrite, Keyless: true}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("staging keyless bind: %d %s", rec.Code, rec.Body.String())
	}
	signer := workloadSigner(t, server.WorkloadVerifier())
	issue := func(scope string) (int, api.Problem) {
		t.Helper()
		dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, Scope: scope,
			ImageDigest: "sha256:" + uuid.NewString(), Status: state.DeployLive})
		if err != nil {
			t.Fatal(err)
		}
		instance, err := store.CreateInstanceWithMode(ctx, app.ID, dep.ID, string(state.StateRunning), 256, "default-local", "", "")
		if err != nil {
			t.Fatal(err)
		}
		token, err := signer.MintEnvironment(time.Now(), acct.ID, app.ID, instance.ID, scope, workloadidentity.BindingsAudience)
		if err != nil {
			t.Fatal(err)
		}
		rec := e.Do(t, http.MethodPost, "/v1/workload/object-storage/credentials", api.ObjectWorkloadCredentialRequest{Bucket: "uploads"},
			map[string]string{"Authorization": "Bearer " + token.AccessToken})
		var problem api.Problem
		_ = json.Unmarshal(rec.Body.Bytes(), &problem)
		return rec.Code, problem
	}
	if code, problem := issue("staging"); code != http.StatusOK {
		t.Fatalf("staging instance: %d %+v", code, problem)
	}
	if code, problem := issue(""); code != http.StatusForbidden || problem.Code != apidserver.CodeBindingNotGranted {
		t.Fatalf("production instance on a staging binding: %d %+v", code, problem)
	}
}

// A switch whose rolling refresh is still pending is delivered again on a
// retry rather than refused, and a switch whose credentials URL variable is
// already taken says which variable collides.
func TestKeylessBucketBindingSwitchRetriesAndConflicts(t *testing.T) {
	_, restore := apidserver.WithTestIdentities(t)
	defer restore()
	e := apidserver.SetupSecrets(t, api.PlanPro)
	server, store := *e.S(), *e.Store()
	ctx := t.Context()
	if err := (*server.RuntimeConfig()).Apply(apidserver.RuntimeConfigS3, json.RawMessage("true")); err != nil {
		t.Fatal(err)
	}
	server.WithObjectStorage(apidserver.ObjectRegistry(t, newStorageTestObjectProvider(map[string][]byte{}, nil), newStorageTestObjectProvider(nil, nil), "external"))
	if rec := e.Do(t, http.MethodPost, "/v1/apps", api.CreateAppRequest{Slug: "web"}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create app: %d %s", rec.Code, rec.Body.String())
	}
	app, err := store.AppBySlug(ctx, "web")
	if err != nil {
		t.Fatal(err)
	}
	bindKeyed := func(name string) (string, api.ObjectStorageComputeBinding) {
		t.Helper()
		bucket := apidserver.BucketResponse(t, e.Do(t, http.MethodPost, "/v1/apps/web/buckets", map[string]any{"name": name}, nil), 201)
		rec := e.Do(t, http.MethodPost, "/v1/apps/web/buckets/"+bucket.ID+"/compute-bindings",
			api.CreateObjectStorageComputeBindingRequest{Permission: api.ObjectBucketPermissionRead}, nil)
		var binding api.ObjectStorageComputeBinding
		if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &binding) != nil {
			t.Fatalf("bind %s: %d %s", name, rec.Code, rec.Body.String())
		}
		return bucket.ID, binding
	}
	convert := func(bucketID, bindingID string) (int, api.ObjectStorageComputeBinding, string) {
		t.Helper()
		rec := e.Do(t, http.MethodPost, "/v1/apps/web/buckets/"+bucketID+"/compute-bindings/"+bindingID+"/keyless", struct{}{}, nil)
		var binding api.ObjectStorageComputeBinding
		_ = json.Unmarshal(rec.Body.Bytes(), &binding)
		return rec.Code, binding, rec.Body.String()
	}

	clash, clashBinding := bindKeyed("clash")
	if rec := e.Do(t, http.MethodPut, "/v1/apps/web/secrets/GREGALE_S3_CLASH_CREDENTIALS_URI", api.PutAppSecretRequest{Value: "mine"}, nil); rec.Code >= 300 {
		t.Fatalf("set secret: %d %s", rec.Code, rec.Body.String())
	}
	if code, _, body := convert(clash, clashBinding.ID); code != http.StatusConflict ||
		!strings.Contains(body, "object_storage_binding_secret_conflict") || !strings.Contains(body, "GREGALE_S3_CLASH_CREDENTIALS_URI") {
		t.Fatalf("switch onto a taken variable: %d %s", code, body)
	}

	// A live deployment keeps the refresh pending: nothing here finishes it.
	if _, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
		ImageDigest: "sha256:" + uuid.NewString(), Status: state.DeployLive}); err != nil {
		t.Fatal(err)
	}
	assets, binding := bindKeyed("assets")
	code, first, body := convert(assets, binding.ID)
	if code != http.StatusOK || !first.Keyless || !first.RotationPending {
		t.Fatalf("switch: %d %s", code, body)
	}
	if code, again, body := convert(assets, binding.ID); code != http.StatusOK || !again.Keyless || !again.RotationPending {
		t.Fatalf("retry a pending switch: %d %s", code, body)
	}
}

func scopeSecretKeys(t *testing.T, store state.Store, accountID, appID string) []string {
	t.Helper()
	rows, err := store.ListAppSecretsInScope(t.Context(), accountID, appID, state.DefaultEnvScope)
	if err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(rows))
	for _, row := range rows {
		keys = append(keys, row.Key)
	}
	return keys
}

// workloadSigner installs a fresh workload-identity verifier in verifier and
// returns the signer its tokens must come from.
func workloadSigner(t *testing.T, verifier **workloadidentity.Verifier) *workloadidentity.Signer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := workloadidentity.NewSigner(key, workloadidentity.DefaultIssuer, "keyless-test", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if *verifier, err = workloadidentity.NewVerifier(signer.JWKS(), workloadidentity.DefaultIssuer); err != nil {
		t.Fatal(err)
	}
	return signer
}
