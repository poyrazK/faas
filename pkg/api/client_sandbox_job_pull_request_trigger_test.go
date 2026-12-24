package api

import (
	"fmt"
	"strings"
	"testing"
)

func TestSandboxJobPullRequestTriggerValidate(t *testing.T) {
	many := make([]string, SandboxJobTriggerBaseBranchesMax+1)
	for i := range many {
		many[i] = fmt.Sprintf("release-%d", i)
	}
	for _, tc := range []struct {
		name    string
		trigger SandboxJobPullRequestTrigger
		ok      bool
	}{
		{"every base branch", SandboxJobPullRequestTrigger{Repository: "acme/api"}, true},
		{"named branches", SandboxJobPullRequestTrigger{Repository: "acme/api", InstallationID: 7, BaseBranches: []string{"main", "release/1.x"}}, true},
		{"most branches", SandboxJobPullRequestTrigger{Repository: "acme/api", BaseBranches: many[1:]}, true},
		{"too many branches", SandboxJobPullRequestTrigger{Repository: "acme/api", BaseBranches: many}, false},
		{"no repository", SandboxJobPullRequestTrigger{}, false},
		{"bad installation", SandboxJobPullRequestTrigger{Repository: "acme/api", InstallationID: -1}, false},
		{"empty branch", SandboxJobPullRequestTrigger{Repository: "acme/api", BaseBranches: []string{""}}, false},
		{"wildcard", SandboxJobPullRequestTrigger{Repository: "acme/api", BaseBranches: []string{"release/*"}}, false},
		{"full ref", SandboxJobPullRequestTrigger{Repository: "acme/api", BaseBranches: []string{"refs/heads/main"}}, false},
		{"space", SandboxJobPullRequestTrigger{Repository: "acme/api", BaseBranches: []string{"my branch"}}, false},
		{"repeated", SandboxJobPullRequestTrigger{Repository: "acme/api", BaseBranches: []string{"main", "main"}}, false},
		{"long branch", SandboxJobPullRequestTrigger{Repository: "acme/api", BaseBranches: []string{strings.Repeat("a", SandboxJobTriggerBranchMaxBytes+1)}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if prob := tc.trigger.Validate(); (prob == nil) != tc.ok {
				t.Fatalf("Validate() = %v, want ok %v", prob, tc.ok)
			}
		})
	}
}

func TestSandboxJobDefinitionValidatePullRequestTrigger(t *testing.T) {
	plain := CreateSandboxJobRequest{Command: []string{"make", "test"}}
	if prob := plain.ValidatePullRequestTrigger(); prob != nil {
		t.Fatalf("plain definition refused: %v", prob)
	}
	secret := plain
	secret.Secrets = []SandboxJobSecretRef{{Env: "TOKEN", Reference: "web/production/TOKEN"}}
	registry := plain
	registry.RegistryCredentials = &SandboxRegistryCredentials{}
	for name, spec := range map[string]CreateSandboxJobRequest{"secrets": secret, "registry credentials": registry} {
		if spec.ValidatePullRequestTrigger() == nil {
			t.Fatalf("a definition with %s may run on pull requests", name)
		}
	}
}
