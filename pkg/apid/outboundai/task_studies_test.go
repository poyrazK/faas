package outboundai

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/aitasks"
	"github.com/onebox-faas/faas/pkg/state"
)

type taskTestStore struct {
	TaskStore
	created bool
}

func (m *taskTestStore) Create(_ context.Context, _, _ string, c aitasks.Config) (aitasks.Study, error) {
	m.created = true
	return aitasks.Study{ID: uuid.NewString(), Config: c, RoutesCurrent: true}, nil
}
func TestTaskDiscovery(t *testing.T) {
	s, store, acct, _ := newTestService(t)
	s.Host = developmentHost{testHost{store}, state.App{ID: uuid.NewString()}}
	repo := &taskTestStore{}
	s.Tasks = repo
	s.ComparisonsEnabled = func(state.Account) bool { return true }
	input := `{"task_type":"resolution","control_route":"` + uuid.NewString() + `","candidate_route":"` + uuid.NewString() + `","min_completion_percent":80,"min_quality_percent":85,"max_p95_ms":30000,"deadline_minutes":60}`
	w := serve(s.TaskStudies, acct, http.MethodPost, "/", "", input)
	if w.Code != 404 || repo.created {
		t.Fatalf("gated %d", w.Code)
	}
	list := func(on bool) {
		t.Helper()
		w := serve(s.ListRoutes, acct, http.MethodGet, "/", "", "")
		if w.Code != 200 || strings.Contains(w.Body.String(), "task_outcomes_enabled") != on {
			t.Fatalf("list %d %s", w.Code, w.Body)
		}
	}
	list(false)
	s.ComparisonsEnabled = nil
	s.TasksEnabled = func(a state.Account) bool { return a.ID == acct.ID }
	list(true)
	w = serve(s.TaskStudies, acct, "POST", "/", "", strings.Replace(input, "30000", "-1", 1))
	if w.Code != 400 || repo.created {
		t.Fatal("invalid thresholds accepted")
	}
	w = serve(s.TaskStudies, acct, "POST", "/", "", input)
	if w.Code != 201 || !repo.created || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("create %d %s", w.Code, w.Body)
	}
}
