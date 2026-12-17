// adr: 20261216183900
package apidserver_test

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

type agentStorageFixture struct {
	backend       objectstorage.Backend
	gateway       http.Handler
	puts, deletes atomic.Int32
}

func setupAgentStorage(t *testing.T, e *apidserver.TestEnv) *agentStorageFixture {
	t.Helper()
	t.Setenv("FAAS_AGENT_OBSERVABILITY", "1")
	t.Setenv("FAAS_AGENT_STORAGE", "1")
	t.Setenv("FAAS_AGENT_STORAGE_LINKS", "1")
	t.Setenv("FAAS_AGENT_STORAGE_WRITES", "1")
	s, st := *e.S(), *e.Store()
	identity, teardown := apidserver.WithTestIdentities(t)
	t.Cleanup(teardown)
	f := new(agentStorageFixture)
	native := new(signedURLNative)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/new.bin") {
			if r.Method == http.MethodPut {
				data, err := io.ReadAll(r.Body)
				if err != nil || string(data) != "abc" || r.Header.Get("If-None-Match") != "*" {
					t.Error("provider received incorrect content or a non-conditional write")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if f.puts.Add(1) > 1 {
					w.WriteHeader(http.StatusPreconditionFailed)
					_, _ = io.WriteString(w, `<Error><Code>PreconditionFailed</Code></Error>`)
					return
				}
			}
			native.serve(w, r)
			return
		}
		version := r.URL.Query().Get("versionId")
		if r.Method == http.MethodDelete {
			if version != "native-version" || !strings.HasSuffix(r.URL.Path, "/docs/example") || r.Header.Get("X-Amz-Bypass-Governance-Retention") != "" {
				t.Error("unexpected native deletion target or retention override")
				w.WriteHeader(400)
				return
			}
			f.deletes.Add(1)
			w.Header().Set("X-Amz-Version-Id", version)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodHead {
			if version != "" {
				w.Header().Set("X-Amz-Version-Id", version)
			}
			w.Header().Set("ETag", `"etag"`)
			w.Header().Set("Content-Length", "3")
			return
		}
		if r.Method != http.MethodGet || r.URL.Query().Get("prefix") != "docs/" {
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		if r.URL.Query().Has("versions") {
			_, _ = io.WriteString(w, `<ListVersionsResult><EncodingType>url</EncodingType><IsTruncated>false</IsTruncated><Version><Key>docs/example</Key><VersionId>native-version</VersionId><IsLatest>true</IsLatest><Size>3</Size><ETag>&quot;etag&quot;</ETag><LastModified>2026-10-02T11:00:00Z</LastModified></Version></ListVersionsResult>`)
			return
		}
		_, _ = io.WriteString(w, `<ListBucketResult><EncodingType>url</EncodingType><IsTruncated>false</IsTruncated><Contents><Key>docs/example</Key><Size>3</Size></Contents></ListBucketResult>`)
	}))
	t.Cleanup(upstream.Close)
	_, _, f.backend, _ = seedEncryptionJournalStorage(t, s, st, *e.Acct(), upstream.URL)
	(*s.ObjectStorage()).PublicEndpoint = "https://objects.example.test"
	_, err := st.UpsertRuntimeConfig(t.Context(), state.RuntimeConfigUpdate{Key: apidserver.RuntimeConfigS3, Scope: state.RuntimeConfigScopeGlobal, DesiredValue: apidserver.BoolJSON(true), ApplyMode: state.RuntimeConfigApplyHot, Reason: "agent storage test"})
	if err != nil {
		t.Fatal(err)
	}
	if err := (*s.RuntimeConfig()).Reconcile(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	f.gateway = newSignedURLTestGateway(t, s, st, identity)
	return f
}

