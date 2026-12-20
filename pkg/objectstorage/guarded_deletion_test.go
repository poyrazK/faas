package objectstorage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestGuardedMarkerDeletionRecovery(t *testing.T) {
	for _, pg := range []bool{false, true} {
		t.Run(fmt.Sprintf("postgres=%t", pg), func(t *testing.T) {
			ctx := t.Context()
			f := newLifecycleServiceFixture(t, pg)
			f.enableVersioning(t)
			b := f.bucket
			refs, err := f.st.RecordObjectVersions(ctx, b.AccountID, b.ID, []state.ObjectVersionIdentity{
				{Key: "key", ProviderVersionID: "private-old"},
				{Key: "key", ProviderVersionID: "private-new"},
			})
			if err != nil {
				t.Fatal(err)
			}

			var deletes atomic.Int32
			modified := time.Now().UTC().Format(time.RFC3339)
			provider := historyTestProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/xml")
				switch {
				case r.URL.Query().Has("versioning"):
					_, _ = io.WriteString(w, `<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>`)
				case r.URL.Query().Has("versions"):
					_, _ = io.WriteString(w, `<ListVersionsResult><EncodingType>url</EncodingType><IsTruncated>false</IsTruncated>`)
					deleted := deletes.Load() != 0
					if deleted {
						_, _ = fmt.Fprintf(w, `<DeleteMarker><Key>key</Key><VersionId>private-marker</VersionId><IsLatest>true</IsLatest><LastModified>%s</LastModified></DeleteMarker>`, modified)
					}
					_, _ = fmt.Fprintf(w, `<Version><Key>key</Key><VersionId>private-new</VersionId><IsLatest>%t</IsLatest><LastModified>%s</LastModified><Size>1</Size><ETag>"same"</ETag></Version>`, !deleted, modified)
					_, _ = fmt.Fprintf(w, `<Version><Key>key</Key><VersionId>private-old</VersionId><IsLatest>false</IsLatest><LastModified>%s</LastModified><Size>1</Size><ETag>"same"</ETag></Version></ListVersionsResult>`, modified)
				case r.Method == http.MethodDelete && r.URL.Query().Get("versionId") == "":
					deletes.Add(1)
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					_ = conn.Close()
				default:
					t.Errorf("unexpected provider request: %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusInternalServerError)
				}
			})).(*S3)
			service := DeletionService{Store: f.st, Provider: provider}
			req := api.ObjectDeletionRequest{ID: uuid.NewString(), Key: "key", ExpectedCurrentVersionID: refs[0].ID}
			j, err := service.StartRequest(ctx, b, req, f.policy)
			if !errors.Is(err, ErrConflict) || j.State != "failed" || j.LastErrorCode != "precondition_failed" || deletes.Load() != 0 {
				t.Fatalf("obsolete guard must reject even with an equal ETag: %+v, %v", j, err)
			}
			req.ExpectedCurrentVersionID = refs[1].ID
			if _, err := service.StartRequest(ctx, b, req, f.policy); !errors.Is(err, state.ErrConflict) || deletes.Load() != 0 {
				t.Fatalf("failed journal accepted a different guard under the same ID: %v", err)
			}
			req.ID = uuid.NewString()
			if pg {
				source, err := f.st.ReserveObjectBucket(ctx, state.ObjectBucket{
					ID: uuid.NewString(), AccountID: b.AccountID, AppID: b.AppID,
					Name: "replica-source", Scope: b.Scope, Region: b.Region, BackendID: b.BackendID,
					BackendFingerprint: b.BackendFingerprint, PhysicalName: "replica-source-test",
				}, api.DefaultObjectBucketsPerApp)
				if err != nil {
					t.Fatal(err)
				}
				policyID := uuid.NewString()
				if _, err := f.pool.Exec(ctx, `
INSERT INTO object_replication_policies
  (id,account_id,app_id,source_bucket_id,target_bucket_id,source_fingerprint,target_fingerprint,api_base,prefix)
VALUES ($1,$2,$3,$4,$5,$6,$6,'https://worker.example.test','key')`,
					policyID, b.AccountID, b.AppID, source.ID, b.ID, b.BackendFingerprint); err != nil {
					t.Fatal(err)
				}
				if _, err := f.pool.Exec(ctx, `
INSERT INTO object_replication_work (policy_id,event_id,object_key,source_version_id,size_bytes,state,delete_receipt_id)
VALUES ($1,'marker','key',$2,0,'superseded',$3)`, policyID, uuid.NewString(), req.ID); err != nil {
					t.Fatal(err)
				}
				if _, err := service.StartRequest(ctx, b, req, f.policy); !errors.Is(err, state.ErrConflict) {
					t.Fatalf("late POST admitted a superseded replica deletion: %v", err)
				}
				if _, err := f.st.GetObjectDeletion(ctx, b.AccountID, b.ID, req.ID); !errors.Is(err, state.ErrNotFound) {
					t.Fatalf("rejected replica deletion has an admission journal: %v", err)
				}
				if _, err := f.pool.Exec(ctx, "UPDATE object_replication_work SET state='pending' WHERE policy_id=$1", policyID); err != nil {
					t.Fatal(err)
				}
			}
			j, err = service.StartRequest(ctx, b, req, f.policy)
			if err == nil || j.State != "dispatched" || deletes.Load() != 1 {
				t.Fatalf("expected marker with lost acknowledgment: %+v, %v", j, err)
			}

			f.expire(req.ID)
			service.Store = f.reopen()
			j, err = service.Recover(ctx, b, req.ID)
			if err != nil || j.State != "completed" || !j.DeleteMarker || !state.ValidObjectVersionID(j.VersionID) ||
				j.VersionID == "null" || deletes.Load() != 1 {
				t.Fatalf("recovery did not verify the unique marker: %+v, %v", j, err)
			}
			replay, err := service.StartRequest(ctx, b, req, f.policy)
			if err != nil || replay.VersionID != j.VersionID || deletes.Load() != 1 {
				t.Fatalf("replay added an extra marker: %+v, %v", replay, err)
			}
		})
	}
}

