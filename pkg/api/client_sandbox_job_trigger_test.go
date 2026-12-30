package api

import (
	"fmt"
	"strings"
	"testing"
)

func TestSandboxJobTriggerValidate(t *testing.T) {
	many := make([]string, SandboxJobTriggerBranchesMax+1)
	for i := range many {
		many[i] = fmt.Sprintf("release-%d", i)
	}
	for _, tc := range []struct {
		name    string
		trigger SandboxJobTrigger
		ok      bool
	}{
		{"every base branch", SandboxJobTrigger{Repository: "acme/api"}, true},
		{"named branches", SandboxJobTrigger{Repository: "acme/api", InstallationID: 7, BaseBranches: []string{"main", "release/1.x"}}, true},
		{"most branches", SandboxJobTrigger{Repository: "acme/api", BaseBranches: many[1:]}, true},
		{"too many branches", SandboxJobTrigger{Repository: "acme/api", BaseBranches: many}, false},
		{"no repository", SandboxJobTrigger{}, false},
		{"bad installation", SandboxJobTrigger{Repository: "acme/api", InstallationID: -1}, false},
		{"empty branch", SandboxJobTrigger{Repository: "acme/api", BaseBranches: []string{""}}, false},
		{"wildcard", SandboxJobTrigger{Repository: "acme/api", BaseBranches: []string{"release/*"}}, false},
		{"full ref", SandboxJobTrigger{Repository: "acme/api", BaseBranches: []string{"refs/heads/main"}}, false},
		{"space", SandboxJobTrigger{Repository: "acme/api", BaseBranches: []string{"my branch"}}, false},
		{"repeated", SandboxJobTrigger{Repository: "acme/api", BaseBranches: []string{"main", "main"}}, false},
		{"long branch", SandboxJobTrigger{Repository: "acme/api", BaseBranches: []string{strings.Repeat("a", SandboxJobTriggerBranchMaxBytes+1)}}, false},
		{"pushes too", SandboxJobTrigger{Repository: "acme/api", BaseBranches: []string{"main"}, PushBranches: []string{"main", "release/1.x"}}, true},
		{"only pushes", SandboxJobTrigger{Repository: "acme/api", PushBranches: []string{"main"}, SkipPullRequests: true}, true},
		{"paths", SandboxJobTrigger{Repository: "acme/api", Changes: &SandboxChanges{Include: []string{"web/**"}, Exclude: []string{"**/*.md"}}}, true},
		{"paths on pushes", SandboxJobTrigger{Repository: "acme/api", PushBranches: []string{"main"}, SkipPullRequests: true, Changes: &SandboxChanges{Exclude: []string{"docs/**"}}}, true},
		{"merge result", SandboxJobTrigger{Repository: "acme/api", PushBranches: []string{"main"}, MergeResult: true}, true},
		{"merge result without pull requests", SandboxJobTrigger{Repository: "acme/api", PushBranches: []string{"main"}, SkipPullRequests: true, MergeResult: true}, false},
		{"merge result with a workflow", SandboxJobTrigger{Repository: "acme/api", Workflow: "ci", MergeResult: true}, false},
		{"no failure email", SandboxJobTrigger{Repository: "acme/api", PushBranches: []string{"main"}, SkipFailureEmail: true}, true},
		{"secrets on a push branch", SandboxJobTrigger{Repository: "acme/api", PushBranches: []string{"main"}, SkipPullRequests: true, AllowSecrets: true}, true},
		{"secrets on pull requests", SandboxJobTrigger{Repository: "acme/api", PushBranches: []string{"main"}, AllowSecrets: true}, false},
		{"secrets in a pipeline", SandboxJobTrigger{Repository: "acme/api", PushBranches: []string{"main"}, SkipPullRequests: true, AllowSecrets: true, Workflow: "ci"}, false},
		{"no failure email for pull requests", SandboxJobTrigger{Repository: "acme/api", SkipFailureEmail: true}, false},
		{"no paths", SandboxJobTrigger{Repository: "acme/api", Changes: &SandboxChanges{}}, false},
		{"bad path", SandboxJobTrigger{Repository: "acme/api", Changes: &SandboxChanges{Include: []string{"/web"}}}, false},
		{"paths on a schedule alone", SandboxJobTrigger{Repository: "acme/api", SkipPullRequests: true, Schedule: &SandboxJobSchedule{Cron: "0 3 * * *", Branch: "main"},
			Changes: &SandboxChanges{Include: []string{"web/**"}}}, false},
		{"paths with a workflow", SandboxJobTrigger{Repository: "acme/api", Workflow: "ci", Changes: &SandboxChanges{Include: []string{"web/**"}}}, false},
		{"nothing", SandboxJobTrigger{Repository: "acme/api", SkipPullRequests: true}, false},
		{"base branch without pull requests", SandboxJobTrigger{Repository: "acme/api", BaseBranches: []string{"main"}, PushBranches: []string{"main"}, SkipPullRequests: true}, false},
		{"push wildcard", SandboxJobTrigger{Repository: "acme/api", PushBranches: []string{"*"}}, false},
		{"too many push branches", SandboxJobTrigger{Repository: "acme/api", PushBranches: many}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if prob := tc.trigger.Validate(); (prob == nil) != tc.ok {
				t.Fatalf("Validate() = %v, want ok %v", prob, tc.ok)
			}
		})
	}
}

func TestSandboxJobDefinitionValidateTrigger(t *testing.T) {
	plain := CreateSandboxJobRequest{Command: []string{"make", "test"}}
	if prob := plain.ValidateTrigger(false); prob != nil {
		t.Fatalf("plain definition refused: %v", prob)
	}
	secret := plain
	secret.Secrets = []SandboxJobSecretRef{{Env: "TOKEN", Reference: "web/production/TOKEN"}}
	registry := plain
	registry.RegistryCredentials = &SandboxRegistryCredentials{}
	for name, spec := range map[string]CreateSandboxJobRequest{"secrets": secret, "registry credentials": registry} {
		if spec.ValidateTrigger(false) == nil {
			t.Fatalf("a definition with %s may run on pull requests", name)
		}
	}
	if secret.ValidateTrigger(true) != nil || registry.ValidateTrigger(true) == nil {
		t.Fatal("allow_secrets must admit secrets and nothing else")
	}
}

func TestSandboxJobTriggerWorkflow(t *testing.T) {
	trigger := SandboxJobTrigger{Repository: "acme/api", Workflow: "release"}
	if prob := trigger.Validate(); prob != nil {
		t.Fatal(prob)
	}
	for _, name := range []string{" release", "a\nb", strings.Repeat("x", StoredWorkflowNameMaxBytes+1)} {
		if (SandboxJobTrigger{Repository: "acme/api", Workflow: name}).Validate() == nil {
			t.Errorf("accepted workflow %q", name)
		}
	}
	trigger.Matrix = SandboxJobMatrix{"NODE": {"20"}}
	if trigger.Validate() == nil {
		t.Error("accepted a workflow with a matrix")
	}
	binding := &SandboxJobWorkflowBinding{Repository: "ACME/api"}
	if prob := (CreateSandboxJobRequest{Workflow: binding}).ValidateTriggerWorkflow("acme/api"); prob != nil {
		t.Error(prob)
	}
	if (CreateSandboxJobRequest{}).ValidateTriggerWorkflow("acme/api") == nil || (CreateSandboxJobRequest{Workflow: binding}).ValidateTriggerWorkflow("acme/web") == nil {
		t.Error("accepted a definition not bound to the repository")
	}
}
