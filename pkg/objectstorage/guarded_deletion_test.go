package objectstorage

import (
	"errors"
	"fmt"
	"io"
	"net/http"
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
			if !errors.Is(err, ErrConflict) || j.State != "failed" || deletes.Load() != 0 {
				t.Fatalf("obsolete guard must reject even with an equal ETag: %+v, %v", j, err)
			}
			req.ExpectedCurrentVersionID = refs[1].ID
			if _, err := service.StartRequest(ctx, b, req, f.policy); !errors.Is(err, state.ErrConflict) || deletes.Load() != 0 {
				t.Fatalf("failed journal accepted a different guard under the same ID: %v", err)
			}
			req.ID = uuid.NewString()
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
