package object

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

type versionedProvisionHost struct{ receiptRecoveryHost }

func (versionedProvisionHost) S3RuntimeEnabled() bool                                     { return true }
func (versionedProvisionHost) EmitAudit(context.Context, string, *string, map[string]any) {}

// versioningStub is the S3 bucket and bucket-versioning API of one provider
// project. lagging makes the provider keep reporting the old status after a
// change, as an eventually consistent provider may.
type versioningStub struct {
	mu      sync.Mutex
	status  map[string]string
	puts    int
	lists   int
	lagging bool
}

func (s *versioningStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	bucket := strings.Trim(r.URL.Path, "/")
	_, versioning := r.URL.Query()["versioning"]
	switch {
	case r.Method == http.MethodPut && !versioning:
		if _, ok := s.status[bucket]; !ok {
			s.status[bucket] = ""
		}
	case r.Method == http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		s.puts++
		if !s.lagging && strings.Contains(string(body), "<Status>Enabled</Status>") {
			s.status[bucket] = "Enabled"
		}
	case r.Method == http.MethodGet && r.URL.Query().Has("versions"):
		s.lists++
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, `<ListVersionsResult><IsTruncated>false</IsTruncated></ListVersionsResult>`)
	case r.Method == http.MethodGet && versioning:
		w.Header().Set("Content-Type", "application/xml")
		status := ""
		if s.status[bucket] != "" {
			status = "<Status>" + s.status[bucket] + "</Status>"
		}
		_, _ = io.WriteString(w, `<VersioningConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`+status+`</VersioningConfiguration>`)
	default:
		http.Error(w, "unexpected "+r.Method+" "+r.URL.String(), http.StatusNotImplemented)
	}
}

func versionedProvisionRegistry(t *testing.T, endpoint string) *objectstorage.Registry {
	return provisionRegistry(t, endpoint, objectstorage.BackendVersioningUnsupported)
}

// provisionRegistry has a default backend with the given versioning support
// beside the always-versioned one.
func provisionRegistry(t *testing.T, endpoint, defaultVersioning string) *objectstorage.Registry {
	t.Helper()
	since := time.Now().UTC().Add(-time.Hour)
	policy := api.ObjectStoragePolicy{AccountingMode: api.ObjectStorageGatewaySafetyV1, GatewayMeteringSince: &since, MaxAccountBytes: 100, MaxBucketBytes: 100, MaxAccountKeys: 10, MaxMonthlyRequests: 100, MaxMonthlyEgressBytes: 100, MaxMonthlyAuthorizations: 100, MaxReportAgeSeconds: 60}
	backend := func(id, versioning string) objectstorage.BackendConfig {
		return objectstorage.BackendConfig{ID: id, Driver: "s3", Region: "us-east-1", Namespace: "project", Endpoint: endpoint, AllowHTTP: true, S3Region: "us-east-1", PathStyle: true, AccessKeyEnv: "KEY", SecretKeyEnv: "SECRET", Versioning: versioning}
	}
	registry, err := objectstorage.NewRegistry(objectstorage.Config{
		Accounting: &policy, PublicEndpoint: "https://s3.gregale.dev", Transfer: objectstorage.ObjectTransferConfig{Profile: "proxied"},
		DefaultRegion: "us-east-1", Defaults: map[string]string{"us-east-1": "ovh"},
		VersionedPools: map[string][]string{"us-east-1": {"ovh-versioned"}},
		Backends:       []objectstorage.BackendConfig{backend("ovh", defaultVersioning), backend("ovh-versioned", objectstorage.BackendVersioningAlways)},
	}, func(string) string { return "value" }, map[string]objectstorage.Factory{"s3": objectstorage.NewS3})
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

// adr: 20261220081023
func TestVersionedBucketIsVersionedBeforeReady(t *testing.T) {
	stub := &versioningStub{status: map[string]string{}, lagging: true}
	server := httptest.NewServer(stub)
	defer server.Close()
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
	svc := &Service{Host: versionedProvisionHost{receiptRecoveryHost{store: st, registry: versionedProvisionRegistry(t, server.URL)}}}
	b, err := svc.reserveBucket(ctx, st, acct.ID, app.ID, CreateBucketRequest{Name: "versioned", Scope: api.DefaultEnvScope, Versioning: true})
	if err != nil || b.BackendID != "ovh-versioned" {
		t.Fatalf("reserved %+v, %v", b, err)
	}
	// A provider that has not yet reported Enabled leaves the bucket
	// provisioning, with no accounting started.
	if _, err = svc.ProvisionBucket(ctx, st, b); err == nil {
		t.Fatal("a bucket the provider does not report versioned became ready")
	}
	if got, _ := st.GetObjectBucket(ctx, acct.ID, app.ID, b.ID); got.State != "provisioning" || got.LastErrorCode != "temporary" {
		t.Fatalf("bucket = %q retrying %q after %v; want provisioning, retrying temporary", got.State, got.LastErrorCode, err)
	}
	stub.mu.Lock()
	stub.lagging = false
	stub.mu.Unlock()
	later := time.Now().Add(time.Hour)
	st.SetClockForTest(func() time.Time { return later })
	if b, err = svc.ProvisionBucket(ctx, st, b); err != nil || b.State != "ready" {
		t.Fatalf("retried provisioning = %+v, %v", b, err)
	}
	stub.mu.Lock()
	status, puts := stub.status[b.PhysicalName], stub.puts
	stub.mu.Unlock()
	if status != "Enabled" || puts != 2 {
		t.Fatalf("provider versioning = %q after %d puts", status, puts)
	}
	v, err := st.GetObjectBucketVersioning(ctx, acct.ID, app.ID, b.ID)
	if err != nil || v.State != "ready" || v.DesiredStatus != "Enabled" || v.ObservedStatus != "Enabled" || !v.VersionsRequired {
		t.Fatalf("versioning journal = %+v, %v", v, err)
	}
	if !svc.alwaysVersioned(b) {
		t.Fatal("the bucket's backend is not always-versioned")
	}
}
