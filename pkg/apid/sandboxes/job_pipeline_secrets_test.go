// adr: 20261223224611
package sandboxes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// secretPipeline is a pipeline that a push to main started, whose only stage has
// a secret that its trigger allows.
type secretPipeline struct {
	*sourcedPipelineFixture
	trigger      api.SandboxJobTrigger
	triggerErr   error
	repositoryID int64
	branch       *branchFixture
	vault        *triggerSecretVault
}

func (s *secretPipeline) SandboxJobTriggerSource(_ context.Context, owner, name string) (api.SandboxJobTrigger, int64, error) {
	if owner != account || name != "ci" {
		return api.SandboxJobTrigger{}, 0, agentstore.ErrNotFound
	}
	return s.trigger, s.repositoryID, s.triggerErr
}

func newSecretPipeline(t *testing.T) (*stepFixture, *secretPipeline) {
	t.Helper()
	f, sourced, branch := newSourcedPipeline(t)
	s := &secretPipeline{sourcedPipelineFixture: sourced, branch: branch, vault: &triggerSecretVault{}, repositoryID: 42,
		trigger: api.SandboxJobTrigger{Repository: "acme/app", Workflow: "ci", PushBranches: []string{"main"}, SkipPullRequests: true, AllowSecrets: true,
			Schedule: &api.SandboxJobSchedule{Cron: "0 3 * * *", Branch: "main"}}}
	s.source.Number, s.source.Branch, s.source.Event = 0, "main", agentstore.SandboxJobEventPush
	s.source.Definition, s.source.RepositoryID, branch.head = "ci", 42, s.source.HeadSHA
	s.spec.Steps[0].Changes = nil
	s.def.Spec.Secrets = []api.SandboxJobSecretRef{{Env: "DEPLOY_TOKEN", Reference: "web/ci/DEPLOY_TOKEN"}}
	f.h.Jobs, f.h.JobTriggerSecrets = s, true
	f.h.JobSecrets = &sandboxes.SandboxJobSecretService{Enabled: true, Vault: s.vault, Environments: triggerSecretEnvironments{},
		Authorize: func(*http.Request) *api.Problem {
			t.Error("the worker asked for a credential")
			return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Refused", "secrets:read required")
		}}
	return f, s
}

// ended returns the error code the stage ended with, or an empty string.
func (s *secretPipeline) ended(t *testing.T) string {
	t.Helper()
	if s.event == nil {
		return ""
	}
	var got api.WorkflowSandboxResult
	if err := json.Unmarshal(s.event.Payload, &got); err != nil {
		t.Fatal(err)
	}
	return got.ErrorCode
}

