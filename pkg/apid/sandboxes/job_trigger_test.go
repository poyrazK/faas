package sandboxes_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type triggerFixture struct {
	*definitionFixture
	trigger      *api.SandboxJobTrigger
	repositoryID int64
	full         bool
}

func (s *triggerFixture) SandboxJobTrigger(ctx context.Context, owner, name string) (api.SandboxJobTrigger, error) {
	if _, err := s.SandboxJobDefinition(ctx, owner, name, 0); err != nil {
		return api.SandboxJobTrigger{}, err
	}
	if s.trigger == nil {
		return api.SandboxJobTrigger{}, agentstore.ErrSandboxJobTriggerNotFound
	}
	return *s.trigger, nil
}

func (s *triggerFixture) PutSandboxJobTrigger(_ context.Context, _, _ string, repositoryID int64, t api.SandboxJobTrigger, _ int) error {
	if s.full {
		return agentstore.ErrSandboxJobTriggerLimit
	}
	s.trigger, s.repositoryID = &t, repositoryID
	return nil
}

func (s *triggerFixture) DeleteSandboxJobTrigger(context.Context, string, string) error {
	if s.trigger == nil {
		return agentstore.ErrSandboxJobTriggerNotFound
	}
	s.trigger = nil
	return nil
}

func TestSandboxJobTrigger(t *testing.T) {
	ctx := t.Context()
	f := newStepFixture(t)
	s := &triggerFixture{definitionFixture: &definitionFixture{sandboxJobFixtureStore: f.jobs}}
	f.h.Jobs = s
	f.h.JobPullRequests = true
	githubID := int64(0)
	f.h.TriggerRepository = func(_ context.Context, _ state.Account, req api.SandboxCheckoutRequest) (api.SandboxCheckoutRequest, int64, *api.Problem) {
		if req.Repository != "ACME/api" {
			return req, 0, api.NewProblem(403, api.CodeGitHubRepoNotAccessible, "Repository not accessible", "no installation reads it")
		}
		return api.SandboxCheckoutRequest{Repository: "acme/api", InstallationID: 7}, githubID, nil
	}
	c := f.client
	refused := func(what string, err error, status int, code string) {
		t.Helper()
		var remote *api.APIError
		if !errors.As(err, &remote) || remote.Problem.Status != status || remote.Problem.Code != code {
			t.Fatalf("%s: got %v, want %d %s", what, err, status, code)
		}
	}
	put := func(name string, trigger api.SandboxJobTrigger) error {
		_, err := c.PutSandboxJobTrigger(ctx, name, trigger)
		return err
	}
	trigger := api.SandboxJobTrigger{Repository: "ACME/api", BaseBranches: []string{"main"}}

	refused("no definition", put("ci", trigger), 404, api.CodeSandboxJobDefinitionNotFound)
	if _, err := c.PutSandboxJobDefinition(ctx, "ci", api.CreateSandboxJobRequest{Command: []string{"make", "test"}}); err != nil {
		t.Fatal(err)
	}
	_, err := c.GetSandboxJobTrigger(ctx, "ci")
	refused("read before save", err, 404, api.CodeSandboxJobTriggerNotFound)
	refused("unreadable repository", put("ci", api.SandboxJobTrigger{Repository: "acme/private"}), 403, api.CodeGitHubRepoNotAccessible)

	// Without GitHub's ID a renamed repository would stop matching.
	refused("no repository ID", put("ci", trigger), 503, api.CodeSourceRefUnavailable)
	if s.trigger != nil {
		t.Fatal("a trigger without a repository ID was stored")
	}
	githubID = 42
	want := api.SandboxJobTrigger{Repository: "acme/api", InstallationID: 7, BaseBranches: []string{"main"}}
	saved, err := c.PutSandboxJobTrigger(ctx, "ci", trigger)
	if err != nil || !reflect.DeepEqual(saved, api.SandboxJobTriggerResult{SandboxJobTrigger: want}) || s.repositoryID != githubID {
		t.Fatalf("saved %+v (repository ID %d) %v, want %+v", saved, s.repositoryID, err, want)
	}
	s.full = true
	refused("at the limit", put("ci", trigger), 403, api.CodeAgentLimit)
	s.full = false

	// The server fills in the timezone and the next run.
	f.h.Now = func() time.Time { return time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC) }
	scheduled := trigger
	scheduled.Schedule = &api.SandboxJobSchedule{Cron: "0 3 * * *", Branch: "main", LastError: "missed"}
	saved, err = c.PutSandboxJobTrigger(ctx, "ci", scheduled)
	if got := saved.Schedule; err != nil || got == nil || got.Timezone != "UTC" || got.LastError != "" || !got.NextRunAt.Equal(time.Date(2026, 12, 26, 3, 0, 0, 0, time.UTC)) {
		t.Fatalf("saved schedule %+v %v", saved.Schedule, err)
	}
	if err := put("ci", trigger); err != nil {
		t.Fatal(err)
	}

	// Switched off, a saved trigger can still be read and removed.
	f.h.JobPullRequests = false
	refused("switched off", put("ci", trigger), 422, api.CodeSandboxUnsupported)
	if got, err := c.GetSandboxJobTrigger(ctx, "ci"); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("read %+v %v, want %+v", got, err, want)
	}
	if err := c.DeleteSandboxJobTrigger(ctx, "ci"); err != nil {
		t.Fatal(err)
	}
	refused("remove twice", c.DeleteSandboxJobTrigger(ctx, "ci"), 404, api.CodeSandboxJobTriggerNotFound)

	// The active revision decides; a definition with secrets is refused.
	f.h.JobPullRequests = true
	s.defs[len(s.defs)-1].Spec.Secrets = []api.SandboxJobSecretRef{{Env: "TOKEN", Reference: "web/production/TOKEN"}}
	refused("definition with secrets", put("ci", trigger), 400, api.CodeValidation)
	if s.trigger != nil {
		t.Fatal("a refused trigger was stored")
	}
}
