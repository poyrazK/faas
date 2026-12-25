package agents_test

// adr: 20261224201500 — an owner reads, accepts, edits and forgets facts,
// and no lost query parameter forgets every tenant.

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestMemoryRoutes(t *testing.T) {
	path := map[string]string{"agent": "triage", "memory": uuid.NewString()}
	store := &fakeStore{memories: []agentstore.RunMemory{{ID: "a", Text: "one", State: "pending", CreatedAt: time.UnixMicro(7)}, {ID: "b", Text: "two", State: "active"}}}
	h := newHandler(store)

	rec := serve(h.ListMemories, api.PlanPro, http.MethodGet, "/?tenant=none&state=pending&limit=1", "", path)
	var page api.AgentRunMemoryList
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != http.StatusOK || len(page.Items) != 1 || page.NextAfter != "7_a" {
		t.Fatalf("list %d %s %v", rec.Code, rec.Body, err)
	}
	if f := store.memoryFilter; !f.Tenant.Set || f.Tenant.ID != "" || f.State != "pending" || f.Limit != 2 {
		t.Fatalf("filter %+v", f)
	}
	if rec := serve(h.ListMemories, api.PlanPro, http.MethodGet, "/?state=old", "", path); rec.Code == http.StatusOK {
		t.Fatalf("unknown state: %d", rec.Code)
	}

	for _, tc := range []struct {
		body   string
		ok     bool
		change agentstore.RunMemoryChange
	}{
		{`{"state":"active"}`, true, agentstore.RunMemoryChange{Accept: true, By: "account"}},
		{`{"text":" Ships on Fridays. "}`, true, agentstore.RunMemoryChange{Text: "Ships on Fridays.", By: "account"}},
		{`{}`, false, agentstore.RunMemoryChange{}},
		{`{"state":"pending"}`, false, agentstore.RunMemoryChange{}},
		{`{"text":"` + strings.Repeat("a ", api.AgentMemoryFactMaxBytes) + `"}`, false, agentstore.RunMemoryChange{}},
	} {
		store.memoryChange = agentstore.RunMemoryChange{}
		rec := serve(h.ChangeMemory, api.PlanPro, http.MethodPatch, "/", tc.body, path)
		if (rec.Code == http.StatusOK) != tc.ok || store.memoryChange != tc.change {
			t.Errorf("%.40s: %d %+v", tc.body, rec.Code, store.memoryChange)
		}
	}

	if rec := serve(h.DeleteMemories, api.PlanPro, http.MethodDelete, "/", "", path); rec.Code == http.StatusOK || len(store.forgot) != 0 {
		t.Fatalf("without a tenant: %d %+v", rec.Code, store.forgot)
	}
	if rec := serve(h.DeleteMemories, api.PlanPro, http.MethodDelete, "/?tenant=none", "", path); rec.Code != http.StatusOK || len(store.forgot) != 1 {
		t.Fatalf("own runs: %d %+v", rec.Code, store.forgot)
	}
	if rec := serve(h.DeleteMemory, api.PlanPro, http.MethodDelete, "/", "", path); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
	store.err = agentstore.ErrNotFound
	if rec := serve(h.DeleteMemory, api.PlanPro, http.MethodDelete, "/", "", path); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), api.CodeAgentMemoryNotFound) {
		t.Fatalf("missing: %d %s", rec.Code, rec.Body)
	}
}
