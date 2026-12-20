package outboundai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/agentcheck"
	"github.com/onebox-faas/faas/pkg/aitasks"
	"github.com/onebox-faas/faas/pkg/state"
)

type checkedRepo struct {
	canaryRepo
	checked, plans, pins int
	account, app         string
}

func (s *checkedRepo) Plan(_ context.Context, a, app string, r aitasks.PlanRequest) (aitasks.Plan, error) {
	s.plans++
	s.account, s.app = a, app
	return aitasks.Plan{Status: "short_sample"}, nil
}
func (s *checkedRepo) AgentPins(_ context.Context, a, app string, c aitasks.RolloutConfig) (agentcheck.Pins, error) {
	s.pins++
	return agentcheck.Pins{App: app}, nil
}
func (s *checkedRepo) LaunchVerified(_ context.Context, a, app string, c aitasks.RolloutConfig, token string) (aitasks.Rollout, error) {
	s.checked++
	if token != "valid" {
		return aitasks.Rollout{}, agentcheck.ErrRoutes
	}
	return aitasks.Rollout{AgentRun: "run-1"}, nil
}
func (s *checkedRepo) Rollouts(context.Context, string, string) ([]aitasks.Rollout, error) {
	return []aitasks.Rollout{{AgentRun: "run-1"}}, nil
}

type qualityStore struct {
	checkedRepo
	show bool
}

func (s *qualityStore) Rollouts(context.Context, string, string) ([]aitasks.Rollout, error) {
	return []aitasks.Rollout{{Config: aitasks.RolloutConfig{MaxPassLossPP: new(float64)}}}, nil
}
func (s *qualityStore) Review(_ context.Context, k aitasks.Scope) (aitasks.Review, error) {
	s.show = k.QualityCost
	r := aitasks.Review{QualityCost: &aitasks.QualityReview{Action: "keep_control"}}
	r.Rollout.Config.MaxPassLossPP = new(float64)
	return r, nil
}
func TestRolloutQualityDiscovery(t *testing.T) {
	s, store, acct, _ := newTestService(t)
	s.Host = developmentHost{testHost{store}, state.App{ID: uuid.NewString()}}
	repo := &qualityStore{}
	s.Rollouts = repo
	s.RolloutsEnabled = func(state.Account) bool { return true }
	s.PlanningEnabled = func(state.Account) bool { return true }
	on := false
	s.QualityCostEnabled = func(a state.Account) bool { return on && a.ID == acct.ID }
	c := aitasks.RolloutConfig{Config: aitasks.Config{TaskType: "support", Control: uuid.NewString(), Candidate: uuid.NewString(), MinQuality: 95, MinCompletion: 80, DeadlineMinutes: 10, MaxP95MS: 1000}, Success: "resolved", Version: 1, Window: 60, Deployment: uuid.NewString(), PromptID: uuid.NewString(), MaxPassLossPP: new(float64)}
	body, _ := json.Marshal(c)
	plan := `{"config":` + string(body) + `,"eligible_per_day":1000,"expected_completion_percent":90,"quality_failures":0,"control_quality_failures":1}`
	for _, enabled := range []bool{false, true, false} {
		on = enabled
		w := serve(s.TaskRollout, acct, "GET", "/", "", "")
		if w.Code != 200 || strings.Contains(w.Body.String(), "quality_cost_enabled") != on || strings.Contains(w.Body.String(), "max_pass_loss_pp") != on {
			t.Fatal(w.Body)
		}
		req := httptest.NewRequest("GET", "/", nil)
		req.SetPathValue("rollout", uuid.NewString())
		response := httptest.NewRecorder()
		s.TaskRollout(response, req, acct)
		if response.Code != 200 || repo.show != on || strings.Contains(response.Body.String(), "quality_cost") != on || strings.Contains(response.Body.String(), "max_pass_loss_pp") != on {
			t.Fatal(response.Body)
		}
		launch := serve(s.TaskRollout, acct, "POST", "/", "", string(body))
		preview := serve(s.PlanRollout, acct, "POST", "/", "", plan)
		if on {
			if launch.Code != 201 || !strings.Contains(launch.Body.String(), `"max_pass_loss_pp":0`) || preview.Code != 200 {
				t.Fatal(launch.Body, preview.Body)
			}
		} else if launch.Code != 400 || preview.Code != 400 {
			t.Fatal("dark input accepted")
		}
	}
	if repo.plans != 1 || repo.launches != 1 {
		t.Fatal(repo)
	}
}

