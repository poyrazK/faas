package imaged

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentcode"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestAgentTestVerdict(t *testing.T) {
	c := func(state string, advisory bool) api.DeploymentAgentTest {
		return api.DeploymentAgentTest{Agent: "triage", Name: "refund", State: state, Advisory: advisory, Detail: "why"}
	}
	for name, tc := range map[string]struct {
		tests   []api.DeploymentAgentTest
		pending int
		code    string
	}{
		"no cases":                     {},
		"passed":                       {tests: []api.DeploymentAgentTest{c(api.AgentTestPassed, false)}},
		"running":                      {tests: []api.DeploymentAgentTest{c(api.AgentTestPassed, false), c(api.AgentTestRunning, false)}, pending: 1},
		"advisory never holds":         {tests: []api.DeploymentAgentTest{c(api.AgentTestPending, true), c(api.AgentTestFailed, true)}},
		"a failure decides at once":    {tests: []api.DeploymentAgentTest{c(api.AgentTestFailed, false), c(api.AgentTestPending, false)}, pending: 1, code: api.CodeAgentTestsFailed},
		"unavailable waits for others": {tests: []api.DeploymentAgentTest{c(api.AgentTestUnavailable, false), c(api.AgentTestPending, false)}, pending: 1},
		"unavailable blocks":           {tests: []api.DeploymentAgentTest{c(api.AgentTestUnavailable, false)}, code: api.CodeAgentTestsUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			pending, code, detail := agentTestVerdict(tc.tests)
			if pending != tc.pending || code != tc.code || (code != "") != (detail != "") {
				t.Fatalf("got %d %q %q", pending, code, detail)
			}
		})
	}
}

// adr: 20261223120000 §6 — a release waits while an image is built and fails
// on one that cannot be used.
func TestAgentImageVerdict(t *testing.T) {
	c := func(state agentstore.ImageState) agentstore.DeploymentImage {
		return agentstore.DeploymentImage{Agent: "triage", State: state, Error: "exit 1"}
	}
	for name, tc := range map[string]struct {
		images   []agentstore.DeploymentImage
		building int
		failure  string
	}{
		"no images":        {},
		"ready":            {images: []agentstore.DeploymentImage{c(agentstore.ImageReady)}},
		"building":         {images: []agentstore.DeploymentImage{c(agentstore.ImageReady), c(agentstore.ImageBuilding)}, building: 1},
		"failed":           {images: []agentstore.DeploymentImage{c(agentstore.ImageBuilding), c(agentstore.ImageFailed)}, building: 1, failure: "triage: exit 1"},
		"no longer stored": {images: []agentstore.DeploymentImage{c(agentstore.ImageMissing)}, failure: "deploy the source again"},
	} {
		t.Run(name, func(t *testing.T) {
			building, failure := agentImageVerdict(tc.images)
			if building != tc.building || (failure == "") != (tc.failure == "") || !strings.Contains(failure, tc.failure) {
				t.Fatalf("got %d %q", building, failure)
			}
		})
	}
}

type fakeAgentTests struct {
	AgentTestStore
	code   []agentstore.CodeSettings
	queued bool
	set    map[string]agentcode.Definition
	expose []agentstore.ExposedSecrets
}

func (f *fakeAgentTests) DeploymentExposedSecrets(context.Context, string) ([]agentstore.ExposedSecrets, error) {
	return f.expose, nil
}

func (f *fakeAgentTests) DeploymentImages(context.Context, string) ([]agentstore.DeploymentImage, error) {
	return []agentstore.DeploymentImage{{Agent: "support", State: agentstore.ImageReady}}, nil
}

func (f *fakeAgentTests) DeploymentCode(context.Context, string) ([]agentstore.CodeSettings, error) {
	return f.code, nil
}

func (f *fakeAgentTests) QueueReleaseTests(context.Context, string) ([]api.DeploymentAgentTest, error) {
	f.queued = true
	return nil, nil
}

func (f *fakeAgentTests) SetImageDefinition(_ context.Context, appID string, d agentcode.Definition) error {
	f.set = map[string]agentcode.Definition{appID: d}
	return nil
}

// adr: 20261226200000 §3 — the cases of an agent in code are known only once
// its settings are read.
func TestGateWaitsForAgentSettings(t *testing.T) {
	store := &fakeAgentTests{code: []agentstore.CodeSettings{{Agent: "support"}}}
	h := (&Handler{}).WithAgentTests(store)
	dep := state.Deployment{ID: "dep", Status: state.DeploySnapshotting}
	stop, err := h.gateAgentTests(context.Background(), dep)
	var deferred *db.DeferredNotificationError
	if !stop || !errors.As(err, &deferred) || store.queued {
		t.Fatalf("stop %v, %v, queued %v", stop, err, store.queued)
	}
	store.code = nil
	if stop, err = h.gateAgentTests(context.Background(), dep); stop || err != nil || !store.queued {
		t.Fatalf("stop %v, %v, queued %v", stop, err, store.queued)
	}
	if got := refusedAgentCode([]agentstore.CodeSettings{{Agent: "a"}, {Agent: "b", Error: "agents.b: ram_mb"}}); got != "agents.b: ram_mb" {
		t.Fatalf("refused %q", got)
	}
}

// adr: 20261226200000 §6 — the deploy says which secrets the agents' code gets,
// once its agents are ready.
func TestGateNamesExposedSecrets(t *testing.T) {
	logs := state.NewMemStore()
	store := &fakeAgentTests{expose: []agentstore.ExposedSecrets{{Agent: "support", Secrets: []string{"DATABASE_URL (payments/DB)", "KEY (payments/KEY)"}}}}
	h := (&Handler{store: logs}).WithAgentTests(store)
	if stop, err := h.gateAgentTests(context.Background(), state.Deployment{ID: "dep", Status: state.DeploySnapshotting}); stop || err != nil {
		t.Fatalf("stop %v, %v", stop, err)
	}
	rows, _, err := logs.ListDeploymentLogs(context.Background(), "dep", 0, 10)
	if err != nil || len(rows) != 1 || rows[0].Line != "[image] agent support: its code can read these secrets: DATABASE_URL (payments/DB), KEY (payments/KEY)\n" {
		t.Fatalf("log %+v, %v", rows, err)
	}
}

func TestReadAgentDefinition(t *testing.T) {
	store := &fakeAgentTests{}
	h := (&Handler{}).WithAgentTests(store)
	dir := t.TempDir()
	if err := h.readAgentDefinition(context.Background(), "app", dir); err != nil || store.set != nil {
		t.Fatalf("an image of a Dockerfile: %v, %v", store.set, err)
	}
	for path, body := range map[string]string{agentcode.DefinitionPath: "{}", agentcode.BundlePath: "code"} {
		name := filepath.Join(dir, path)
		if err := errors.Join(os.MkdirAll(filepath.Dir(name), 0o755), os.WriteFile(name, []byte(body), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.readAgentDefinition(context.Background(), "app", dir); err != nil || store.set["app"].JSON != "{}" {
		t.Fatalf("definition %+v, %v", store.set, err)
	}
}
