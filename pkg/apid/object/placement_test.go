package object

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func pooledRegistry(t *testing.T, ceiling int64) *objectstorage.Registry {
	t.Helper()
	since := time.Now().UTC().Add(-time.Hour)
	policy := api.ObjectStoragePolicy{AccountingMode: api.ObjectStorageGatewaySafetyV1, GatewayMeteringSince: &since, MaxAccountBytes: 100, MaxBucketBytes: 100, MaxAccountKeys: 10, MaxMonthlyRequests: 100, MaxMonthlyEgressBytes: 100, MaxMonthlyAuthorizations: 100, MaxReportAgeSeconds: 60}
	backend := func(id string) objectstorage.BackendConfig {
		return objectstorage.BackendConfig{ID: id, Driver: "s3", Region: "us-east-1", Namespace: "project-" + id, Endpoint: "https://s3.example.test", S3Region: "us-east-1", AccessKeyEnv: "KEY", SecretKeyEnv: "SECRET", MaxBuckets: ceiling}
	}
	registry, err := objectstorage.NewRegistry(objectstorage.Config{
		Accounting: &policy, PublicEndpoint: "https://s3.gregale.dev", Transfer: objectstorage.ObjectTransferConfig{Profile: "proxied"},
		DefaultRegion: "us-east-1", Pools: map[string][]string{"us-east-1": {"ovh-a", "ovh-b"}},
		Backends: []objectstorage.BackendConfig{backend("ovh-a"), backend("ovh-b")},
	}, func(string) string { return "value" }, map[string]objectstorage.Factory{"s3": objectstorage.NewS3})
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

// adr: 20261029174627
func TestCreateBucketPlacesAcrossPool(t *testing.T) {
	st := state.NewMemStore()
	ctx := t.Context()
	acct, err := st.CreateAccount(ctx, "placement-"+uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := st.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "placement", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	registry := pooledRegistry(t, 1)
	svc := Service{Host: receiptRecoveryHost{store: st, registry: registry}}
	placed := map[string]string{}
	for _, name := range []string{"one", "two"} {
		b, err := svc.reserveBucket(ctx, st, acct.ID, app.ID, CreateBucketRequest{Name: name, Scope: api.DefaultEnvScope})
		if err != nil {
			t.Fatal(name, err)
		}
		backend, err := registry.Resolve(b.BackendID, b.BackendFingerprint)
		if err != nil || b.Region != "us-east-1" {
			t.Fatalf("%s placed on an unresolvable backend %q: %v", name, b.BackendID, err)
		}
		placed[name] = backend.ID
	}
	if placed["one"] != "ovh-a" || placed["two"] != "ovh-b" {
		t.Fatalf("placements = %v; want the pool filled in order", placed)
	}
	again, err := svc.reserveBucket(ctx, st, acct.ID, app.ID, CreateBucketRequest{Name: "one", Scope: api.DefaultEnvScope})
	if err != nil || again.BackendID != "ovh-a" {
		t.Fatalf("retried create = %+v, %v", again, err)
	}
	_, err = svc.reserveBucket(ctx, st, acct.ID, app.ID, CreateBucketRequest{Name: "three", Scope: api.DefaultEnvScope})
	if !errors.Is(err, state.ErrObjectStorageRegionFull) {
		t.Fatalf("full region err = %v", err)
	}
	if items, _ := st.ListObjectBuckets(ctx, acct.ID, app.ID); len(items) != 2 {
		t.Fatalf("a refused create left a bucket row: %d rows", len(items))
	}
	w := httptest.NewRecorder()
	BucketProblem(w, err)
	var problem api.Problem
	if json.Unmarshal(w.Body.Bytes(), &problem) != nil || w.Code != 503 || problem.Code != "object_storage_region_full" {
		t.Fatalf("problem = %d %s", w.Code, w.Body.String())
	}
	metrics := newPlacementMetrics()
	if err = svc.observePlacement(ctx, metrics); err != nil {
		t.Fatal(err)
	}
	if got := testutil.ToFloat64(metrics.buckets.WithLabelValues("us-east-1", "ovh-b")); got != 1 {
		t.Fatalf("ovh-b buckets gauge = %v", got)
	}
	if got := testutil.ToFloat64(metrics.limits.WithLabelValues("us-east-1", "ovh-a")); got != 1 {
		t.Fatalf("ovh-a limit gauge = %v", got)
	}
	if got := testutil.ToFloat64(metrics.full.WithLabelValues("us-east-1")); got != 1 {
		t.Fatalf("region full gauge = %v", got)
	}
}

// A create past max_buckets_per_app names the limit, its value and the
// count instead of the generic busy-bucket conflict (11-04 prod test).
func TestCreateBucketPastAppLimitNamesTheLimit(t *testing.T) {
	st := state.NewMemStore()
	ctx := t.Context()
	acct, err := st.CreateAccount(ctx, "bucket-limit-"+uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := st.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "bucket-limit", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	registry := pooledRegistry(t, 100)
	registry.MaxBucketsPerApp = 2
	svc := Service{Host: receiptRecoveryHost{store: st, registry: registry}}
	for _, name := range []string{"one", "two"} {
		if _, err := svc.reserveBucket(ctx, st, acct.ID, app.ID, CreateBucketRequest{Name: name, Scope: api.DefaultEnvScope}); err != nil {
			t.Fatal(name, err)
		}
	}
	_, err = svc.reserveBucket(ctx, st, acct.ID, app.ID, CreateBucketRequest{Name: "three", Scope: api.DefaultEnvScope})
	w := httptest.NewRecorder()
	BucketProblem(w, err)
	var problem api.Problem
	if json.Unmarshal(w.Body.Bytes(), &problem) != nil || w.Code != 409 || problem.Limit == nil || *problem.Limit != 2 || problem.Observed == nil || *problem.Observed != 3 || problem.DocsURL == "" {
		t.Fatalf("problem = %d %s", w.Code, w.Body.String())
	}
}

func versionedRegistry(t *testing.T, withPool bool) *objectstorage.Registry {
	t.Helper()
	since := time.Now().UTC().Add(-time.Hour)
	policy := api.ObjectStoragePolicy{AccountingMode: api.ObjectStorageGatewaySafetyV1, GatewayMeteringSince: &since, MaxAccountBytes: 100, MaxBucketBytes: 100, MaxAccountKeys: 10, MaxMonthlyRequests: 100, MaxMonthlyEgressBytes: 100, MaxMonthlyAuthorizations: 100, MaxReportAgeSeconds: 60}
	backend := func(id, versioning string) objectstorage.BackendConfig {
		return objectstorage.BackendConfig{ID: id, Driver: "s3", Region: "us-east-1", Namespace: "project", Endpoint: "https://s3.example.test", S3Region: "us-east-1", AccessKeyEnv: "KEY", SecretKeyEnv: "SECRET", Versioning: versioning}
	}
	c := objectstorage.Config{
		Accounting: &policy, PublicEndpoint: "https://s3.gregale.dev", Transfer: objectstorage.ObjectTransferConfig{Profile: "proxied"},
		DefaultRegion: "us-east-1", Defaults: map[string]string{"us-east-1": "ovh"},
		Backends: []objectstorage.BackendConfig{backend("ovh", objectstorage.BackendVersioningUnsupported)},
	}
	if withPool {
		c.Backends = append(c.Backends, backend("ovh-versioned", objectstorage.BackendVersioningAlways))
		c.VersionedPools = map[string][]string{"us-east-1": {"ovh-versioned"}}
	}
	registry, err := objectstorage.NewRegistry(c, func(string) string { return "value" }, map[string]objectstorage.Factory{"s3": objectstorage.NewS3})
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

// adr: 20261220081023
func TestCreateVersionedBucketPlacesOnVersionedPool(t *testing.T) {
	st := state.NewMemStore()
	ctx := t.Context()
	acct, err := st.CreateAccount(ctx, "versioned-"+uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := st.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "versioned", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	svc := Service{Host: receiptRecoveryHost{store: st, registry: versionedRegistry(t, true)}}
	for _, tc := range []struct {
		name string
		req  CreateBucketRequest
		want string
	}{
		{"plain", CreateBucketRequest{Name: "plain"}, "ovh"},
		{"versioned", CreateBucketRequest{Name: "versioned", Versioning: true}, "ovh-versioned"},
		// The versioned backend offers no Object Lock, so a locked bucket
		// keeps today's placement.
		{"locked", CreateBucketRequest{Name: "locked", ObjectLock: true}, "ovh"},
	} {
		tc.req.Scope = api.DefaultEnvScope
		b, err := svc.reserveBucket(ctx, st, acct.ID, app.ID, tc.req)
		if err != nil || b.BackendID != tc.want {
			t.Fatalf("%s placed on %q (%v); want %q", tc.name, b.BackendID, err, tc.want)
		}
		if got := svc.alwaysVersioned(b); got != (tc.want == "ovh-versioned") {
			t.Fatalf("%s alwaysVersioned = %v", tc.name, got)
		}
	}
	if again, err := svc.reserveBucket(ctx, st, acct.ID, app.ID, CreateBucketRequest{Name: "versioned", Scope: api.DefaultEnvScope, Versioning: true}); err != nil || again.BackendID != "ovh-versioned" {
		t.Fatalf("retried versioned create = %+v, %v", again, err)
	}
	if _, err = svc.reserveBucket(ctx, st, acct.ID, app.ID, CreateBucketRequest{Name: "plain", Scope: api.DefaultEnvScope, Versioning: true}); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("a versioned retry of an unversioned bucket = %v; want a conflict", err)
	}
	metrics := newPlacementMetrics()
	if err = svc.observePlacement(ctx, metrics); err != nil {
		t.Fatal(err)
	}
	if got := testutil.ToFloat64(metrics.versionedFull.WithLabelValues("us-east-1")); got != 0 {
		t.Fatalf("versioned pool full gauge = %v", got)
	}
	if got := testutil.CollectAndCount(metrics.limits); got != 0 {
		t.Fatalf("the ordinary pool's limit gauge has %d series; a backend without max_buckets reports none", got)
	}
	svc = Service{Host: receiptRecoveryHost{store: st, registry: versionedRegistry(t, false)}}
	_, err = svc.reserveBucket(ctx, st, acct.ID, app.ID, CreateBucketRequest{Name: "nowhere", Scope: api.DefaultEnvScope, Versioning: true})
	if !errors.Is(err, objectstorage.ErrVersioningUnavailable) {
		t.Fatalf("versioning without a versioned pool = %v", err)
	}
	w := httptest.NewRecorder()
	BucketProblem(w, err)
	var problem api.Problem
	if json.Unmarshal(w.Body.Bytes(), &problem) != nil || w.Code != 409 || problem.Code != "object_storage_versioning_unavailable" {
		t.Fatalf("problem = %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	BucketProblem(w, objectstorage.ErrVersioningPermanent)
	if json.Unmarshal(w.Body.Bytes(), &problem) != nil || w.Code != 409 || problem.Code != "object_storage_versioning_permanent" {
		t.Fatalf("problem = %d %s", w.Code, w.Body.String())
	}
}

// Object Lock is judged on the backend the bucket would land on, and a
// request for versioning and Object Lock is refused, not placed without the
// lock, when the versioned backends cannot create a locked bucket.
//
// adr: 20261220081023
func TestVersionedPlacementObjectLock(t *testing.T) {
	st := state.NewMemStore()
	lockless := Service{Host: receiptRecoveryHost{store: st, registry: versionedRegistry(t, true)}}
	if _, err := lockless.versionedPlacement(CreateBucketRequest{Versioning: true, ObjectLock: true}); !errors.Is(err, objectstorage.ErrUnsupported) {
		t.Fatalf("versioning and Object Lock on lockless versioned storage = %v", err)
	}
	if lockless.objectLockCreationCapable(CreateBucketRequest{Versioning: true, ObjectLock: true}) {
		t.Fatal("Object Lock is creation-capable where the bucket cannot get it")
	}
	if got, err := lockless.versionedPlacement(CreateBucketRequest{ObjectLock: true}); err != nil || got != nil {
		t.Fatalf("Object Lock alone on lockless versioned storage = %v, %v; want the ordinary pool", got, err)
	}
	locking := Service{Host: receiptRecoveryHost{store: st, registry: lockingVersionedRegistry(t)}}
	got, err := locking.versionedPlacement(CreateBucketRequest{ObjectLock: true})
	if err != nil || len(got) != 1 || got[0].ID != "ovh-versioned" {
		t.Fatalf("Object Lock with locking versioned storage = %v, %v", got, err)
	}
	if !locking.objectLockCreationCapable(CreateBucketRequest{ObjectLock: true}) {
		t.Fatal("Object Lock is refused although the versioned backend can create it")
	}
}

// A branch copy of a versioned bucket keeps its versioning: it is placed on
// the region's versioned pool.
//
// adr: 20261220081023
func TestBranchCopyOfVersionedBucketStaysVersioned(t *testing.T) {
	st := state.NewMemStore()
	ctx := t.Context()
	acct, err := st.CreateAccount(ctx, "branch-"+uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := st.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "branch", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	svc := Service{Host: receiptRecoveryHost{store: st, registry: versionedRegistry(t, true)}}
	for _, tc := range []struct {
		versioning bool
		want       string
	}{{true, "ovh-versioned"}, {false, "ovh"}} {
		source, err := svc.reserveBucket(ctx, st, acct.ID, app.ID, CreateBucketRequest{Name: "source-" + strconv.FormatBool(tc.versioning), Scope: api.DefaultEnvScope, Versioning: tc.versioning})
		if err != nil {
			t.Fatal(err)
		}
		id := uuid.NewString()
		branchCopy, err := svc.ReserveBranchBucket(ctx, st, state.ObjectBucket{ID: id, AccountID: acct.ID, AppID: app.ID, Name: "copy-" + strconv.FormatBool(tc.versioning), Scope: "branch", Region: source.Region,
			PhysicalName: objectstorage.PhysicalBucketPrefix + strings.ReplaceAll(id, "-", ""), EnvironmentCloneSourceBucketID: source.ID}, source)
		if err != nil || branchCopy.BackendID != tc.want {
			t.Fatalf("branch copy of a source on %s placed on %q (%v); want %q", source.BackendID, branchCopy.BackendID, err, tc.want)
		}
	}
}

func lockingVersionedRegistry(t *testing.T) *objectstorage.Registry {
	t.Helper()
	since := time.Now().UTC().Add(-time.Hour)
	policy := api.ObjectStoragePolicy{AccountingMode: api.ObjectStorageGatewaySafetyV1, GatewayMeteringSince: &since, MaxAccountBytes: 100, MaxBucketBytes: 100, MaxAccountKeys: 10, MaxMonthlyRequests: 100, MaxMonthlyEgressBytes: 100, MaxMonthlyAuthorizations: 100, MaxReportAgeSeconds: 60}
	backend := func(id, versioning string) objectstorage.BackendConfig {
		return objectstorage.BackendConfig{ID: id, Driver: "s3", Region: "us-east-1", Namespace: "project", Endpoint: "https://s3.example.test", S3Region: "us-east-1", AccessKeyEnv: "KEY", SecretKeyEnv: "SECRET", Versioning: versioning}
	}
	versioned := backend("ovh-versioned", objectstorage.BackendVersioningAlways)
	versioned.ObjectLock = objectstorage.ObjectLockConfig{Enabled: true, CreationOnly: true}
	registry, err := objectstorage.NewRegistry(objectstorage.Config{
		Accounting: &policy, PublicEndpoint: "https://s3.gregale.dev", Transfer: objectstorage.ObjectTransferConfig{Profile: "proxied"},
		DefaultRegion: "us-east-1", Defaults: map[string]string{"us-east-1": "ovh"},
		VersionedPools: map[string][]string{"us-east-1": {"ovh-versioned"}},
		Backends:       []objectstorage.BackendConfig{backend("ovh", objectstorage.BackendVersioningUnsupported), versioned},
	}, func(string) string { return "value" }, map[string]objectstorage.Factory{"s3": objectstorage.NewS3})
	if err != nil {
		t.Fatal(err)
	}
	return registry
}
