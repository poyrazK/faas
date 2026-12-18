// adr: 20261206162856 — one-click starters deploy from the console.
package main

import (
	"slices"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale/templates"
)

// The console deploys a one-click starter by uploading its archive, with
// none of the CLI's per-template handling: no secrets file, no bucket or
// database attach, no `mcp server deploy`, no --no-require-authn. So a
// one-click starter must need none of it, and a function starter must carry
// exactly the runtime and handler `gregale deploy --template` forces.
func TestOneClickStartersNeedNoSetup(t *testing.T) {
	names := templates.OneClickNames()
	if len(names) == 0 {
		t.Fatal("no one-click starters")
	}
	listed := templates.ListedNames()
	for _, name := range names {
		deploy, _ := templates.OneClickDeploy(name)
		if !slices.Contains(listed, name) {
			t.Errorf("%s is one-click but not in the listed catalog", name)
		}
		if name == templates.PrivateNode || name == "data-api" || templates.CategoryFor(name) == "operations" {
			t.Errorf("%s has its own deploy command and cannot be one-click", name)
		}
		if err := validateTemplateSecrets(name, nil); err != nil {
			t.Errorf("%s needs secrets before its first start: %v", name, err)
		}
		if len(templateRequiredSecrets[name]) > 0 || templateRequiredBindings[name] != "" || templateRequiredBuckets[name] != "" {
			t.Errorf("%s needs setup before its first start", name)
		}
		if templatesDeployAsMCP[name] || templatesPublicOnPurpose[name] {
			t.Errorf("%s deploys with a special command or auth setting", name)
		}
		runtime, handler, function := templateFunctionConfig(name)
		if function != deploy.Function() || runtime != deploy.Runtime || handler != deploy.Handler {
			t.Errorf("%s one-click = %+v, CLI forces function=%v runtime=%q handler=%q", name, deploy, function, runtime, handler)
		}
	}
}
