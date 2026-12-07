package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestOperatorMultipartRecoveryHTTP(t *testing.T) {
	const path = "/v1/admin/ops/object-storage/multipart-recovery"
	ctx := t.Context()
	env := apidserver.NewObsEnv(t, api.ScopesAdminOnly, "ops@faas.dev", "ops@faas.dev")
	store := *env.Store()
	account, err := store.CreateAccount(ctx, "tenant-multipart@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "multipart-incident", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	bucket, err := store.ReserveObjectBucket(ctx, state.ObjectBucket{ID: uuid.NewString(), AccountID: account.ID, AppID: app.ID,
		Name: "assets", Scope: "default", Region: "us-east-1", BackendID: "slow", PhysicalName: "multipart-incident"}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimObjectBucket(ctx, account.ID, app.ID, bucket.ID, "create", "provisioning"); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishObjectBucket(ctx, bucket.ID, "create", "ready"); err != nil {
		t.Fatal(err)
	}
	u, err := store.ReserveObjectMultipartUpload(ctx, state.ObjectMultipartUpload{
		ID: uuid.NewString(), AccountID: account.ID, AppID: app.ID, BucketID: bucket.ID, Key: "private-object-key",
		ExpiresAt: time.Now().Add(time.Hour),
	}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimObjectMultipartUpload(ctx, account.ID, app.ID, bucket.ID, u.ID, "init", state.ObjectMultipartInitiating, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := store.ActivateObjectMultipartUpload(ctx, u.ID, "init", "private-provider-id"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimObjectMultipartUpload(ctx, account.ID, app.ID, bucket.ID, u.ID, "abort", state.ObjectMultipartAborting, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := store.RetryObjectMultipartUpload(ctx, u.ID, "abort", "temporary", time.Hour); err != nil {
		t.Fatal(err)
	}
	res := env.DoAdmin(t, http.MethodGet, path+"?backend=slow", nil, nil)
	var page api.OperatorMultipartRecoveryResponse
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &page) != nil || len(page.Items) != 1 ||
		page.Items[0].UploadID != u.ID || page.Items[0].FirstFailedAt == nil {
		t.Fatalf("queue = %d %s", res.Code, res.Body)
	}
	for _, private := range []string{"private-object-key", "private-provider-id"} {
		if strings.Contains(res.Body.String(), private) {
			t.Fatalf("queue exposed storage data: %s", res.Body)
		}
	}
	q := url.Values{"operation": {page.Items[0].Operation}, "expected_retry_at": {page.Items[0].RetryAt.Format(time.RFC3339Nano)}, "reason": {"repaired_backend"}}
	retry := path + "/" + u.ID + "/retry?"
	apidserver.AssertProblem(t, env.DoAdmin(t, http.MethodPost, retry+q.Encode(), nil, nil), http.StatusBadRequest, api.CodeValidation)
	q.Set("confirm", "true")
	res = env.DoAdmin(t, http.MethodPost, retry+q.Encode(), nil, nil)
	if res.Code != http.StatusOK {
		t.Fatalf("advance retry = %d %s", res.Code, res.Body)
	}
	apidserver.AssertProblem(t, env.DoAdmin(t, http.MethodPost, retry+q.Encode(), nil, nil), http.StatusConflict, api.CodeConflict)

	tenant := apidserver.NewObsEnv(t, api.ScopesAdminOnly, "ops@faas.dev", "not-an-operator@example.test")
	if res := tenant.DoAdmin(t, http.MethodGet, path+"?backend=slow", nil, nil); res.Code != http.StatusForbidden {
		t.Fatalf("non-operator queue request = %d %s", res.Code, res.Body)
	}
}
