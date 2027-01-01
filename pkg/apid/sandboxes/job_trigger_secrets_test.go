// adr: 20261223224611
package sandboxes_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type triggerSecretVault struct {
	jobSecretVault
	revoked bool
}

func (v *triggerSecretVault) FindSandboxJobSecret(_ context.Context, owner, environment, key string) (string, error) {
	if v.revoked || owner != account || environment != "env-ci" || key != "DEPLOY_TOKEN" {
		return "", agentstore.ErrNotFound
	}
	return "b-deploy", nil
}

type triggerSecretEnvironments struct{}

func (triggerSecretEnvironments) ProjectBySlug(context.Context, string, string) (state.Project, error) {
	return state.Project{ID: "project"}, nil
}

func (triggerSecretEnvironments) ProjectEnvironmentBySlug(context.Context, string, string, string) (state.ProjectEnvironment, error) {
	return state.ProjectEnvironment{ID: "env-ci"}, nil
}

// newDeployTest is a push run of a definition with a secret, whose trigger
// allows it. No credential takes part, so asking for one fails the test.
func newDeployTest(t *testing.T) (*pullRequestTest, *triggerSecretVault, *string, *error) {
	t.Helper()
	f, head, headErr := newPushTest(t)
	vault := &triggerSecretVault{}
	f.h.JobTriggerSecrets = true
	f.h.JobSecrets = &sandboxes.SandboxJobSecretService{Enabled: true, Vault: vault, Environments: triggerSecretEnvironments{},
		Authorize: func(*http.Request) *api.Problem {
			t.Error("the worker asked for a credential")
			return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Refused", "secrets:read required")
		}}
	f.s.trigger.BaseBranches, f.s.trigger.SkipPullRequests, f.s.trigger.AllowSecrets = nil, true, true
	f.s.trigger.PushBranches = []string{"main"}
	f.s.trigger.Schedule = &api.SandboxJobSchedule{Cron: "0 3 * * *", Branch: "main"}
	f.s.defs[0].Spec.Secrets = []api.SandboxJobSecretRef{{Env: "DEPLOY_TOKEN", Reference: "web/ci/DEPLOY_TOKEN"}}
	return f, vault, head, headErr
}

func asPullRequest(f *pullRequestTest) {
	f.s.run.Number, f.s.run.Branch, f.s.run.Event = 5, "", agentstore.SandboxJobEventPullRequest
	f.h.JobPullRequest = func(context.Context, string, int64, string, int64) (ci.PullRequestState, error) {
		return ci.PullRequestState{Number: 5, State: "open", HeadSHA: f.s.run.HeadSHA, BaseBranch: "main", HeadRepositoryID: 42, BaseRepositoryID: 42}, nil
	}
}

func TestTriggerSecretsReachNamedBranches(t *testing.T) {
	for _, event := range []string{agentstore.SandboxJobEventPush, agentstore.SandboxJobEventSchedule} {
		f, _, _, _ := newDeployTest(t)
		f.s.run.Event = event
		f.step(t, "start")
		if got := f.jobs.job.Request.SecretBindings; len(got) != 1 || got[0].BindingID != "b-deploy" || got[0].Env != "DEPLOY_TOKEN" {
			t.Fatalf("%s: secret bindings %+v", event, got)
		}
	}
}

