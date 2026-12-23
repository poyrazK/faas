package sandboxes_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type storagePolicyFixture struct {
	*pipelineFixture
	active        *api.SandboxCachePolicy
	reads, writes int
}

func (s *storagePolicyFixture) SandboxStorageInsights(_ context.Context, owner string, quota int64, proposed *api.SandboxCachePolicy) (api.SandboxStorageInsights, error) {
	s.reads++
	if owner != account || quota != api.SandboxSnapshotBytesPerAccount[api.PlanPro.PlanIndex()] {
		return api.SandboxStorageInsights{}, agentstore.ErrNotFound
	}
	out := api.SandboxStorageInsights{ActivePolicy: s.active, AvailableMB: 10.5}
	if proposed != nil {
		out.Cleanup = &api.SandboxCacheCleanup{Policy: *proposed, WouldDeleteEntries: 1, WouldDeleteMB: 1.25}
	}
	return out, nil
}

func (s *storagePolicyFixture) SetSandboxCachePolicy(_ context.Context, owner string, policy *api.SandboxCachePolicy) error {
	if owner != account {
		return agentstore.ErrNotFound
	}
	s.writes++
	s.active = policy
	return nil
}

func TestSandboxStorageInsightsAPI(t *testing.T) {
	f, p := newPipelineFixture(t)
	s := &storagePolicyFixture{pipelineFixture: p}
	f.h.Jobs = s
	ctx := t.Context()
	mb, days := 300, 3
	policy := api.SandboxCachePolicy{MaxCacheMB: &mb, CacheIdleDays: &days}
	got, err := f.client.PreviewSandboxStorageCleanup(ctx, policy)
	if err != nil || got.ActivePolicy != nil || got.Cleanup == nil || got.Cleanup.WouldDeleteMB != 1.25 || *got.Cleanup.Policy.MaxCacheMB != 300 || s.writes != 0 {
		t.Fatalf("preview %+v %v", got, err)
	}
	saved, err := f.client.PutSandboxCachePolicy(ctx, policy)
	if err != nil || *saved.CacheIdleDays != 3 || *saved.MaxCacheMB != 300 {
		t.Fatalf("save %+v %v", saved, err)
	}
	got, err = f.client.GetSandboxStorageInsights(ctx)
	if err != nil || got.ActivePolicy == nil || *got.ActivePolicy.MaxCacheMB != 300 || got.AvailableMB != 10.5 {
		t.Fatalf("insights %+v %v", got, err)
	}
	if err = f.client.DeleteSandboxCachePolicy(ctx); err != nil || s.active != nil || s.writes != 2 {
		t.Fatalf("delete %v", err)
	}
	if len(f.store.sessions) != 0 || p.plan != nil || p.event != nil {
		t.Fatal("storage operation started work")
	}
}

func TestSandboxCachePolicyValidation(t *testing.T) {
	f, p := newPipelineFixture(t)
	s := &storagePolicyFixture{pipelineFixture: p}
	f.h.Jobs = s
	for _, body := range []string{`{}`, `null`, `{"max_cache_mb":0}`, `{"max_cache_mb":4097}`, `{"max_cache_mb":1.5}`,
		`{"cache_idle_days":-1}`, `{"cache_idle_days":91}`, `{"cache_idle_days":3,"artifact_retention_days":1}`,
		`{"cache_idle_days":3}{}`} {
		for _, method := range []string{http.MethodPut, http.MethodPost} {
			req := httptest.NewRequest(method, "/v1/sandbox-storage/", strings.NewReader(body))
			w := httptest.NewRecorder()
			if method == http.MethodPut {
				f.h.CachePolicy(w, req, pro())
			} else {
				f.h.StorageInsights(w, req, pro())
			}
			if w.Code != http.StatusBadRequest {
				t.Errorf("accepted %s %s: %d", method, body, w.Code)
			}
		}
	}
	if s.reads != 0 || s.writes != 0 {
		t.Fatal("invalid input reached storage")
	}
}
