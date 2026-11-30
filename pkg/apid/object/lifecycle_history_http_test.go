package object

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestLifecycleHistoryHTTP(t *testing.T) {
	st := state.NewMemStore()
	// History remains available with storage ingress disabled.
	svc, host, acct, app, b := newStorageControlFixture(t, st, "http://127.0.0.1:1")
	host.enabled = false
	ctx := authmw.WithPrincipal(t.Context(), acct, nil, nil)
	start := func(id string) state.ObjectLifecycleScan {
		t.Helper()
		days := int32(1)
		if _, err := st.SetObjectBucketLifecycle(ctx, b.AccountID, b.AppID, b.ID, []api.ObjectLifecycleRule{{ID: id, Status: "Enabled", AbortIncompleteMultipartDays: &days}}); err != nil {
			t.Fatal(err)
		}
		scan, err := st.StartObjectLifecycleScan(ctx, b.AccountID, b.AppID, b.ID)
		if err != nil {
			t.Fatal(err)
		}
		return scan
	}
	read := func(query string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/lifecycle/scans"+query, nil)
		r.SetPathValue("slug", app.Slug)
		r.SetPathValue("bucket", b.ID)
		w := httptest.NewRecorder()
		svc.ListObjectLifecycleScans(w, r, acct)
		return w
	}
	readPage := func(query string) api.ObjectLifecycleScanList {
		t.Helper()
		w := read(query)
		var page api.ObjectLifecycleScanList
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &page) != nil {
			t.Fatalf("history response: %d %s", w.Code, w.Body)
		}
		return page
	}
	if page := readPage(""); page.Items == nil || len(page.Items) != 0 {
		t.Fatalf("empty history: %+v", page)
	}
	first, latest := start("old"), start("new")
	page := readPage("?limit=1")
	if len(page.Items) != 1 || page.Items[0].Scan.ID != latest.ID || page.NextCursor != latest.ID || page.Items[0].ReleasedPartBytes != "0" {
		t.Fatalf("latest history: %+v", page)
	}
	page = readPage("?limit=1&cursor=" + page.NextCursor)
	if len(page.Items) != 1 || page.Items[0].Scan.ID != first.ID || page.Items[0].Scan.State != "cancelled" || page.NextCursor != "" {
		t.Fatalf("older history: %+v", page)
	}
	for _, query := range []string{"?limit=26", "?limit=1&limit=2", "?cursor=invalid", "?other=0", "?limit=%"} {
		if w := read(query); w.Code != http.StatusBadRequest {
			t.Errorf("query %q returned %d %s", query, w.Code, w.Body)
		}
	}
}

func TestLifecycleDeletionHistoryHTTP(t *testing.T) {
	st := state.NewMemStore()
	svc, host, acct, app, b := newStorageControlFixture(t, st, "http://127.0.0.1:1")
	host.enabled = false
	ctx := authmw.WithPrincipal(t.Context(), acct, nil, nil)
	days := int32(1)
	if _, err := st.SetObjectBucketLifecycle(ctx, b.AccountID, b.AppID, b.ID, []api.ObjectLifecycleRule{{ID: "expire", Status: "Enabled", Expiration: &api.ObjectLifecycleExpiration{Days: &days}}}); err != nil {
		t.Fatal(err)
	}
	scan, err := st.StartObjectLifecycleScan(ctx, b.AccountID, b.AppID, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	read := func(ctx context.Context, id, query string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/lifecycle/scans/"+id+"/deletions"+query, nil)
		r.SetPathValue("slug", app.Slug)
		r.SetPathValue("bucket", b.ID)
		r.SetPathValue("scan", id)
		w := httptest.NewRecorder()
		svc.ListObjectLifecycleDeletions(w, r, acct)
		return w
	}
	for _, q := range []string{"?prefix=%00", "?outcome=unknown", "?limit=26", "?cursor=", "?prefix=a&prefix=b"} {
		if w := read(ctx, scan.ID, q); w.Code != http.StatusBadRequest {
			t.Errorf("query %q returned %d %s", q, w.Code, w.Body)
		}
	}
	if w := read(ctx, uuid.NewString(), ""); w.Code != http.StatusNotFound {
		t.Fatalf("unknown scan: %d %s", w.Code, w.Body)
	}
	_, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	key, err := st.CreateAPIKey(t.Context(), acct.ID, hash, "cleanup-manager", []string{api.ScopeStorageManage, api.ScopeStorageRead, api.ScopeStorageWrite})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.SetObjectBucketAccessGrant(t.Context(), acct.ID, b.ID, key.ID, state.ObjectBucketPermissionWrite); err != nil {
		t.Fatal(err)
	}
	keyCtx := authmw.WithPrincipal(t.Context(), acct, &key, nil)
	if w := read(keyCtx, scan.ID, ""); w.Code != http.StatusForbidden {
		t.Fatalf("write-only grant: %d %s", w.Code, w.Body)
	}
	if _, err = st.SetObjectBucketAccessGrant(t.Context(), acct.ID, b.ID, key.ID, state.ObjectBucketPermissionReadWrite); err != nil {
		t.Fatal(err)
	}
	w := read(keyCtx, scan.ID, "?limit=1&outcome=pending&prefix=tmp%2F")
	var page api.ObjectLifecycleDeletionList
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" ||
		json.Unmarshal(w.Body.Bytes(), &page) != nil || page.Items == nil || len(page.Items) != 0 {
		t.Fatalf("empty scan history: %d %s", w.Code, w.Body)
	}
}
