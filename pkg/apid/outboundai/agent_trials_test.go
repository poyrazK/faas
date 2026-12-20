package outboundai

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/agenttrial"
	"github.com/onebox-faas/faas/pkg/aitasks"
	"github.com/onebox-faas/faas/pkg/state"
)

type trialRepo struct {
	prepared, read int
	account, app   string
}

func (s *trialRepo) Prepare(_ context.Context, account, app string, r agenttrial.Request, _ agenttrial.Price) (agenttrial.Job, error) {
	s.prepared++
	s.account, s.app = account, app
	return agenttrial.Job{Plan: agenttrial.Plan{Request: r}}, nil
}
func (s *trialRepo) Read(_ context.Context, account, app, _ string, _ agenttrial.Price) (agenttrial.Job, error) {
	s.read++
	s.account, s.app = account, app
	return agenttrial.Job{}, nil
}

func TestAgentTrialAccess(t *testing.T) {
	s, mem, acct, _ := newTestService(t)
	app := state.App{ID: uuid.NewString()}
	s.Host = developmentHost{testHost{mem}, app}
	canaries := &checkedRepo{}
	s.Rollouts = canaries
	repo := &trialRepo{}
	s.Trials = repo
	rollout, visible, content := true, false, true
	s.RolloutsEnabled = func(state.Account) bool { return rollout }
	s.TrialsEnabled = func(state.Account) bool { return visible }
	s.ContentReadable = func(*http.Request) bool { return content }
	list := func() bool {
		return strings.Contains(serve(s.TaskRollout, acct, "GET", "/", "", "").Body.String(), "agent_trials_enabled")
	}
	req := agenttrial.Request{Config: aitasks.RolloutConfig{Config: aitasks.Config{TaskType: "support", Control: uuid.NewString(), Candidate: uuid.NewString(), MinQuality: 90, MinCompletion: 80, MaxP95MS: 1000, DeadlineMinutes: 60}, Deployment: uuid.NewString(), PromptID: uuid.NewString(), Window: 60, Version: 1, Success: "resolved"}, Suite: agenttrial.Suite{Version: 1, Order: 42, Cents: 1200}, Budget: 100000, Seconds: 120, Repeats: 3}
	post := func(want int) {
		t.Helper()
		body, _ := json.Marshal(req)
		w := serve(s.AgentTrials, acct, "POST", "/", "", string(body))
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(w.Code, w.Body)
		}
	}
	for _, settings := range [][3]bool{{true, false, true}, {false, true, true}, {true, true, false}} {
		rollout, visible, content = settings[0], settings[1], settings[2]
		if list() || serve(s.AgentTrials, acct, "GET", "/", "", "").Code != 404 {
			t.Fatal("visible while disabled")
		}
		post(404)
	}
	if repo.prepared != 0 || repo.read != 0 {
		t.Fatal("dark trial accessed storage")
	}
	rollout, visible, content = true, true, true
	if !list() {
		t.Fatal("missing opt-in")
	}
	post(200)
	req.Repeats = 6
	post(400)
	req.Repeats = 3
	req.Budget = 0
	post(400)
	req.Budget = 100000
	req.Seconds = 601
	post(400)
	req.Seconds = 120
	req.ID = uuid.NewString()
	post(400)
	req.Quote = strings.Repeat("a", 64)
	req.Issued = 1
	post(202)
	if serve(s.AgentTrials, acct, "GET", "/", "", "").Code != 200 || repo.read != 1 || repo.prepared != 2 || repo.app != app.ID || repo.account != acct.ID || canaries.launches != 0 {
		t.Fatal(repo)
	}
}