func TestRolloutIndependentExtensions(t *testing.T) {
	s, store, acct, _ := newTestService(t)
	app := state.App{ID: uuid.NewString()}
	s.Host = developmentHost{testHost{store}, app}
	repo := &checkedRepo{}
	s.Rollouts = repo
	s.RolloutsEnabled = func(state.Account) bool { return true }
	planning, agents := false, false
	s.PlanningEnabled = func(state.Account) bool { return planning }
	s.AgentChecksEnabled = func(state.Account) bool { return agents }
	c := aitasks.RolloutConfig{Config: aitasks.Config{TaskType: "support", Control: uuid.NewString(), Candidate: uuid.NewString(), MinQuality: 95, MinCompletion: 80, DeadlineMinutes: 10, MaxP95MS: 1000}, Success: "resolved", Version: 1, Window: 60, Deployment: uuid.NewString(), PromptID: uuid.NewString()}
	raw, _ := json.Marshal(c)
	body := string(raw)
	plan := `{"config":` + body + `,"eligible_per_day":1000,"expected_completion_percent":90,"quality_failures":0}`
	launch := strings.TrimSuffix(body, "}") + `,"agent_receipt":"valid"}`
	get := func() string { return serve(s.TaskRollout, acct, http.MethodGet, "/", "", "").Body.String() }
	if got := get(); strings.Contains(got, "enabled") || strings.Contains(got, "agent_run") {
		t.Fatal(got)
	}
	if serve(s.PlanRollout, acct, "POST", "/", "", plan).Code != 404 || serve(s.AgentPins, acct, "POST", "/", "", body).Code != 404 || serve(s.TaskRollout, acct, "POST", "/", "", launch).Code != 400 {
		t.Fatal("dark extensions")
	}
	planning = true
	if got := get(); !strings.Contains(got, "planner_enabled") || strings.Contains(got, "agent_checks_enabled") {
		t.Fatal(got)
	}
	w := serve(s.PlanRollout, acct, "POST", "/", "", plan)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || repo.account != acct.ID || repo.app != app.ID || repo.launches != 0 {
		t.Fatal(w.Code, w.Body, repo)
	}
	if serve(s.PlanRollout, acct, "POST", "/", "", plan+"{}").Code != 400 {
		t.Fatal("trailing request")
	}
	planning, agents = false, true
	if got := get(); strings.Contains(got, "planner_enabled") || !strings.Contains(got, "agent_checks_enabled") || !strings.Contains(got, "agent_run") {
		t.Fatal(got)
	}
	if serve(s.AgentPins, acct, "POST", "/", "", body).Code != 200 {
		t.Fatal("pins")
	}
	if serve(s.TaskRollout, acct, "POST", "/", "", body).Code != 400 {
		t.Fatal("unsigned")
	}
	if serve(s.TaskRollout, acct, "POST", "/", "", strings.Replace(launch, `"valid"`, `"bad"`, 1)).Code != 409 {
		t.Fatal("mismatch")
	}
	w = serve(s.TaskRollout, acct, "POST", "/", "", launch)
	if w.Code != 201 || repo.checked != 2 || repo.launches != 0 || repo.plans != 1 || repo.pins != 1 || strings.Contains(w.Body.String(), "agent_receipt") {
		t.Fatal(w.Code, w.Body, repo)
	}
}