func TestGuardedMarkerDeletionDefersTransientHeadCheck(t *testing.T) {
	for _, pg := range []bool{false, true} {
		t.Run(fmt.Sprintf("postgres=%t", pg), func(t *testing.T) {
			ctx := t.Context()
			f := newLifecycleServiceFixture(t, pg)
			f.enableVersioning(t)
			b := f.bucket
			refs, err := f.st.RecordObjectVersions(ctx, b.AccountID, b.ID, []state.ObjectVersionIdentity{
				{Key: "key", ProviderVersionID: "private-current"},
			})
			if err != nil {
				t.Fatal(err)
			}
			var deletes atomic.Int32
			var ambiguous atomic.Bool
			ambiguous.Store(true)
			modified := time.Now().UTC().Format(time.RFC3339)
			provider := historyTestProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/xml")
				switch {
				case r.URL.Query().Has("versioning"):
					_, _ = io.WriteString(w, `<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>`)
				case r.URL.Query().Has("versions"):
					_, _ = io.WriteString(w, `<ListVersionsResult><EncodingType>url</EncodingType><IsTruncated>false</IsTruncated>`)
					if deletes.Load() != 0 {
						_, _ = fmt.Fprintf(w, `<DeleteMarker><Key>key</Key><VersionId>private-marker</VersionId><IsLatest>true</IsLatest><LastModified>%s</LastModified></DeleteMarker>`, modified)
					}
					// A listing race briefly reports two latest entries.
					if ambiguous.Load() {
						_, _ = fmt.Fprintf(w, `<Version><Key>key</Key><VersionId>private-racing</VersionId><IsLatest>true</IsLatest><LastModified>%s</LastModified><Size>1</Size><ETag>"same"</ETag></Version>`, modified)
					}
					_, _ = fmt.Fprintf(w, `<Version><Key>key</Key><VersionId>private-current</VersionId><IsLatest>%t</IsLatest><LastModified>%s</LastModified><Size>1</Size><ETag>"same"</ETag></Version></ListVersionsResult>`, deletes.Load() == 0, modified)
				case r.Method == http.MethodDelete && r.URL.Query().Get("versionId") == "":
					deletes.Add(1)
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					_ = conn.Close()
				default:
					t.Errorf("unexpected provider request: %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusInternalServerError)
				}
			})).(*S3)
			service := DeletionService{Store: f.st, Provider: provider}
			req := api.ObjectDeletionRequest{ID: uuid.NewString(), Key: "key", ExpectedCurrentVersionID: refs[0].ID}
			if _, err := service.StartRequest(ctx, b, req, f.policy); err == nil || errors.Is(err, ErrConflict) {
				t.Fatalf("an ambiguous head must defer, not decide the precondition: %v", err)
			}
			j, err := f.st.GetObjectDeletion(ctx, b.AccountID, b.ID, req.ID)
			if err != nil || j.State != "prepared" || j.LastErrorCode != "provider_uncertain" || deletes.Load() != 0 {
				t.Fatalf("transient head check did not defer the journal: %+v, %v", j, err)
			}

			// A replica without a provider keeps the deferral instead of
			// expiring a deletion that is still in its retry window.
			f.expire(req.ID)
			blind := DeletionService{Store: f.st}
			if j, err = blind.Recover(ctx, b, req.ID); !errors.Is(err, ErrConfiguration) || j.State != "prepared" ||
				j.LastErrorCode != "configuration" {
				t.Fatalf("recovery without a provider expired the deferred deletion: %+v, %v", j, err)
			}

			ambiguous.Store(false)
			f.expire(req.ID)
			service.Store = f.reopen()
			if j, err = service.Recover(ctx, b, req.ID); err == nil || j.State != "dispatched" || deletes.Load() != 1 {
				t.Fatalf("recovery did not re-prepare and dispatch the deferred deletion: %+v, %v", j, err)
			}
			f.expire(req.ID)
			if j, err = service.Recover(ctx, b, req.ID); err != nil || j.State != "completed" || !j.DeleteMarker || deletes.Load() != 1 {
				t.Fatalf("recovery did not verify the marker: %+v, %v", j, err)
			}
		})
	}
}

