package apidserver_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 550
func TestObjectLifecycleControlValidationAndOwnership(t *testing.T) {
	e := apidserver.Setup(t, api.PlanHobby)
	if err := (*(*e.S()).RuntimeConfig()).Apply(apidserver.RuntimeConfigS3, json.RawMessage("true")); err != nil {
		t.Fatal(err)
	}
	apidserver.CreateApp(t, e, "lifecycle")
	(*e.S()).WithObjectStorage(apidserver.ObjectRegistry(t, &apidserver.FakeObjectProvider{}, &apidserver.FakeObjectProvider{}, "external"))
	b := apidserver.BucketResponse(t, e.Do(t, "POST", "/v1/apps/lifecycle/buckets", map[string]any{"name": "assets"}, nil), 201)
	path := "/v1/apps/lifecycle/buckets/" + b.ID + "/lifecycle"
	for _, body := range []any{map[string]any{}, map[string]any{"rules": []any{}}, map[string]any{"rules": nil}, map[string]any{"unknown": true, "rules": []any{}}, map[string]any{"rules": []any{map[string]any{"status": "Enabled", "expiration": map[string]any{"days": 0}}}}, map[string]any{"rules": []any{map[string]any{"status": "Enabled", "transition": true}}}} {
		if r := e.Do(t, "PUT", path, body, nil); r.Code != 400 {
			t.Fatal(r.Code, r.Body.String())
		}
	}
	// A backend with only current-object operations cannot accept expiration.
	if r := e.Do(t, "PUT", path, map[string]any{"rules": []any{map[string]any{"status": "Enabled", "expiration": map[string]any{"days": 1}}}}, nil); r.Code != 501 {
		t.Fatal(r.Code, r.Body.String())
	}
	days := int32(1)
	in := api.ObjectBucketLifecycleRequest{Rules: []api.ObjectLifecycleRule{{Status: "Enabled", AbortIncompleteMultipartDays: &days}}}
	if r := e.Do(t, "PUT", path, in, nil); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	plain, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	key, err := (*e.Store()).CreateAPIKey(t.Context(), (*e.Acct()).ID, hash, "lifecycle-manager", []string{api.ScopeStorageManage, api.ScopeStorageRead, api.ScopeStorageWrite})
	if err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"Authorization": "Bearer " + plain}
	if r := e.Do(t, "GET", path, nil, headers); r.Code != 403 {
		t.Fatal("ungranted manager", r.Code, r.Body.String())
	}
	if r := e.Do(t, "GET", path+"/scans", nil, headers); r.Code != 403 {
		t.Fatal("ungranted history", r.Code, r.Body.String())
	}
	st := (*e.Store())
	if _, err = st.SetObjectBucketAccessGrant(t.Context(), (*e.Acct()).ID, b.ID, key.ID, state.ObjectBucketPermissionRead); err != nil {
		t.Fatal(err)
	}
	if r := e.Do(t, "GET", path, nil, headers); r.Code != 403 {
		t.Fatal("read grant managed policy", r.Code, r.Body.String())
	}
	if r := e.Do(t, "GET", path+"/scans", nil, headers); r.Code != 403 {
		t.Fatal("read grant accessed history", r.Code, r.Body.String())
	}
	if _, err = st.SetObjectBucketAccessGrant(t.Context(), (*e.Acct()).ID, b.ID, key.ID, state.ObjectBucketPermissionWrite); err != nil {
		t.Fatal(err)
	}
	if r := e.Do(t, "GET", path, nil, headers); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	other, err := (*e.Store()).CreateAccount(t.Context(), "other-lifecycle@example.test", api.PlanHobby)
	if err != nil {
		t.Fatal(err)
	}
	plain, hash, err = api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = (*e.Store()).CreateAPIKey(t.Context(), other.ID, hash, "other", api.ScopesAdminOnly); err != nil {
		t.Fatal(err)
	}
	if r := e.Do(t, "GET", path, nil, map[string]string{"Authorization": "Bearer " + plain}); r.Code != 404 {
		t.Fatal("cross-account policy", r.Code, r.Body.String())
	}
	if r := e.Do(t, "GET", path+"/scans", nil, map[string]string{"Authorization": "Bearer " + plain}); r.Code != 404 {
		t.Fatal("cross-account history", r.Code, r.Body.String())
	}
	if err = (*(*e.S()).RuntimeConfig()).Apply(apidserver.RuntimeConfigS3, json.RawMessage("false")); err != nil {
		t.Fatal(err)
	}
	if r := e.Do(t, "GET", path, nil, headers); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	history := e.Do(t, "GET", path+"/scans", nil, headers)
	var page api.ObjectLifecycleScanList
	if history.Code != 200 || history.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(history.Body.Bytes(), &page) != nil || page.Items == nil {
		t.Fatal("history while ingress is disabled", history.Code, history.Body.String())
	}
	if r := e.Do(t, "DELETE", path, nil, headers); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	if r := e.Do(t, "PUT", path, in, headers); r.Code != 503 {
		t.Fatal(r.Code, r.Body.String())
	}
}