func TestTriggerSecretsAreRefused(t *testing.T) {
	const refused = "finish action_required definition_secrets"
	for name, tc := range map[string]struct {
		edit func(*pullRequestTest, *triggerSecretVault, *string, *error)
		want string
	}{
		"not allowed": {func(f *pullRequestTest, _ *triggerSecretVault, _ *string, _ *error) { f.s.trigger.AllowSecrets = false }, refused},
		"switched off": {func(f *pullRequestTest, _ *triggerSecretVault, _ *string, _ *error) {
			f.h.JobTriggerSecrets = false
		}, refused},
		// An older release that replaces the trigger leaves allow_secrets as it was.
		"pull requests on again": {func(f *pullRequestTest, _ *triggerSecretVault, _ *string, _ *error) {
			f.s.trigger.SkipPullRequests = false
		}, refused},
		"a pull request": {func(f *pullRequestTest, _ *triggerSecretVault, _ *string, _ *error) {
			asPullRequest(f)
		}, "finish cancelled " + agentstore.SandboxJobPullRequestBaseBranch},
		"a pull request, with pull requests on again": {func(f *pullRequestTest, _ *triggerSecretVault, _ *string, _ *error) {
			asPullRequest(f)
			f.s.trigger.SkipPullRequests = false
		}, refused},
		"registry credentials": {func(f *pullRequestTest, _ *triggerSecretVault, _ *string, _ *error) {
			f.s.defs[0].Spec.RegistryCredentials = &api.SandboxRegistryCredentials{}
		}, refused},
		"branch not named": {func(f *pullRequestTest, _ *triggerSecretVault, _ *string, _ *error) {
			f.s.trigger.PushBranches = []string{"release"}
		}, "finish cancelled trigger_removed"},
		"older commit": {func(_ *pullRequestTest, _ *triggerSecretVault, head *string, _ *error) {
			*head = strings.Repeat("b", 40)
		}, "finish cancelled superseded"},
		"older commit on a schedule": {func(f *pullRequestTest, _ *triggerSecretVault, head *string, _ *error) {
			f.s.run.Event, *head = agentstore.SandboxJobEventSchedule, strings.Repeat("b", 40)
		}, "finish cancelled superseded"},
		"revoked secret": {func(_ *pullRequestTest, v *triggerSecretVault, _ *string, _ *error) { v.revoked = true },
			"finish failure " + api.CodeSandboxJobSecretUnavailable},
		"unreadable GitHub on a schedule": {func(f *pullRequestTest, _ *triggerSecretVault, _ *string, err *error) {
			f.s.run.Event, *err = agentstore.SandboxJobEventSchedule, errors.New("GitHub is down")
		}, "delay 5s github_unavailable"},
	} {
		t.Run(name, func(t *testing.T) {
			f, vault, head, headErr := newDeployTest(t)
			tc.edit(f, vault, head, headErr)
			f.step(t, tc.want)
			if f.jobs.job.ID != "" {
				t.Fatalf("a job started: %+v", f.jobs.job.Request)
			}
		})
	}
}

// Without secrets a schedule still tests the commit it found when it was due.
func TestScheduleWithoutSecretsKeepsItsCommit(t *testing.T) {
	f, _, head, _ := newDeployTest(t)
	f.s.run.Event, f.s.trigger.AllowSecrets, f.s.defs[0].Spec.Secrets = agentstore.SandboxJobEventSchedule, false, nil
	*head = strings.Repeat("b", 40)
	f.step(t, "start")
}

func TestSettingTriggerSecretsNeedsAccess(t *testing.T) {
	f, _, _, _ := newDeployTest(t)
	f.h.TriggerRepository = func(_ context.Context, _ state.Account, req api.SandboxCheckoutRequest) (api.SandboxCheckoutRequest, int64, *api.Problem) {
		return api.SandboxCheckoutRequest{Repository: req.Repository, InstallationID: 7}, 42, nil
	}
	trigger := api.SandboxJobTrigger{Repository: "acme/api", PushBranches: []string{"main"}, SkipPullRequests: true, AllowSecrets: true}
	allowed := false
	f.h.JobSecrets.Authorize = func(*http.Request) *api.Problem {
		if allowed {
			return nil
		}
		return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Refused", "secrets:read required")
	}
	put := func(want int) {
		t.Helper()
		f.s.trigger = nil
		_, err := f.client.PutSandboxJobTrigger(t.Context(), "ci", trigger)
		status := 0
		var remote *api.APIError
		if errors.As(err, &remote) {
			status = remote.Problem.Status
		}
		if status != want || (err == nil) != (want == 0) || (f.s.trigger != nil) != (want == 0) {
			t.Fatalf("set: %v, stored %+v, want status %d", err, f.s.trigger, want)
		}
	}
	put(http.StatusForbidden)
	allowed = true
	put(0)
	if !f.s.trigger.AllowSecrets {
		t.Fatal("the consent was not stored")
	}
	trigger.AllowSecrets = false
	put(http.StatusBadRequest) // The definition has a secret.
	trigger.AllowSecrets, f.h.JobTriggerSecrets = true, false
	put(http.StatusUnprocessableEntity)
}