func TestGuardedMarkerDeletionFailsUnusableHistoryAtOnce(t *testing.T) {
	ctx := t.Context()
	f := newLifecycleServiceFixture(t, false)
	f.enableVersioning(t)
	b := f.bucket
	refs, err := f.st.RecordObjectVersions(ctx, b.AccountID, b.ID, []state.ObjectVersionIdentity{{Key: "key", ProviderVersionID: "private-current"}})
	if err != nil {
		t.Fatal(err)
	}
	modified := time.Now().UTC().Format(time.RFC3339)
	provider := historyTestProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		switch {
		case r.URL.Query().Has("versioning"):
			_, _ = io.WriteString(w, `<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>`)
		case r.URL.Query().Has("versions"):
			// History longer than the deletion may bind: every page continues
			// on the same key, so the page budget runs out. Retrying cannot help.
			page := len(r.URL.Query().Get("version-id-marker"))
			_, _ = fmt.Fprintf(w, `<ListVersionsResult><EncodingType>url</EncodingType><IsTruncated>true</IsTruncated><NextKeyMarker>key</NextKeyMarker><NextVersionIdMarker>%s</NextVersionIdMarker>`, strings.Repeat("v", page+1))
			_, _ = fmt.Fprintf(w, `<Version><Key>key</Key><VersionId>%s</VersionId><IsLatest>%t</IsLatest><LastModified>%s</LastModified><Size>1</Size><ETag>"same"</ETag></Version></ListVersionsResult>`, strings.Repeat("v", page+1), page == 0, modified)
		default:
			t.Errorf("unexpected provider request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusInternalServerError)
		}
	})).(*S3)
	service := DeletionService{Store: f.st, Provider: provider}
	req := api.ObjectDeletionRequest{ID: uuid.NewString(), Key: "key", ExpectedCurrentVersionID: refs[0].ID}
	j, err := service.StartRequest(ctx, b, req, f.policy)
	if !errors.Is(err, ErrUnavailable) || j.State != "failed" || j.LastErrorCode != "preparation_failed" {
		t.Fatalf("unusable history must fail preparation at once: %+v, %v", j, err)
	}
}

