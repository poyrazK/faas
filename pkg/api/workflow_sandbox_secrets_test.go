// adr: 20261223224611
package api

import "testing"

// A stage with secrets runs only files its own checkout brings.
func TestWorkflowDefinitionWithSecrets(t *testing.T) {
	const app, snapshot = "0a095ba6-8793-476e-b0b2-9fb3dac80e34", "1a095ba6-8793-476e-b0b2-9fb3dac80e34"
	for name, tc := range map[string]struct {
		binding SandboxJobWorkflowBinding
		ok      bool
	}{
		"repository":       {SandboxJobWorkflowBinding{AppID: app, Repository: "acme/api", Ref: "main"}, true},
		"artifact":         {SandboxJobWorkflowBinding{AppID: app, Artifact: "dist"}, false},
		"snapshot":         {SandboxJobWorkflowBinding{AppID: app, SnapshotID: snapshot}, false},
		"previous outputs": {SandboxJobWorkflowBinding{AppID: app, Repository: "acme/api", Ref: "main", PreviousOutputs: true}, false},
	} {
		spec := CreateSandboxJobRequest{Command: []string{"deploy"}, Workflow: &tc.binding}
		if prob := spec.ValidateDefinition(); prob != nil {
			t.Errorf("%s without secrets: %v", name, prob)
		}
		spec.Secrets = []SandboxJobSecretRef{{Env: "DEPLOY_TOKEN", Reference: "web/ci/DEPLOY_TOKEN"}}
		if prob := spec.ValidateDefinition(); (prob == nil) != tc.ok {
			t.Errorf("%s with secrets: %v", name, prob)
		}
	}
}
