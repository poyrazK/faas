package object

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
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
			if key == "retained" {
				w.Header().Set("X-Amz-Meta-Owner", "platform")
				w.Header().Set("X-Goog-Meta-Empty", "")
				w.Header().Set("X-Amz-Meta-"+objectstorage.ReservedUploadReceiptMetadataKey, "opaque-receipt")
				w.Header().Set("Content-Type", "text/html")
				w.Header().Add("Content-Encoding", "gzip")
				w.Header().Add("Content-Encoding", "br")
				w.Header().Add("Content-Language", "en-US")
				w.Header().Add("Content-Language", "fr")
				w.Header().Add("Cache-Control", "private")
				w.Header().Add("Cache-Control", "max-age=60")
				w.Header().Set("Content-Disposition", `inline; filename="retained.html"`)
			}
			if key == "changed" {
				w.Header().Set("X-Amz-Meta-Owner", "one")
				w.Header().Set("X-Goog-Meta-Owner", "two")
				w.Header().Add("Content-Disposition", "inline")
				w.Header().Add("Content-Disposition", "attachment")
			}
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
	if out.TagsSupported {
		// An unscoped batch reads no tags, so it cannot vouch that a nil
		// tag set means "no tags" even on a tagging provider.
		t.Fatal("an unscoped batch claimed tag support")
	}
	wantStatuses := []string{"observed", "observed", "missing", "observed", "unverified", "unverified", "unverified", "missing"}
	if !out.HTTPMetadataSupported || !out.UserMetadataSupported || !out.EncodingAndLanguageSupported || len(out.Entries) != len(targets) {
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
			switch row.Key {
			case "retained":
				if !maps.Equal(row.UserMetadata, map[string]string{"owner": "platform", "empty": ""}) {
					t.Errorf("unexpected stored user metadata: %v", row.UserMetadata)
				}
				want := api.ObjectHTTPMetadata{ContentType: "text/html", CacheControl: "private, max-age=60",
					ContentDisposition: `inline; filename="retained.html"`, ContentEncoding: "gzip, br", ContentLanguage: "en-US, fr"}
				if row.HTTPMetadata == nil || *row.HTTPMetadata != want {
					t.Errorf("retained metadata was transformed or lost: %+v", row.HTTPMetadata)
				}
			case "empty":
				if row.UserMetadata == nil || len(row.UserMetadata) != 0 {
					t.Errorf("empty user metadata should be verified: %v", row.UserMetadata)
				}
				if row.HTTPMetadata == nil || *row.HTTPMetadata != (api.ObjectHTTPMetadata{}) {
					t.Errorf("absent headers must be a verified empty result: %+v", row.HTTPMetadata)
				}
			case "changed":
				if row.UserMetadata != nil {
					t.Errorf("duplicate metadata should be unavailable: %v", row.UserMetadata)
				}
				if row.HTTPMetadata != nil {
					t.Errorf("ambiguous provider headers must be unavailable: %+v", row.HTTPMetadata)
				}
			}
		} else if row.HTTPMetadata != nil || row.UserMetadata != nil {
			t.Errorf("unverified object returned HTTP metadata: %+v", row)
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

func TestSyncHeadUserMetadataRejectsIncompleteProviderResponse(t *testing.T) {
	headers := http.Header{}
	headers.Set("X-Amz-Meta-Owner", "platform")
	headers.Set("X-Amz-Missing-Meta", "1")
	if metadata := syncHeadUserMetadata(headers); metadata != nil {
		t.Fatalf("incomplete user metadata was accepted: %v", metadata)
	}
}

func TestSyncHeadReadsTagsForSelectedVersion(t *testing.T) {
	const native = "retained-version"
	for _, tc := range []struct {
		name, headVersion, responseVersion string
		scope                              api.ObjectSyncHeadTagScope
		requests                           int
		want                               map[string]string
		unverified, unsupported, replaced  bool
		tagsUnknown                        bool
	}{
		{name: "versioned source", headVersion: native, responseVersion: native, scope: api.ObjectSyncHeadVersionedTags, requests: 2, want: map[string]string{"Team": ""}},
		{name: "mutable source", headVersion: "null", scope: api.ObjectSyncHeadVersionedTags, requests: 1, tagsUnknown: true},
		{name: "unversioned replacement", scope: api.ObjectSyncHeadCurrentTags, requests: 3, want: map[string]string{}},
		{name: "unversioned overwritten during tag read", scope: api.ObjectSyncHeadCurrentTags, requests: 3, replaced: true, unverified: true},
		{name: "unsupported provider tags", headVersion: native, scope: api.ObjectSyncHeadVersionedTags, requests: 2, unsupported: true},
		{name: "unsupported current tags", scope: api.ObjectSyncHeadCurrentTags, requests: 2, unsupported: true},
		{name: "mismatched returned version", headVersion: native, responseVersion: "other", scope: api.ObjectSyncHeadVersionedTags, requests: 2, unverified: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			heads := 0
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodHead:
					heads++
					w.Header().Set("Content-Length", "7")
					w.Header().Set("ETag", "\"etag\"")
					if tc.replaced && heads > 1 {
						w.Header().Set("ETag", "\"replacement\"")
					}
					if tc.headVersion != "" {
						w.Header().Set("X-Amz-Version-Id", tc.headVersion)
					}
				case r.Method == http.MethodGet && r.URL.Query().Has("tagging"):
					if got := r.URL.Query().Get("versionId"); got != tc.headVersion {
						t.Errorf("tag lookup selected version %q, want %q", got, tc.headVersion)
					}
					if tc.responseVersion != "" {
						w.Header().Set("X-Amz-Version-Id", tc.responseVersion)
					}
					w.Header().Set("Content-Type", "application/xml")
					if tc.unsupported {
						w.WriteHeader(http.StatusNotImplemented)
						_, _ = io.WriteString(w, "<Error><Code>NotImplemented</Code></Error>")
						return
					}
					body := "<Tagging><TagSet></TagSet></Tagging>"
					if tc.headVersion != "" {
						body = "<Tagging><TagSet><Tag><Key>Team</Key><Value></Value></Tag></TagSet></Tagging>"
					}
					_, _ = io.WriteString(w, body)
				default:
					t.Errorf("unexpected provider request %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			t.Cleanup(provider.Close)
			_, registry, bucket, _ := receiptRecoveryFixture(t, provider.URL)
			backend, err := registry.Default("us-east-1")
			if err != nil {
				t.Fatal(err)
			}
			tagger := backend.Provider.(objectstorage.ObjectVersionTagger)
			requests := 0
			var unsupported atomic.Bool
			row := (&Service{}).readSyncHead(t.Context(), bucket, backend.Provider, api.ObjectSyncHeadTarget{Key: "object"},
				func(context.Context) error { requests++; return nil }, tagger, tc.scope, &unsupported)
			wantStatus := api.ObjectSyncHeadObserved
			if tc.unverified {
				wantStatus = api.ObjectSyncHeadUnverified
			}
			if want := tc.unsupported || tc.tagsUnknown; unsupported.Load() != want {
				t.Fatalf("tag support signal = %t, want %t", unsupported.Load(), want)
			}
			if row.Status != wantStatus || requests != tc.requests || (row.Tags == nil) != (tc.want == nil) || !maps.Equal(row.Tags, tc.want) {
				t.Fatalf("unexpected result %+v after %d metered provider requests", row, requests)
			}
		})
	}
}
