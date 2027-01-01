package jobvolumes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/jobvolumes"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fakeStore struct {
	set []agentstore.SandboxVolumeAttach
	err error
}

func (f *fakeStore) JobVolumes(context.Context, ...string) (map[string][]agentstore.JobVolume, error) {
	return map[string][]agentstore.JobVolume{"job": {{VolumeID: "v1", Name: "out", Mode: "rw", MountPath: "/out"}}}, nil
}

func (f *fakeStore) JobRunVolumes(context.Context, string) ([]agentstore.JobRunVolume, error) {
	return []agentstore.JobRunVolume{{VolumeID: "v1", Name: "out", Mode: "rw", MountPath: "/out", VersionID: "old", PublishedVersionID: "new"}}, nil
}

func (f *fakeStore) SetJobVolumes(_ context.Context, _, _ string, vols []agentstore.SandboxVolumeAttach) error {
	f.set = vols
	return f.err
}

func handler(store *fakeStore) *jobvolumes.Handler {
	return &jobvolumes.Handler{Enabled: true, Store: store,
		Job: func(http.ResponseWriter, *http.Request, state.Account) (state.Job, bool) {
			return state.Job{ID: "job", AccountID: "owner"}, true
		},
		Run: func(http.ResponseWriter, *http.Request, state.Account) (state.JobRun, bool) {
			return state.JobRun{ID: "run", JobID: "job"}, true
		},
		FansOut: func(context.Context, state.Job) bool { return false },
		Allowed: func(state.Account) bool { return true }}
}

func TestPut(t *testing.T) {
	const out = `{"volumes":[{"volume":"data","mount_path":"/data"},{"volume":"out","mount_path":"/out","mode":"rw"}]}`
	for _, tc := range []struct {
		name           string
		body           string
		plan           api.Plan
		off, flagOff   bool
		prefix         bool
		storeErr       error
		status, volume int
		code           string
	}{
		{name: "saved", body: out, status: http.StatusOK, volume: 2},
		{name: "removed", body: `{"volumes":[]}`, status: http.StatusOK},
		{name: "switch off", body: out, off: true, status: http.StatusForbidden, code: api.CodeAppVolumesUnavailable},
		{name: "flag off", body: out, flagOff: true, status: http.StatusForbidden, code: api.CodeAppVolumesUnavailable},
		{name: "free plan", body: out, plan: api.PlanFree},
		{name: "two writers", body: `{"volumes":[{"volume":"a","mount_path":"/a","mode":"rw"},{"volume":"b","mount_path":"/b","mode":"rw"}]}`},
		{name: "writes a pinned version", body: `{"volumes":[{"volume":"a","mount_path":"/a","mode":"rw","version":"v"}]}`},
		{name: "unknown mode", body: `{"volumes":[{"volume":"a","mount_path":"/a","mode":"wo"}]}`},
		{name: "system directory", body: `{"volumes":[{"volume":"a","mount_path":"/etc/a"}]}`},
		{name: "a task per object writes", body: out, prefix: true},
		{name: "a task per object reads", body: `{"volumes":[{"volume":"data","mount_path":"/data"}]}`, prefix: true, status: http.StatusOK, volume: 1},
		{name: "no such volume", body: out, storeErr: agentstore.ErrNamedVolumeNotFound, status: http.StatusNotFound, code: api.CodeSandboxVolumeNotFound},
		{name: "empty volume", body: out, storeErr: agentstore.ErrNamedVolumeNoVersion, status: http.StatusConflict, code: api.CodeVolumeNoVersion},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeStore{err: tc.storeErr}
			h := handler(store)
			h.Enabled = !tc.off
			h.Allowed = func(state.Account) bool { return !tc.flagOff }
			h.FansOut = func(context.Context, state.Job) bool { return tc.prefix }
			plan := tc.plan
			if plan == "" {
				plan = api.PlanPro
			}
			rec := httptest.NewRecorder()
			h.Put(rec, httptest.NewRequest(http.MethodPut, "/v1/jobs/train/volumes", strings.NewReader(tc.body)), state.Account{ID: "owner", Plan: plan})
			if tc.status == http.StatusOK {
				if rec.Code != http.StatusOK || len(store.set) != tc.volume || tc.volume > 0 && store.set[0].Mode != agentstore.SandboxVolumeRO {
					t.Fatalf("status %d, saved %+v: %s", rec.Code, store.set, rec.Body)
				}
				return
			}
			var p api.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code < 400 || tc.status != 0 && rec.Code != tc.status || tc.code != "" && p.Code != tc.code {
				t.Fatalf("got %d %s (%v), want %d %s", rec.Code, rec.Body, err, tc.status, tc.code)
			}
			if tc.storeErr == nil && store.set != nil {
				t.Fatal("a refused request was saved")
			}
		})
	}
}

func TestRunList(t *testing.T) {
	rec := httptest.NewRecorder()
	handler(&fakeStore{}).RunList(rec, httptest.NewRequest(http.MethodGet, "/v1/jobs/train/runs/run/volumes", nil), state.Account{ID: "owner", Plan: api.PlanPro})
	var out api.JobRunVolumeList
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out.Volumes) != 1 || out.Volumes[0].Version != "old" || out.Volumes[0].PublishedVersion != "new" {
		t.Fatalf("answered %d %s (%v)", rec.Code, rec.Body, err)
	}
}