func TestGuardedMarkerDeletionFailsMeteringRefusalAtOnce(t *testing.T) {
	ctx := t.Context()
	f := newLifecycleServiceFixture(t, false)
	f.enableVersioning(t)
	b := f.bucket
	refs, err := f.st.RecordObjectVersions(ctx, b.AccountID, b.ID, []state.ObjectVersionIdentity{{Key: "key", ProviderVersionID: "private-current"}})
	if err != nil {
		t.Fatal(err)
	}
	provider := historyTestProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		if r.URL.Query().Has("versioning") {
			_, _ = io.WriteString(w, `<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>`)
			return
		}
		t.Errorf("history was listed after the metering refusal: %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusInternalServerError)
	})).(*S3)
	refusal := errors.New("object budget reached")
	calls := 0
	// The versioning read is metered first; the history listing is refused.
	service := DeletionService{Store: f.st, Provider: provider, BeforeRequest: func(context.Context) error {
		if calls++; calls > 1 {
			return refusal
		}
		return nil
	}}
	req := api.ObjectDeletionRequest{ID: uuid.NewString(), Key: "key", ExpectedCurrentVersionID: refs[0].ID}
	j, err := service.StartRequest(ctx, b, req, f.policy)
	if !errors.Is(err, refusal) || j.State != "failed" || j.LastErrorCode != "preparation_failed" {
		t.Fatalf("a metering refusal must fail the guarded deletion at once: %+v, %v", j, err)
	}
}

func TestGuardedMarkerDeletionDefersTransientVersioningLookup(t *testing.T) {
	ctx := t.Context()
	f := newLifecycleServiceFixture(t, false)
	f.enableVersioning(t)
	b := f.bucket
	refs, err := f.st.RecordObjectVersions(ctx, b.AccountID, b.ID, []state.ObjectVersionIdentity{{Key: "key", ProviderVersionID: "private-current"}})
	if err != nil {
		t.Fatal(err)
	}
	provider := historyTestProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("versioning") {
			// A one-off provider outage on the versioning lookup.
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		t.Errorf("unexpected provider request after the versioning outage: %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusInternalServerError)
	})).(*S3)
	service := DeletionService{Store: f.st, Provider: provider}
	req := api.ObjectDeletionRequest{ID: uuid.NewString(), Key: "key", ExpectedCurrentVersionID: refs[0].ID}
	if _, err := service.StartRequest(ctx, b, req, f.policy); err == nil {
		t.Fatal("the versioning outage did not surface")
	}
	j, err := f.st.GetObjectDeletion(ctx, b.AccountID, b.ID, req.ID)
	if err != nil || j.State != "prepared" || j.LastErrorCode != "provider_uncertain" {
		t.Fatalf("a transient versioning lookup must defer the guarded deletion: %+v, %v", j, err)
	}
}

func TestGuardedDeletionNeedsVersioningIsTerminal(t *testing.T) {
	for _, pg := range []bool{false, true} {
		t.Run(fmt.Sprintf("postgres=%t", pg), func(t *testing.T) { testGuardedDeletionNeedsVersioning(t, pg) })
	}
}

func testGuardedDeletionNeedsVersioning(t *testing.T, pg bool) {
	ctx := t.Context()
	f := newLifecycleServiceFixture(t, pg)
	b := f.bucket
	refs, err := f.st.RecordObjectVersions(ctx, b.AccountID, b.ID, []state.ObjectVersionIdentity{{Key: "key", ProviderVersionID: "private-current"}})
	if err != nil {
		t.Fatal(err)
	}
	provider := historyTestProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unversioned bucket contacted the provider: %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusInternalServerError)
	})).(*S3)
	service := DeletionService{Store: f.st, Provider: provider}
	req := api.ObjectDeletionRequest{ID: uuid.NewString(), Key: "key", ExpectedCurrentVersionID: refs[0].ID}
	// Without enabled versioning a guarded deletion can never run: it must
	// read as a terminal refusal, not a conflict that replication retries.
	if _, err := service.StartRequest(ctx, b, req, f.policy); !errors.Is(err, state.ErrObjectDeletionNeedsVersioning) {
		t.Fatalf("guarded deletion on an unversioned bucket = %v, want ErrObjectDeletionNeedsVersioning", err)
	}
}
