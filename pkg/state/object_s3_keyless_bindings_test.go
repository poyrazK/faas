// adr: 20261208152756 — a keyless binding's own key never resolves; a keyed
// binding switches through the rotation stage; workload credentials issued
// from a binding follow its current permission and prefix and end with it.
package state_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestObjectS3KeylessBindingMem(t *testing.T) {
	objectS3KeylessBindingSuite(t, state.NewMemStore())
}

func TestObjectS3KeylessBindingPG(t *testing.T) {
	st, _ := pgStore(t)
	objectS3KeylessBindingSuite(t, st)
}

func objectS3KeylessBindingSuite(t *testing.T, base state.Store) {
	ctx := context.Background()
	buckets := base.(state.ObjectBucketStore)
	bindings := base.(state.ObjectS3CredentialBindingStore)
	converter := base.(state.ObjectS3KeylessBindingStore)
	workload := base.(state.ObjectWorkloadCredentialStore)
	acct, err := base.CreateAccount(ctx, "s3-keyless-"+uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := base.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "s3-keyless-" + uuid.NewString()[:8], Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	bucketID := uuid.NewString()
	bucket, err := buckets.ReserveObjectBucket(ctx, state.ObjectBucket{ID: bucketID, AccountID: acct.ID, AppID: app.ID, Name: "assets", Scope: "default", Region: "us-east-1",
		BackendID: "provider", BackendFingerprint: strings.Repeat("a", 64), PhysicalName: "gregale-" + strings.ReplaceAll(bucketID, "-", "")}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = buckets.ClaimObjectBucket(ctx, acct.ID, app.ID, bucket.ID, "provision", "provisioning"); err != nil {
		t.Fatal(err)
	}
	if err = buckets.FinishObjectBucket(ctx, bucket.ID, "provision", "ready"); err != nil {
		t.Fatal(err)
	}
	key := func(ch string) string { return "GRGA" + strings.Repeat(ch, 16) }
	const prefix = "GREGALE_S3_ASSETS"
	secret := func(bindingID, name string) state.AppSecret {
		return state.AppSecret{AccountID: acct.ID, AppID: app.ID, Scope: "default", Key: name, Ciphertext: []byte("v-" + name), Kid: "age1", ValueHash: "h", ManagedObjectStorageCredentialID: bindingID}
	}
	settings := []string{prefix + "_ENDPOINT", prefix + "_REGION", prefix + "_BUCKET", prefix + "_ADDRESSING_STYLE"}

	// A keyed binding with its six variables.
	parentID := uuid.NewString()
	var keyedSecrets []state.AppSecret
	for _, name := range append(slices.Clone(settings), prefix+"_ACCESS_KEY_ID", prefix+"_SECRET_ACCESS_KEY") {
		keyedSecrets = append(keyedSecrets, secret(parentID, name))
	}
	parent, err := bindings.CreateObjectS3ComputeBinding(ctx, state.ObjectS3ComputeBindingCreateRequest{Credential: state.ObjectS3Credential{
		ID: parentID, AccountID: acct.ID, BucketID: bucket.ID, AccessKeyID: key("A"), SecretSealed: []byte("seal"), KID: "age1old", Label: "compute",
		Permission: state.ObjectBucketPermissionReadWrite, Status: state.ObjectS3CredentialStatusActive, ManagedAppID: app.ID, ManagedScope: "default", ManagedPrefix: prefix,
		KeyPrefix: "rooms/",
	}, Secrets: keyedSecrets, MaxCredentialsPerBucket: 10, MaxSecretsPerApp: 100})
	if err != nil {
		t.Fatal(err)
	}

	request := func(ch string, names ...string) state.ObjectS3KeylessConversionRequest {
		req := state.ObjectS3KeylessConversionRequest{AccountID: acct.ID, BucketID: bucket.ID, BindingID: parent.ID, WakeID: uuid.NewString(),
			AccessKeyID: key(ch), SecretSealed: []byte("unused"), KID: "age1new"}
		for _, name := range names {
			req.Secrets = append(req.Secrets, secret(parent.ID, name))
		}
		return req
	}
	if _, err := converter.ConvertObjectS3ComputeBindingToKeyless(ctx, request("B", prefix+"_ACCESS_KEY_ID")); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("conversion that keeps a key variable = %v", err)
	}
	if _, err := converter.ConvertObjectS3ComputeBindingToKeyless(ctx, request("B", prefix+"_CREDENTIALS_URI", api.WorkloadCredentialsEnv)); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("conversion with only some AWS defaults = %v", err)
	}
	req := request("B", prefix+"_CREDENTIALS_URI", api.WorkloadCredentialsEnv, api.WorkloadS3EndpointEnv, "AWS_REGION")
	converted, err := converter.ConvertObjectS3ComputeBindingToKeyless(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if !converted.Keyless || converted.AccessKeyID != key("B") || converted.KeyPrefix != "rooms/" {
		t.Fatalf("converted = %+v", converted)
	}
	// The previous key serves until the refresh finishes; the keyless row's
	// own key never does.
	if _, _, err := bindings.ResolveObjectS3Credential(ctx, key("A")); err != nil {
		t.Fatalf("previous key during the refresh: %v", err)
	}
	if _, _, err := bindings.ResolveObjectS3Credential(ctx, key("B")); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("keyless row's key resolves: %v", err)
	}
	rows, err := base.ListAppSecretsInScope(ctx, acct.ID, app.ID, "default")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, row := range rows {
		names = append(names, row.Key)
	}
	if slices.Contains(names, prefix+"_ACCESS_KEY_ID") || slices.Contains(names, prefix+"_SECRET_ACCESS_KEY") || !slices.Contains(names, prefix+"_CREDENTIALS_URI") ||
		!slices.Contains(names, "AWS_REGION") || !slices.Contains(names, prefix+"_BUCKET") {
		t.Fatalf("variables after conversion = %v", names)
	}
	if pending, err := bindings.PendingObjectS3CredentialRotation(ctx, acct.ID, bucket.ID, parent.ID); err != nil || pending != req.WakeID {
		t.Fatalf("pending after conversion = %q, %v", pending, err)
	}
	if _, err := converter.ConvertObjectS3ComputeBindingToKeyless(ctx, request("C", prefix+"_CREDENTIALS_URI")); err == nil {
		t.Fatal("converted a keyless binding again")
	}
	if err := bindings.FinalizeObjectS3CredentialRotationsForApp(ctx, app.ID, req.WakeID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := bindings.ResolveObjectS3Credential(ctx, key("A")); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("previous key after the refresh: %v", err)
	}

	// A workload credential issued from the binding takes the binding's
	// current scope and ends with it.
	dep, err := base.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + uuid.NewString(), Status: state.DeployLive})
	if err != nil {
		t.Fatal(err)
	}
	nodeID := state.DefaultLocalNodeName
	if pg, ok := base.(*state.PgStore); ok {
		nodeID = resolveDefaultLocal(t, ctx, pg)
	}
	instance, err := base.CreateInstanceWithMode(ctx, app.ID, dep.ID, string(state.StateRunning), 512, nodeID, uuid.NewString(), "service")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	issued := state.ObjectWorkloadCredential{ID: uuid.NewString(), AccountID: acct.ID, BucketID: bucket.ID, CallerAppID: app.ID, InstanceID: instance.ID,
		AccessKeyID:  state.ObjectWorkloadCredentialAccessKeyPrefix + strings.Repeat("K", 20-len(state.ObjectWorkloadCredentialAccessKeyPrefix)),
		SecretSealed: []byte("seal"), KID: "age1", Permission: state.ObjectBucketPermissionRead, KeyPrefix: "elsewhere/", BindingID: parent.ID,
		CreatedAt: now, ExpiresAt: now.Add(api.WorkloadObjectCredentialTTL)}
	if err := workload.CreateObjectWorkloadCredential(ctx, issued); err != nil {
		t.Fatal(err)
	}
	resolved, _, err := bindings.ResolveObjectS3Credential(ctx, issued.AccessKeyID)
	if err != nil || resolved.Permission != state.ObjectBucketPermissionReadWrite || resolved.KeyPrefix != "rooms/" {
		t.Fatalf("workload credential = %+v, %v; want the binding's read_write on rooms/", resolved, err)
	}
	// uses: reconcile leaves binding-issued credentials alone.
	if live, err := workload.ListLiveObjectWorkloadCredentials(ctx, app.ID); err != nil || len(live) != 0 {
		t.Fatalf("uses: reconcile sees binding credentials: %v, %v", live, err)
	}
	if _, err := bindings.RevokeObjectS3ComputeBinding(ctx, acct.ID, bucket.ID, parent.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := bindings.ResolveObjectS3Credential(ctx, issued.AccessKeyID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("workload credential after the binding was revoked: %v", err)
	}
}
