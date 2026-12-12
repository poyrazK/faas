package journeys

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"gopkg.in/yaml.v3"
)

// TestCustomerOperationStarterPatches applies the Operations journey's
// patches to the starters in this checkout, so a starter change that breaks
// them fails here rather than on production.
func TestCustomerOperationStarterPatches(t *testing.T) {
	for _, kind := range []customerOperationKind{
		{name: "http", template: "customer-operation-export"},
		{name: "workflow", template: "customer-operation-workflow-export"},
		{name: "job", template: "customer-operation-job-export", job: true},
	} {
		t.Run(kind.name, func(t *testing.T) {
			dir := t.TempDir()
			copyStarter(t, filepath.Join("..", "..", "cmd", "gregale", "templates", kind.template), dir)
			useRegistrySDK(t, dir)
			patchCustomerOperationStarter(t, dir, kind, "6f1c2a4e-0b8d-4c3a-9e5f-2d7b1a0c9e84", "e2ej-ops-job", boundedJob(kind))

			var manifest struct {
				Workflows  []api.WorkflowSpec `yaml:"workflows"`
				Operations []struct {
					Name           string              `yaml:"name"`
					Job            string              `yaml:"job"`
					Path           string              `yaml:"path"`
					ProgressStages []string            `yaml:"progress_stages"`
					CompletionHook string              `yaml:"completion_webhook_id"`
					Limits         api.OperationLimits `yaml:"limits"`
				} `yaml:"operations"`
			}
			raw := readStarter(t, dir, "gregale.yaml")
			if err := yaml.Unmarshal([]byte(raw), &manifest); err != nil {
				t.Fatalf("patched manifest: %v\n%s", err, raw)
			}
			ops := manifest.Operations
			if len(ops) != 2 || ops[0].Name != "customer-export" || ops[1].Name != "customer-export-bounded" ||
				ops[0].Path != "/exports" || ops[1].Path != "/exports/bounded" ||
				ops[0].CompletionHook == "" || ops[1].CompletionHook != ops[0].CompletionHook ||
				ops[0].Limits.DeadlineSeconds != 0 || (ops[1].Limits.DeadlineSeconds == 60) == kind.job ||
				!slices.Equal(ops[0].ProgressStages, ops[1].ProgressStages) {
				t.Fatalf("patched operations = %+v", ops)
			}
			if kind.job && (ops[0].Job != "e2ej-ops-job" || ops[1].Job != "e2ej-ops-job-b") {
				t.Fatalf("job operations name %q/%q, want the journey's job", ops[0].Job, ops[1].Job)
			}
			if kind.name == "workflow" {
				if len(manifest.Workflows) != 1 {
					t.Fatalf("workflows = %+v", manifest.Workflows)
				}
				if _, err := api.ValidateWorkflowDAG(manifest.Workflows[0], api.PlanPro); err != nil {
					t.Fatalf("patched workflow: %v", err)
				}
				var steps []string
				for _, step := range manifest.Workflows[0].Steps {
					steps = append(steps, step.Name)
				}
				if !slices.Equal(steps, ops[0].ProgressStages) {
					t.Fatalf("workflow steps %v, progress stages %v", steps, ops[0].ProgressStages)
				}
			}
			server := readStarter(t, dir, "server.mjs")
			if !strings.Contains(server, customerOperationHookPath) {
				t.Fatal("server.mjs does not accept the completion webhook")
			}
			handler := server
			if kind.name == "http" {
				handler = readStarter(t, dir, "export.mjs")
			}
			if !kind.job && !strings.Contains(handler, "count === 99") {
				t.Fatal("the starter's handler does not hold")
			}
			if !strings.Contains(readStarter(t, dir, "package.json"), `"@gregale/sdk-node": "`+customerOperationsSDK+`"`) {
				t.Fatal("package.json does not install the published SDK")
			}
		})
	}
	if !strings.Contains(customerOperationJobSource, "count === 99") {
		t.Fatal("the journey Job does not hold")
	}
}

func boundedJob(kind customerOperationKind) string {
	if kind.job {
		return "e2ej-ops-job-b"
	}
	return ""
}

func copyStarter(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), raw, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func readStarter(t *testing.T, dir, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
