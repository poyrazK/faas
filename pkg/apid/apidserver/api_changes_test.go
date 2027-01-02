package apidserver_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20270101120000
func TestAPIChangesAPI(t *testing.T) {
	f := newScheduleFixture(t, "http-app")
	srv, store, ctx := *f.e.S(), *f.e.Store(), context.Background()
	app, err := store.AppBySlug(ctx, "http-app")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, digest := range []byte{'a', 'b'} {
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: imageRef(digest), Status: state.DeployPending})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, d.ID)
	}
	read := func(want int) (out api.APIChanges) {
		t.Helper()
		if rec := guardDo(t, f.e, http.MethodGet, "/v1/deployments/"+ids[1]+"/api-changes", nil, &out); rec.Code != want {
			t.Fatalf("GET = %d, want %d: %s", rec.Code, want, rec.Body)
		}
		return out
	}
	if err := srv.InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	flag := capabilityFlag(t, "api-change-check")
	srv.SeedPlatformFlag(flag, platformflags.Definition{Enabled: true, Default: false})
	read(http.StatusNotFound)
	// The seeded app has no max_concurrency, which every update validates.
	block, bad, two := api.APIChangePolicyBlock, "refuse", 2
	if rec := guardDo(t, f.e, http.MethodPatch, "/v1/apps/http-app", api.UpdateAppRequest{APIChangeCheck: &block}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("setting with the preview off = %d %s", rec.Code, rec.Body)
	}
	srv.SeedPlatformFlag(flag, platformflags.Definition{Enabled: true, Default: true})
	if got := read(http.StatusOK); got.Status != api.APIChangesNotChecked || got.Note == "" || got.CheckedAt != nil || got.Changes == nil {
		t.Fatalf("unchecked = %+v", got)
	}
	if err := store.SaveDeploymentAPIChanges(ctx, state.APIChangeRecord{DeploymentID: ids[1], BaselineDeploymentID: ids[0], Status: api.APIChangesBreaking, Policy: "warn",
		APIChangeFindings: state.APIChangeFindings{Total: 1, Changes: []api.APIChange{{Kind: "operation_removed", Method: "GET", Path: "/a", Summary: "GET /a removed"}}}}); err != nil {
		t.Fatal(err)
	}
	// The memory store has no telemetry: the changes are shown without callers.
	if got := read(http.StatusOK); got.Status != api.APIChangesBreaking || got.Total != 1 || len(got.Changes) != 1 || got.Changes[0].Callers != nil ||
		got.CallersStatus == api.APICallersKnown || got.CallersStatus == "" || got.CheckedAt == nil || got.DeploymentID != ids[1] {
		t.Fatalf("checked = %+v", got)
	}
	if rec := guardDo(t, f.e, http.MethodPatch, "/v1/apps/http-app", api.UpdateAppRequest{APIChangeCheck: &bad, MaxConcurrency: &two}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid setting = %d %s", rec.Code, rec.Body)
	}
	var updated api.AppResponse
	if rec := guardDo(t, f.e, http.MethodPatch, "/v1/apps/http-app", api.UpdateAppRequest{APIChangeCheck: &block, MaxConcurrency: &two}, &updated); rec.Code != http.StatusOK || updated.APIChangeCheck != block {
		t.Fatalf("setting = %d %q: %s", rec.Code, updated.APIChangeCheck, rec.Body)
	}
}