func TestStageSecretsReachNamedBranches(t *testing.T) {
	for _, event := range []string{agentstore.SandboxJobEventPush, agentstore.SandboxJobEventSchedule} {
		f, s := newSecretPipeline(t)
		s.source.Event = event
		if err := f.h.ProcessWorkflowStage(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := s.job.Request; len(got.SecretBindings) != 1 || got.SecretBindings[0].BindingID != "b-deploy" || got.Ref != s.source.HeadSHA {
			t.Fatalf("%s: stage ended %q, job %+v", event, s.ended(t), got)
		}
	}
}

func TestStageSecretsAreRefused(t *testing.T) {
	const refused = "sandbox_secrets_not_allowed"
	for name, tc := range map[string]struct {
		edit func(*stepFixture, *secretPipeline)
		want string
		// atStart refuses the pipeline before it has a plan.
		atStart bool
	}{
		"started by hand":        {func(_ *stepFixture, s *secretPipeline) { s.source = nil }, refused, true},
		"not allowed":            {func(_ *stepFixture, s *secretPipeline) { s.trigger.AllowSecrets = false }, refused, true},
		"switched off":           {func(f *stepFixture, _ *secretPipeline) { f.h.JobTriggerSecrets = false }, refused, true},
		"pull requests on again": {func(_ *stepFixture, s *secretPipeline) { s.trigger.SkipPullRequests = false }, refused, true},
		"a pull request": {func(_ *stepFixture, s *secretPipeline) {
			s.source.Number, s.source.Branch, s.source.Event = 5, "", agentstore.SandboxJobEventPullRequest
		}, refused, true},
		"trigger removed":      {func(_ *stepFixture, s *secretPipeline) { s.triggerErr = agentstore.ErrSandboxJobTriggerNotFound }, "sandbox_trigger_removed", true},
		"trigger runs another": {func(_ *stepFixture, s *secretPipeline) { s.trigger.Workflow = "other" }, "sandbox_trigger_removed", true},
		"trigger's repository": {func(_ *stepFixture, s *secretPipeline) { s.repositoryID = 43 }, "sandbox_trigger_removed", true},
		"a pinned commit":      {func(_ *stepFixture, s *secretPipeline) { s.def.Spec.Workflow.Ref = strings.Repeat("d", 40) }, "sandbox_preflight_failed", true},
		"revoked secret":       {func(_ *stepFixture, s *secretPipeline) { s.vault.revoked = true }, api.CodeSandboxJobSecretUnavailable, true},
		"branch not named":     {func(_ *stepFixture, s *secretPipeline) { s.trigger.PushBranches = []string{"next"} }, "sandbox_trigger_removed", false},
		"a newer commit":       {func(_ *stepFixture, s *secretPipeline) { s.branch.head = strings.Repeat("d", 40) }, "sandbox_commit_superseded", false},
		"a newer commit, schedule": {func(_ *stepFixture, s *secretPipeline) {
			s.source.Event, s.branch.head = agentstore.SandboxJobEventSchedule, strings.Repeat("d", 40)
		}, "sandbox_commit_superseded", false},
		"branch deleted": {func(f *stepFixture, _ *secretPipeline) {
			f.h.PipelineHead = func(context.Context, ci.GitHubBinding, string) (string, bool, error) { return "", false, nil }
		}, "sandbox_branch_deleted", false},
	} {
		t.Run(name, func(t *testing.T) {
			f, s := newSecretPipeline(t)
			tc.edit(f, s)
			if err := f.h.ProcessWorkflowStage(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := s.ended(t); got != tc.want || len(f.store.sessions) != 0 || (s.plan == nil) != tc.atStart {
				t.Fatalf("stage ended %q with %d sessions and plan %t, want %q", got, len(f.store.sessions), s.plan != nil, tc.want)
			}
		})
	}
}

// Earlier stages take time, so a stage with secrets asks again when it starts.
func TestStageSecretsAreCheckedAgainAtTheStage(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*secretPipeline)
		want string
	}{
		"still allowed":     {func(*secretPipeline) {}, ""},
		"consent withdrawn": {func(s *secretPipeline) { s.trigger.AllowSecrets = false }, "sandbox_secrets_not_allowed"},
		"trigger removed":   {func(s *secretPipeline) { s.triggerErr = agentstore.ErrSandboxJobTriggerNotFound }, "sandbox_trigger_removed"},
		"run ended":         {func(s *secretPipeline) { s.err = agentstore.ErrSandboxPipelineSourceGone }, "sandbox_trigger_removed"},
		"revoked secret":    {func(s *secretPipeline) { s.vault.revoked = true }, api.CodeSandboxJobSecretUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			f, s := newSecretPipeline(t)
			head := f.h.PipelineHead
			f.h.PipelineHead = func(context.Context, ci.GitHubBinding, string) (string, bool, error) {
				return "", false, ci.ErrGitHubUnavailable
			}
			if err := f.h.ProcessWorkflowStage(t.Context()); err == nil || s.event != nil || s.plan == nil || len(f.store.sessions) != 0 {
				t.Fatalf("an unreadable GitHub gave %v, event %+v, plan %t", err, s.event, s.plan != nil)
			}
			f.h.PipelineHead = head
			tc.edit(s)
			if err := f.h.ProcessWorkflowStage(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := s.ended(t); got != tc.want || (len(s.job.Request.SecretBindings) == 1) != (tc.want == "") {
				t.Fatalf("stage ended %q with bindings %+v", got, s.job.Request.SecretBindings)
			}
		})
	}
}

