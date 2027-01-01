package appvolumes_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appvolumes"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fakeStore struct {
	set *agentstore.AppVolumesSet
	err error
	// vols, when set, are the app's volumes.
	vols []agentstore.AppVolume
}

func (f *fakeStore) AppVolumes(context.Context, string) ([]agentstore.AppVolume, error) {
	if f.vols != nil {
		return f.vols, nil
	}
	return []agentstore.AppVolume{{VolumeID: "v1", Name: "weights", MountPath: "/data", LatestVersionID: "new", DeployedVersionID: "old"}}, nil
}

func (f *fakeStore) SetAppVolumes(_ context.Context, in agentstore.AppVolumesSet) error {
	f.set = &in
	return f.err
}

func TestPut(t *testing.T) {
	const one = `{"volumes":[{"volume":"weights","mount_path":"/data"}]}`
	for _, tc := range []struct {
		name     string
		off      bool
		flagOff  bool
		plan     api.Plan
		actor    string
		body     string
		storeErr error
		status   int
		code     string
	}{
		{name: "saved", body: one, status: http.StatusOK},
		{name: "removed", body: `{"volumes":[]}`, status: http.StatusOK},
		{name: "teammate", actor: "mate", body: one, status: http.StatusOK},
		{name: "inside the app", body: `{"volumes":[{"volume":"weights","mount_path":"/app/weights"}]}`, status: http.StatusOK},
		{name: "switch off", off: true, body: one, status: http.StatusForbidden, code: api.CodeAppVolumesUnavailable},
		{name: "flag off", flagOff: true, body: one, status: http.StatusForbidden, code: api.CodeAppVolumesUnavailable},
		{name: "free plan", plan: api.PlanFree, body: one, code: "any"},
		{name: "too many", plan: api.PlanHobby, body: `{"volumes":[{"volume":"a","mount_path":"/a"},{"volume":"b","mount_path":"/b"},{"volume":"c","mount_path":"/c"}]}`, code: "any"},
		{name: "over the app", body: `{"volumes":[{"volume":"weights","mount_path":"/app"}]}`, code: "any"},
		{name: "system directory", body: `{"volumes":[{"volume":"weights","mount_path":"/etc/x"}]}`, code: "any"},
		{name: "nested", body: `{"volumes":[{"volume":"a","mount_path":"/data"},{"volume":"b","mount_path":"/data/b"}]}`, code: "any"},
		{name: "unnamed", body: `{"volumes":[{"mount_path":"/data"}]}`, code: "any"},
		{name: "no such volume", body: one, storeErr: agentstore.ErrNamedVolumeNotFound, status: http.StatusNotFound, code: api.CodeSandboxVolumeNotFound},
		{name: "no such version", body: one, storeErr: agentstore.ErrNamedVolumeVersionNotFound, status: http.StatusNotFound, code: api.CodeSandboxVolumeVersionNotFound},
		{name: "not shared", actor: "mate", body: one, storeErr: agentstore.ErrAppVolumeNotShared, status: http.StatusForbidden, code: api.CodeVolumeNotShared},
		{name: "database down", body: one, storeErr: errors.New("down"), status: http.StatusServiceUnavailable, code: "any"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, actor := tc.plan, tc.actor
			if plan == "" {
				plan = api.PlanPro
			}
			if actor == "" {
				actor = "owner"
			}
			store := &fakeStore{err: tc.storeErr}
			h := &appvolumes.Handler{Enabled: !tc.off, Store: store,
				App: func(http.ResponseWriter, *http.Request, state.Account) (state.App, bool) {
					return state.App{ID: "app", AccountID: "owner"}, true
				},
				Actor:   func(*http.Request, state.Account) state.Account { return state.Account{ID: actor} },
				Allowed: func(state.Account, state.App) bool { return !tc.flagOff }}
			rec := httptest.NewRecorder()
			h.Put(rec, httptest.NewRequest(http.MethodPut, "/v1/apps/shop/volumes", strings.NewReader(tc.body)), state.Account{ID: "owner", Plan: plan})
			if tc.code != "" {
				var p api.Problem
				if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code < 400 {
					t.Fatalf("status %d, body %s, want a problem", rec.Code, rec.Body)
				}
				if tc.status != 0 && rec.Code != tc.status || tc.code != "any" && p.Code != tc.code {
					t.Fatalf("got %d %s, want %d %s", rec.Code, p.Code, tc.status, tc.code)
				}
				if tc.storeErr == nil && store.set != nil {
					t.Fatal("a refused request was saved")
				}
				return
			}
			if rec.Code != tc.status {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			if store.set == nil || store.set.Teammate != (actor != "owner") || store.set.AccountID != "owner" {
				t.Fatalf("saved %+v", store.set)
			}
			var out api.AppVolumeList
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out.Volumes) != 1 || out.Volumes[0].DeployedVersion != "old" {
				t.Fatalf("answered %s (%v)", rec.Body, err)
			}
		})
	}
}

// A refresh deploys only when a new deployment would read something else.
func TestRefresh(t *testing.T) {
	for _, tc := range []struct {
		name     string
		vols     []agentstore.AppVolume
		body     string
		problem  *api.Problem
		status   int
		deployed bool
	}{
		{name: "newer data", body: `{}`, status: http.StatusAccepted, deployed: true},
		{name: "up to date", body: `{}`, vols: []agentstore.AppVolume{{VolumeID: "v1", LatestVersionID: "a", DeployedVersionID: "a"}}, status: http.StatusOK},
		{name: "forced", body: `{"force":true}`, vols: []agentstore.AppVolume{{VolumeID: "v1", LatestVersionID: "a", DeployedVersionID: "a"}}, status: http.StatusAccepted, deployed: true},
		{name: "pinned", body: `{}`, vols: []agentstore.AppVolume{{VolumeID: "v1", VersionID: "a", LatestVersionID: "b", DeployedVersionID: "a"}}, status: http.StatusOK},
		{name: "newly pinned", body: `{}`, vols: []agentstore.AppVolume{{VolumeID: "v1", VersionID: "a", LatestVersionID: "b", DeployedVersionID: "b"}}, status: http.StatusAccepted, deployed: true},
		{name: "no volumes", body: `{}`, vols: []agentstore.AppVolume{}, status: http.StatusBadRequest},
		{name: "refused", body: `{}`, problem: api.NewProblem(http.StatusConflict, "x", "x", "x"), status: http.StatusConflict, deployed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deployed := false
			h := &appvolumes.Handler{Enabled: true, Store: &fakeStore{vols: tc.vols},
				App: func(http.ResponseWriter, *http.Request, state.Account) (state.App, bool) {
					return state.App{ID: "app"}, true
				},
				Allowed: func(state.Account, state.App) bool { return true },
				Redeploy: func(context.Context, state.App) (api.DeploymentResponse, *api.Problem) {
					deployed = true
					return api.DeploymentResponse{ID: "dep"}, tc.problem
				}}
			rec := httptest.NewRecorder()
			h.Refresh(rec, httptest.NewRequest(http.MethodPost, "/v1/apps/shop/volumes/refresh", strings.NewReader(tc.body)), state.Account{ID: "owner", Plan: api.PlanPro})
			var out api.RefreshAppVolumesResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != tc.status || deployed != tc.deployed {
				t.Fatalf("status %d, deployed %v, body %s", rec.Code, deployed, rec.Body)
			}
			if rec.Code == http.StatusOK && !out.UpToDate || rec.Code == http.StatusAccepted && (out.Deployment == nil || out.Deployment.ID != "dep") {
				t.Fatalf("answered %s", rec.Body)
			}
		})
	}
}
