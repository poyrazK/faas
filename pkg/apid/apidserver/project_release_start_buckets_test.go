package apidserver_test

// adr: 20261223170000

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/object"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

// An app bound to buckets gets its own production keys on the same buckets,
// which move to production with it; a failed start revokes the keys again.
func TestProjectReleaseStartMovesBuckets(t *testing.T) {
	_, restore := apidserver.WithTestIdentities(t)
	defer restore()
	e := apidserver.SetupSecrets(t, api.PlanPro)
	store, acct, srv := *e.Store(), *e.Acct(), *e.S()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must((*srv.RuntimeConfig()).Apply(apidserver.RuntimeConfigS3, json.RawMessage(`true`)))
	must((*srv.RuntimeConfig()).Apply(apidserver.RuntimeConfigProjectReleaseStart, json.RawMessage(`true`)))
	provider := newStorageTestObjectProvider(map[string][]byte{}, nil)
	srv.WithObjectStorage(apidserver.ObjectRegistry(t, provider, newStorageTestObjectProvider(nil, nil), "external"))

	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "bucket-shop"})
	must(err)
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, OrgID: project.OrgID, ProjectID: project.ID, Slug: "bucket-shop-api", WorkloadName: "bucket-shop-api",
		Type: state.AppTypeApp, RAMMB: 256, Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}})
	must(err)
	source, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "default", Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("d", 64)})
	must(err)
	must(store.SetDeploymentRootfs(ctx, source.ID, "/srv/first.ext4", "rootfs/first", 4096))
	must(store.MarkDeploymentLive(ctx, source.ID))
	const buckets = "/v1/apps/bucket-shop-api/buckets"
	bind := func(bucketID string, req api.CreateObjectStorageComputeBindingRequest) {
		t.Helper()
		if rec := e.Do(t, http.MethodPost, buckets+"/"+bucketID+"/compute-bindings", req, nil); rec.Code != http.StatusCreated {
			t.Fatalf("bind = %d %s", rec.Code, rec.Body)
		}
	}
	assets := apidserver.BucketResponse(t, e.Do(t, http.MethodPost, buckets, map[string]any{"name": "assets"}, nil), http.StatusCreated)
	logs := apidserver.BucketResponse(t, e.Do(t, http.MethodPost, buckets, map[string]any{"name": "logs"}, nil), http.StatusCreated)
	bind(assets.ID, api.CreateObjectStorageComputeBindingRequest{Permission: api.ObjectBucketPermissionReadWrite, Prefix: "ASSETS"})
	bind(logs.ID, api.CreateObjectStorageComputeBindingRequest{Permission: api.ObjectBucketPermissionRead, Prefix: "LOGS", Keyless: true})

	// newBuckets is where the bucket list says a bucket without a scope belongs.
	newBuckets := func() string {
		t.Helper()
		var list api.ObjectBucketList
		must(json.Unmarshal(e.Do(t, http.MethodGet, buckets, nil, nil).Body.Bytes(), &list))
		return list.DefaultScope
	}
	if got := newBuckets(); got != api.DefaultEnvScope {
		t.Fatalf("default scope before the start = %q", got)
	}
	// keys returns prefix/scope/permission of the app's active bindings.
	keys := func() (out []string) {
		t.Helper()
		for _, id := range []string{assets.ID, logs.ID} {
			credentials, err := store.ListObjectS3Credentials(ctx, acct.ID, id)
			must(err)
			for _, c := range credentials {
				out = append(out, c.ManagedPrefix+"/"+c.ManagedScope+"/"+c.Permission)
			}
		}
		slices.Sort(out)
		return out
	}
	names := func(scope string) (out []string) {
		t.Helper()
		secrets, err := store.ListAppSecretsInScope(ctx, acct.ID, app.ID, scope)
		must(err)
		for _, s := range secrets {
			out = append(out, s.Key)
		}
		slices.Sort(out)
		return out
	}
	before, variables := keys(), names("default")
	if len(before) != 2 || !slices.Contains(variables, "ASSETS_SECRET_ACCESS_KEY") || !slices.Contains(variables, api.WorkloadCredentialsEnv) {
		t.Fatalf("bindings = %v, variables %v", before, variables)
	}

	const path = "/v1/projects/bucket-shop/environments/production/release-sets/start"
	planned := func() (plan api.ProjectReleaseStartPlan) {
		t.Helper()
		rec := e.Do(t, http.MethodGet, path, nil, nil)
		if err := json.Unmarshal(rec.Body.Bytes(), &plan); err != nil || rec.Code != http.StatusOK || !plan.Ready {
			t.Fatalf("plan = %d %s", rec.Code, rec.Body)
		}
		return plan
	}
	plan := planned()
	if got := plan.Apps[0]; !slices.Equal(got.BucketBindings, []string{"ASSETS", "LOGS"}) || len(got.Secrets) != 0 {
		t.Fatalf("planned app = %+v", got)
	}
	start := func(outcome func(string) routeprobe.Outcome) *httptest.ResponseRecorder {
		t.Helper()
		srv.SetReleaseStartProbes(t, outcome)
		return e.Do(t, http.MethodPost, path, api.StartProjectReleaseRequest{PlanHash: plan.PlanHash}, nil)
	}
	// The start fails after the keys exist: they are revoked again.
	rec := start(func(string) routeprobe.Outcome {
		if got := keys(); len(got) != 4 {
			t.Errorf("bindings while the copy is checked = %v", got)
		}
		must(store.UpsertAppEnvInScope(context.WithoutCancel(ctx), acct.ID, app.ID, "default", "MODE", "changed"))
		return routeprobe.Success
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("start during a change = %d %s", rec.Code, rec.Body)
	}
	if got := keys(); !slices.Equal(got, before) || len(names("production")) != 0 {
		t.Fatalf("after a failed start: bindings %v, production variables %v", got, names("production"))
	}

	plan = planned()
	if rec := start(func(string) routeprobe.Outcome { return routeprobe.Success }); rec.Code != http.StatusCreated {
		t.Fatalf("start = %d %s", rec.Code, rec.Body)
	}
	want := []string{"ASSETS/default/read_write", "ASSETS/production/read_write", "LOGS/default/read", "LOGS/production/read"}
	if got := keys(); !slices.Equal(got, want) {
		t.Fatalf("bindings after the start = %v, want %v", got, want)
	}
	// Production has the same variables, the AWS SDK defaults included.
	if got := names("production"); !slices.Equal(got, variables) {
		t.Fatalf("production variables = %v, want %v", got, variables)
	}

	// Later deploys and requests find the same bucket and binding.
	again := apidserver.BucketResponse(t, e.Do(t, http.MethodPost, buckets, map[string]any{"name": "assets"}, nil), http.StatusOK)
	if again.ID != assets.ID || again.Scope != "production" {
		t.Fatalf("create the bucket again = %+v, want the moved %s", again, assets.ID)
	}
	if got := newBuckets(); got != "production" {
		t.Fatalf("default scope after the start = %q", got)
	}
	// A deploy without an environment means production now.
	declared := object.ManifestBucket{Name: "assets", Scope: api.DefaultEnvScope}
	if got, err := srv.ReleasedManifestBucketsForTest(ctx, app, declared); err != nil || len(got) != 1 || got[0].Scope != "production" {
		t.Fatalf("declared bucket after the start = %+v %v", got, err)
	}
	// So does one planned before the start and applied after it.
	for _, scope := range []string{"production", api.DefaultEnvScope} {
		if problem := srv.ApplyProjectManifestBucketsForTest(ctx, acct, app, []object.ManifestBucket{{Name: "assets", Scope: scope, Prefix: "ASSETS",
			Permission: api.ObjectBucketPermissionReadWrite, Label: "compute", Create: true}}); problem != nil {
			t.Fatalf("manifest deploy in %s after the start: %+v", scope, problem)
		}
	}
	if got := keys(); !slices.Equal(got, want) {
		t.Fatalf("bindings after a manifest deploy = %v, want %v", got, want)
	}
	if len(*provider.Created()) != 2 {
		t.Fatalf("provider buckets created %d times, want 2", len(*provider.Created()))
	}
}