type lifecyclePreviewProvider struct {
	*apidserver.FakeObjectProvider
	listings int
}

func (p *lifecyclePreviewProvider) GetBucketVersioning(context.Context, string) (objectstorage.BucketVersioning, error) {
	return objectstorage.BucketVersioning{}, nil
}

func (p *lifecyclePreviewProvider) PutBucketVersioning(context.Context, string, string) error {
	panic("preview attempted to change bucket versioning")
}

func (p *lifecyclePreviewProvider) DeleteObject(context.Context, string, string) error {
	panic("preview attempted to delete an object")
}

func (p *lifecyclePreviewProvider) ListObjectVersionPage(context.Context, string, objectstorage.ObjectVersionListRequest) (objectstorage.ObjectVersionListPage, error) {
	p.listings++
	return objectstorage.ObjectVersionListPage{Items: []objectstorage.ListedObjectVersion{{
		Object:            objectstorage.Object{Key: "tmp/old.txt", LastModified: time.Now().UTC().AddDate(0, 0, -10)},
		ProviderVersionID: "null", IsLatest: true,
	}}}, nil
}

func TestObjectLifecyclePreviewIsReadOnlyAndRequiresReadGrant(t *testing.T) {
	e := apidserver.Setup(t, api.PlanHobby)
	if err := (*(*e.S()).RuntimeConfig()).Apply(apidserver.RuntimeConfigS3, json.RawMessage("true")); err != nil {
		t.Fatal(err)
	}
	apidserver.CreateApp(t, e, "lifecycle")
	provider := &lifecyclePreviewProvider{FakeObjectProvider: &apidserver.FakeObjectProvider{}}
	(*e.S()).WithObjectStorage(apidserver.ObjectRegistry(t, provider, provider, "external"))
	b := apidserver.BucketResponse(t, e.Do(t, "POST", "/v1/apps/lifecycle/buckets", map[string]any{"name": "assets"}, nil), 201)
	path := "/v1/apps/lifecycle/buckets/" + b.ID + "/lifecycle"

	plain, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	st, account := *e.Store(), (*e.Acct()).ID
	key, err := st.CreateAPIKey(t.Context(), account, hash, "preview-manager", []string{api.ScopeStorageManage, api.ScopeStorageRead, api.ScopeStorageWrite})
	if err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"Authorization": "Bearer " + plain}
	days := int32(7)
	in := api.ObjectBucketLifecycleRequest{Rules: []api.ObjectLifecycleRule{
		{ID: "expire-tmp", Status: "Enabled", Filter: api.ObjectLifecycleFilter{Prefix: "tmp/"}, Expiration: &api.ObjectLifecycleExpiration{Days: &days}},
	}}
	if _, err = st.SetObjectBucketAccessGrant(t.Context(), account, b.ID, key.ID, state.ObjectBucketPermissionWrite); err != nil {
		t.Fatal(err)
	}
	if r := e.Do(t, "POST", path+"/preview", in, headers); r.Code != 403 || provider.listings != 0 {
		t.Fatalf("write-only grant: %d %s (%d listings)", r.Code, r.Body, provider.listings)
	}
	if _, err = st.SetObjectBucketAccessGrant(t.Context(), account, b.ID, key.ID, state.ObjectBucketPermissionReadWrite); err != nil {
		t.Fatal(err)
	}
	r := e.Do(t, "POST", path+"/preview", in, headers)
	if r.Code != 200 || r.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("preview: %d %s", r.Code, r.Body)
	}
	var report api.ObjectLifecyclePreview
	if err := json.Unmarshal(r.Body.Bytes(), &report); err != nil || report.Partial || report.ScannedObjects != 1 ||
		len(report.Matches) != 1 || report.Matches[0] != (api.ObjectLifecyclePreviewMatch{Key: "tmp/old.txt", RuleID: "expire-tmp", Action: "permanently_delete"}) {
		t.Fatalf("preview = %+v, %v", report, err)
	}
	before := e.Do(t, "GET", path, nil, headers)
	var policy api.ObjectBucketLifecycle
	if before.Code != 200 || json.Unmarshal(before.Body.Bytes(), &policy) != nil || policy.Revision != 0 || len(policy.Rules) != 0 {
		t.Fatalf("preview changed the saved policy: %d %s", before.Code, before.Body)
	}
	if r := e.Do(t, "POST", path+"/scans", nil, headers); r.Code != 409 {
		t.Fatalf("preview enabled live discovery: %d %s", r.Code, r.Body)
	}
	if provider.listings != 1 {
		t.Fatalf("provider listings = %d", provider.listings)
	}
}
