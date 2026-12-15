package object

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestBatchBucketObjectSyncHead(t *testing.T) {
	const native = "private/retained-version"
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		key, ok := strings.CutPrefix(r.URL.Path, "/physical/")
		if !ok || r.Method != http.MethodHead {
			t.Errorf("unexpected provider request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		version := r.URL.Query().Get("versionId")
		switch key {
		case "retained", "purged", "wrong-version":
			if version != native {
				t.Errorf("unexpected native selector %q", version)
			}
		default:
			if version != "" {
				t.Errorf("unexpected version for current key %q", key)
			}
		}
		switch key {
		case "purged":
			w.WriteHeader(http.StatusNotFound)
		case "timeout":
			select {
			case <-r.Context().Done():
			case <-time.After(objectSyncHeadTimeout + time.Second):
				w.WriteHeader(http.StatusGatewayTimeout)
			}
		case "redirect":
			w.Header().Set("Location", "/physical/unexpected")
			w.WriteHeader(http.StatusTemporaryRedirect)
		case "empty", "changed", "retained", "wrong-version":
			if key == "wrong-version" {
				version = "some-other-version"
			}
			if version != "" {
				w.Header().Set("X-Amz-Version-Id", version)
			}
			w.Header().Set("ETag", `"`+key+`"`)
			w.Header().Set("Content-Length", "7")
			if key == "empty" {
				w.Header().Set("Content-Length", "0")
			}
		default:
			t.Errorf("unexpected provider key %q", key)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer provider.Close()

	ctx := t.Context()
	store := state.NewMemStore()
	now := time.Now()
	period := state.ObjectStoragePeriod(now)
	policy := api.ObjectStoragePolicy{
		AccountingMode: api.ObjectStorageGatewaySafetyV1, GatewayMeteringSince: &period,
		MaxAccountBytes: 1000, MaxBucketBytes: 1000, MaxAccountKeys: 100,
		MaxMonthlyRequests: 7, MaxMonthlyEgressBytes: 1000, MaxMonthlyAuthorizations: 10000, MaxReportAgeSeconds: 3600,
	}
	registry, err := objectstorage.NewRegistry(objectstorage.Config{
		Accounting: &policy, PublicEndpoint: "https://s3.test",
		Transfer:      objectstorage.ObjectTransferConfig{Profile: "proxied"},
		DefaultRegion: "us-east-1", Defaults: map[string]string{"us-east-1": "owned"},
		Backends: []objectstorage.BackendConfig{receiptRecoveryBackend(provider.URL, false)},
	}, func(string) string { return "fixture" }, map[string]objectstorage.Factory{"s3": objectstorage.NewS3})
	if err != nil {
		t.Fatal(err)
	}
	backend, err := registry.Default("us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	account, err := store.CreateAccount(ctx, uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "sync-head", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	bucket := receiptRecoveryBucket(t, store, backend, account.ID, app.ID, "assets", "physical")
	keys := []string{"retained", "empty", "purged", "changed", "timeout", "wrong-version", "redirect", "other-key"}
	targets := make([]api.ObjectSyncHeadTarget, 0, len(keys))
	for _, key := range keys {
		target := api.ObjectSyncHeadTarget{Key: key}
		if slices.Contains([]string{"retained", "purged", "wrong-version"}, key) {
			refs, err := store.RecordObjectVersions(ctx, account.ID, bucket.ID, []state.ObjectVersionIdentity{{Key: key, ProviderVersionID: native}})
			if err != nil || len(refs) != 1 {
				t.Fatalf("could not record retained version for %q (%v)", key, err)
			}
			target.VersionID = refs[0].ID
		}
		targets = append(targets, target)
	}
	targets[len(targets)-1].VersionID = targets[0].VersionID
	service := &Service{Host: signedPartDownloadHost{
		storageControlHost: &storageControlHost{store: store, registry: registry, enabled: true}, app: app,
	}}
	call := func(entries []api.ObjectSyncHeadTarget, key *state.APIKey, wantStatus int) api.ObjectSyncHeadBatch {
		t.Helper()
		body, err := json.Marshal(api.ObjectSyncHeadBatchRequest{Entries: entries})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/objects/sync-head", bytes.NewReader(body))
		r.SetPathValue("bucket", bucket.ID)
		w := httptest.NewRecorder()
		service.BatchBucketObjectSyncHead(w, r.WithContext(authmw.WithPrincipal(ctx, account, key, nil)), account)
		if w.Code != wantStatus || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), native) {
			t.Fatalf("unexpected response %d %s", w.Code, w.Body.String())
		}
		var result api.ObjectSyncHeadBatch
		if wantStatus == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	call(nil, nil, http.StatusBadRequest)
	call([]api.ObjectSyncHeadTarget{targets[0], targets[0]}, nil, http.StatusBadRequest)
	call([]api.ObjectSyncHeadTarget{{Key: "bad-version", VersionID: native}}, nil, http.StatusBadRequest)
	ungranted := &state.APIKey{ID: uuid.NewString(), AccountID: account.ID, Scopes: []string{api.ScopeStorageRead}}
	call(targets, ungranted, http.StatusForbidden)
	if requests.Load() != 0 {
		t.Fatal("invalid or unauthorized batch contacted the provider")
	}

	out := call(targets, nil, http.StatusOK)
	wantStatuses := []string{"observed", "observed", "missing", "observed", "unverified", "unverified", "unverified", "missing"}
	if len(out.Entries) != len(targets) {
		t.Fatalf("unexpected result %+v", out)
	}
	for i, row := range out.Entries {
		if row.ObjectSyncHeadTarget != targets[i] || row.Status != wantStatuses[i] {
			t.Errorf("unexpected row %d %+v", i, row)
		}
		if row.Status == api.ObjectSyncHeadObserved {
			wantSize := int64(7)
			if keys[i] == "empty" {
				wantSize = 0
			}
			if row.ETag != `"`+keys[i]+`"` || row.SizeBytes == nil || *row.SizeBytes != wantSize {
				t.Errorf("invalid metadata for %q %+v", row.Key, row)
			}
		}
	}
	out = call(targets[1:2], nil, http.StatusOK)
	if len(out.Entries) != 1 || out.Entries[0].Status != api.ObjectSyncHeadUnverified {
		t.Fatalf("expected exhausted budget to leave the entry unverified %+v", out)
	}
	metrics, err := store.ListObjectStorageProviderRequestMetrics(ctx, backend.ID, backend.Fingerprint, period)
	if err != nil || len(metrics) != 1 || metrics[0].RequestCount != 7 || metrics[0].EgressBytes != 0 || requests.Load() != 7 {
		t.Fatalf("unexpected metering, requests %d, metrics %+v (%v)", requests.Load(), metrics, err)
	}
	source := receiptRecoveryBucket(t, store, backend, account.ID, app.ID, "source", "source-physical")
	if _, err := store.PutObjectBucketOverlay(ctx, state.ObjectBucketOverlay{
		BucketID: bucket.ID, AccountID: account.ID, SourceBucketID: source.ID, SourceAppID: app.ID,
		Consistency: state.ObjectBucketOverlayLiveParent, AsOf: now,
	}); err != nil {
		t.Fatal(err)
	}
	call(targets, nil, http.StatusNotImplemented)
	if requests.Load() != 7 {
		t.Fatal("overlay batch contacted the provider")
	}
}