func agentTestBucket(t *testing.T, st *state.MemStore, app state.App, backend objectstorage.Backend) string {
	t.Helper()
	ctx := t.Context()
	b, err := st.ReserveObjectBucket(ctx, state.ObjectBucket{ID: uuid.NewString(), AccountID: app.AccountID, OrgID: app.OrgID, AppID: app.ID, Name: "reports", Scope: api.DefaultEnvScope, BackendID: backend.ID, BackendFingerprint: backend.Fingerprint, PhysicalName: "internal-physical", Region: "us-east-1"}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.ClaimObjectBucket(ctx, app.AccountID, app.ID, b.ID, "create", "provisioning"); err != nil {
		t.Fatal(err)
	}
	if err = st.FinishObjectBucket(ctx, b.ID, "create", "ready"); err != nil {
		t.Fatal(err)
	}
	if err = st.ClaimObjectInventory(ctx, b.ID, "baseline"); err != nil {
		t.Fatal(err)
	}
	if err = st.FinishObjectInventory(ctx, b.ID, "baseline", 0, 0); err != nil {
		t.Fatal(err)
	}
	return b.ID
}

func TestHostedAgentStorageAccess(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	setupAgentStorage(t, &e)
	_, _, call := agentToolTextFixture(t, &e, api.ScopeStorageWrite)
	if got := call("no-read", "list_buckets", map[string]any{}); !strings.Contains(got, "unavailable") {
		t.Fatal(got)
	}
}

func TestHostedAgentStorageDeletion(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	f := setupAgentStorage(t, &e)
	st, ctx := *e.Store(), t.Context()
	app, key, call := agentChangeFixture(t, &e, api.ScopeStorageRead, api.ScopeStorageWrite)
	id := agentTestBucket(t, st, app, f.backend)
	if _, err := st.SetObjectBucketAccessGrant(ctx, app.AccountID, id, key.ID, state.ObjectBucketPermissionReadWrite); err != nil {
		t.Fatal(err)
	}
	page := call("versions", "list_object_versions", map[string]any{"bucket_id": id, "prefix": "docs/"})
	items, ok := page["items"].([]any)
	if !ok || len(items) != 1 {
		t.Fatal(page)
	}
	version := items[0].(map[string]any)["version_id"].(string)
	if !state.ValidObjectVersionID(version) || version == "null" {
		t.Fatal("expected a public immutable version")
	}
	args := map[string]any{"bucket_id": id, "key": "docs/example", "version_id": version}
	plan := call("plan", "plan_object_deletion", args)
	if plan["status"] != "planned" || plan["version_id"] != version {
		t.Fatal(plan)
	}
	args["review_id"] = plan["review_id"]
	const request = "request_object_deletion"
	proposal := call("ask", request, args)
	approval, ok := proposal["approval_id"].(string)
	if !ok || f.deletes.Load() != 0 {
		t.Fatal(proposal)
	}
	if err := st.DecideAgentApproval(ctx, approval, true, app.AccountID, ""); err != nil {
		t.Fatal(err)
	}
	args["approval_id"] = approval
	first := call("delete", request, args)
	replay := call("receipt", request, args)
	if first["status"] != "completed" || first["deletion_id"] == nil || !maps.Equal(first, replay) || f.deletes.Load() != 1 {
		t.Fatal(first, replay, f.deletes.Load())
	}
}

func TestHostedAgentStorage(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	f := setupAgentStorage(t, &e)
	st, ctx := *e.Store(), t.Context()
	app, key, call := agentToolTextFixture(t, &e, api.ScopeStorageRead, api.ScopeStorageWrite)
	id := agentTestBucket(t, st, app, f.backend)
	grant := func(permission string) {
		t.Helper()
		if _, err := st.SetObjectBucketAccessGrant(ctx, app.AccountID, id, key.ID, permission); err != nil {
			t.Fatal(err)
		}
	}
	check := func(op string, args map[string]any, want string) string {
		t.Helper()
		body := call(uuid.NewString(), op, args)
		if !strings.Contains(body, want) || strings.Contains(body, "internal-physical") || strings.Contains(body, "fixture-secret") {
			t.Fatalf("%s expected %s", op, want)
		}
		return body
	}
	grant(state.ObjectBucketPermissionWrite)
	check("list_buckets", map[string]any{}, `"items":[]`)
	target := map[string]any{"bucket_id": id, "key": "docs/example"}
	check("get_object_metadata", target, "unavailable")
	grant(state.ObjectBucketPermissionRead)
	check("list_buckets", map[string]any{}, "reports")
	check("list_objects", map[string]any{"bucket_id": id, "prefix": "docs/"}, "docs/example")
	check("get_object_metadata", target, `"size_bytes":3`)
	check("create_download_link", target, "https://objects.example.test/")
	args := map[string]any{"bucket_id": id, "key": "new.bin", "content_base64": "YWJj"}
	check("plan_object_upload", args, "unavailable")
	grant(state.ObjectBucketPermissionReadWrite)
	// Let the real gateway settle the tracked PUT before the next approval.
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PUT" || r.Host != "objects.example.test" || r.URL.Query().Get("X-Amz-Signature") == "" ||
			r.Header.Get("If-None-Match") != "*" || r.Header.Get("Authorization") != "" || r.ContentLength != 3 {
			t.Error("unexpected signed gateway request")
			w.WriteHeader(400)
			return
		}
		f.gateway.ServeHTTP(w, r)
	}))
	defer gateway.Close()
	if err := (*e.S()).Object().SetBackupGatewayAddress(gateway.Listener.Addr().String()); err != nil {
		t.Fatal(err)
	}
	var plan struct {
		Review string `json:"review_id"`
	}
	if err := json.Unmarshal([]byte(check("plan_object_upload", args, "planned")), &plan); err != nil {
		t.Fatal(err)
	}
	args["review_id"] = plan.Review
	for i, want := range []string{"uploaded", "blocked"} {
		delete(args, "approval_id")
		var proposal struct {
			ID string `json:"approval_id"`
		}
		if err := json.Unmarshal([]byte(check("request_object_upload", args, "requested")), &proposal); err != nil {
			t.Fatal(err)
		}
		args["approval_id"] = proposal.ID
		if err := st.DecideAgentApproval(ctx, proposal.ID, true, app.AccountID, ""); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			grant(state.ObjectBucketPermissionRead)
			check("request_object_upload", args, "unavailable")
			if f.puts.Load() != 0 {
				t.Fatal("revoked write grant still authorized")
			}
			grant(state.ObjectBucketPermissionReadWrite)
		}
		result := check("request_object_upload", args, want)
		if strings.Contains(result, "Signature") || strings.Contains(result, "YWJj") {
			t.Fatal("write credentials or body disclosed")
		}
		check("request_object_upload", args, "unknown")
		if f.puts.Load() != int32(i+1) {
			t.Fatal("unexpected number of provider writes", f.puts.Load())
		}
	}
	var link struct{ URL string }
	if err := json.Unmarshal([]byte(check("create_download_link", map[string]any{"bucket_id": id, "key": "new.bin"}, "https://objects.example.test/")), &link); err != nil {
		t.Fatal(err)
	}
	get := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		f.gateway.ServeHTTP(w, httptest.NewRequest(http.MethodGet, link.URL, nil))
		return w
	}
	if got := get(); got.Code != http.StatusOK || got.Body.String() != "abc" {
		t.Fatal("signed download failed", got.Code)
	}
	grant(state.ObjectBucketPermissionWrite)
	if got := get(); got.Code != http.StatusForbidden {
		t.Fatal("read grant revocation did not invalidate the download", got.Code)
	}
}
