package sandboxes_test

// adr: 20261226180000 amendment 1 — an account starts at most
// SandboxCreatesPerMinute sessions a minute, by create and batch create
// together, however few it holds open.

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestCreatePaceBoundsChurn(t *testing.T) {
	f := newFixture(t)
	perMinute := api.SandboxCreatesPerMinute[api.PlanPro.PlanIndex()]
	create := func() (int, api.Problem) {
		t.Helper()
		code, p, _ := createWith(t, f, pro(), `{"preset":"codex"}`)
		// The session ends at once, so no cap on open sessions is near.
		f.store.sessions = nil
		return code, p
	}
	for i := range perMinute {
		if code, p := create(); code != http.StatusCreated {
			t.Fatalf("create %d of %d a minute = %d %+v", i+1, perMinute, code, p)
		}
	}
	code, p := create()
	if code != http.StatusTooManyRequests || p.Code != api.CodeAgentLimit ||
		!strings.Contains(p.Detail, fmt.Sprintf("%d new sandbox sessions a minute", perMinute)) ||
		!strings.Contains(p.Detail, "SandboxCreatesPerMinute") {
		t.Fatalf("a create past the pace = %d %+v", code, p)
	}
	// A batch draws on the same pace, and a refused one uses none of it.
	if code := f.call(t, f.h.BatchCreate, pro(), http.MethodPost, "/v1/sandboxes:batch_create", `{"count":2,"preset":"codex"}`, "", &p); code != http.StatusTooManyRequests {
		t.Fatalf("a batch past the pace = %d %+v", code, p)
	}
	// The pace refills with time: a second gives back a sixtieth of it.
	f.now = f.now.Add(time.Second + time.Millisecond)
	for i := range perMinute / 60 {
		if code, p := create(); code != http.StatusCreated {
			t.Fatalf("create %d after a second = %d %+v", i+1, code, p)
		}
	}
	if code, p := create(); code != http.StatusTooManyRequests {
		t.Fatalf("a create past the refilled pace = %d %+v", code, p)
	}
}

// A create the store refuses started no VM, so it uses none of the pace: a
// client retrying at a cap on open sessions is not then refused for pace.
func TestCreatePaceGivesBackWhatTheStoreRefused(t *testing.T) {
	f := newFixture(t)
	idx := api.PlanPro.PlanIndex()
	f.store.queued = api.AgentRunQueuedPerAccount[idx]
	for range api.SandboxCreatesPerMinute[idx] + 1 {
		if code, p, _ := createWith(t, f, pro(), `{"preset":"codex"}`); code != http.StatusTooManyRequests || strings.Contains(p.Detail, "SandboxCreatesPerMinute") {
			t.Fatalf("a create at the queued cap = %d %+v", code, p)
		}
	}
	f.store.queued = 0
	if code, p, _ := createWith(t, f, pro(), `{"preset":"codex"}`); code != http.StatusCreated {
		t.Fatalf("a create after the refusals = %d %+v", code, p)
	}
}

func TestCreatePaceAnswersWhenToRetry(t *testing.T) {
	p := api.ErrSandboxCreateRate(api.PlanFree, 10, 5500*time.Millisecond)
	if p.Status != http.StatusTooManyRequests || len(p.HasHeader("Retry-After")) != 1 || p.HasHeader("Retry-After")[0] != "6" || !strings.Contains(p.Detail, "retry after 6 s") {
		t.Fatalf("problem = %+v", p)
	}
}
