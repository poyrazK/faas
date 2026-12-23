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

type canaryRepo struct {
	RolloutStore
	launches int
}

func (s *canaryRepo) Launch(_ context.Context, _, _ string, c aitasks.RolloutConfig) (aitasks.Rollout, error) {
	s.launches++
	return aitasks.Rollout{Config: c, ID: uuid.NewString()}, nil
}
func TestRolloutDiscovery(t *testing.T) {
	s, store, acct, _ := newTestService(t)
	s.Host = developmentHost{testHost{store}, state.App{ID: uuid.NewString()}}
	repo := &canaryRepo{}
	s.Rollouts = repo
	s.TasksEnabled = func(state.Account) bool { return true }
	input := `{"task_type":"support_ticket","success_rule":"resolved","control_route":"` + uuid.NewString() + `","candidate_route":"` + uuid.NewString() + `","deployment_id":"` + uuid.NewString() + `","prompt_id":"` + uuid.NewString() + `","prompt_version":1,"enrollment_minutes":60,"min_completion_percent":80,"min_quality_percent":80,"max_p95_ms":10000,"deadline_minutes":60}`
	w := serve(s.TaskRollout, acct, http.MethodPost, "/", "", input)
	if w.Code != 404 || repo.launches != 0 {
		t.Fatalf("dark launch %d", w.Code)
	}
	w = serve(s.ListRoutes, acct, http.MethodGet, "/", "", "")
	if strings.Contains(w.Body.String(), "task_rollouts_enabled") {
		t.Fatal("dark discovery")
	}
	s.TasksEnabled = nil
	s.RolloutsEnabled = func(a state.Account) bool { return a.ID == acct.ID }
	w = serve(s.ListRoutes, acct, http.MethodGet, "/", "", "")
	if !strings.Contains(w.Body.String(), "task_rollouts_enabled") || strings.Contains(w.Body.String(), "task_outcomes_enabled") {
		t.Fatal(w.Body)
	}
	w = serve(s.TaskRollout, acct, "POST", "/", "", strings.Replace(input, "10000", "-1", 1))
	if w.Code != 400 || repo.launches != 0 {
		t.Fatal("invalid thresholds")
	}
	w = serve(s.TaskRollout, acct, "POST", "/", "", input)
	if w.Code != 201 || repo.launches != 1 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("launch %d %s", w.Code, w.Body)
	}
}