func TestPipelineCheckWithStageSecrets(t *testing.T) {
	f, s := newSecretPipeline(t)
	allowed := true
	f.h.JobSecrets.Authorize = func(*http.Request) *api.Problem {
		if allowed {
			return nil
		}
		return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Refused", "secrets:read required")
	}
	check := func() error {
		_, err := f.client.CheckSandboxPipeline(t.Context(), api.SandboxPipelineCheckRequest{AppID: s.stage.AppID, Workflow: s.spec})
		return err
	}
	if err := check(); err != nil {
		t.Fatalf("a check that may read the secrets: %v", err)
	}
	allowed = false
	if check() == nil {
		t.Fatal("a check without access to the secrets passed")
	}
	allowed = true

	// Whoever saves the next stage needs no right to read secrets.
	next := api.SandboxJobDefinition{SandboxJobDefinitionRef: api.SandboxJobDefinitionRef{Name: "next", Revision: 1}, Spec: api.CreateSandboxJobRequest{
		Command: []string{"env"}, Workflow: &api.SandboxJobWorkflowBinding{AppID: s.stage.AppID, Artifact: "dist"}}}
	s.defs = map[string]api.SandboxJobDefinition{"next": next}
	s.def.Spec.Artifacts = []string{"dist"}
	s.spec.Steps = append(s.spec.Steps, api.WorkflowStepSpec{Name: "next", DependsOn: []string{"verify"}, Sandbox: &api.WorkflowSandboxStep{Definition: "next"}})
	if err := check(); err == nil || !strings.Contains(err.Error(), "files of a stage with secrets") {
		t.Fatalf("a stage read the files of one with secrets: %v", err)
	}
	s.def.Spec.Secrets = nil
	if err := check(); err != nil {
		t.Fatalf("the same stages without secrets: %v", err)
	}
	s.def.Spec.Secrets, s.spec.Steps, f.h.JobTriggerSecrets = []api.SandboxJobSecretRef{{Env: "DEPLOY_TOKEN", Reference: "web/ci/DEPLOY_TOKEN"}}, s.spec.Steps[:1], false
	if check() == nil {
		t.Fatal("a check passed with the feature off")
	}
}

func TestSavingAStageWithSecretsNeedsTheSwitch(t *testing.T) {
	f, _, _, _ := newDeployTest(t)
	f.h.JobSecrets.Authorize = func(*http.Request) *api.Problem { return nil }
	spec := api.CreateSandboxJobRequest{Command: []string{"deploy"}, Secrets: slices.Clone(f.s.defs[0].Spec.Secrets),
		Workflow: &api.SandboxJobWorkflowBinding{AppID: "0a095ba6-8793-476e-b0b2-9fb3dac80e34", Repository: "acme/api", Ref: "main"}}
	f.h.JobTriggerSecrets = false
	if _, err := f.client.PutSandboxJobDefinition(t.Context(), "deploy", spec); err == nil || !strings.Contains(err.Error(), "pipeline stages") {
		t.Fatalf("saved with the feature off: %v", err)
	}
}

func TestStageSecretsVerdict(t *testing.T) {
	for code, want := range map[string]string{
		"sandbox_secrets_not_allowed":       "finish action_required definition_secrets",
		"sandbox_commit_superseded":         "finish cancelled superseded",
		"sandbox_branch_deleted":            "finish cancelled branch_deleted",
		"sandbox_trigger_removed":           "finish cancelled trigger_removed",
		api.CodeSandboxJobSecretUnavailable: "finish failure " + api.CodeSandboxJobSecretUnavailable,
	} {
		f, s, _ := newPipelineRunTest(t)
		f.s.run.State, f.s.run.WorkflowRunID = agentstore.SandboxJobPullRequestRunning, pipelineRun
		s.progress = &agentstore.SandboxPipelineProgress{Status: state.WorkflowRunStatusFailed,
			Stages: []agentstore.SandboxPipelineProgressStage{{Status: "failed", Result: &api.WorkflowSandboxResult{ErrorCode: code}}}}
		f.step(t, want)
	}
}
