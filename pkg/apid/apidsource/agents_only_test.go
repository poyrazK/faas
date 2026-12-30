// adr: 20261223120000
package apidsource

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
)

func agentsOnlyFixture(t *testing.T) (*state.MemStore, *recordingNotifier, EnqueueParams) {
	t.Helper()
	store := state.NewMemStore()
	app, err := store.SettleAgentsOnlyApp(t.Context(), mustSeedApp(t, store).ID, true)
	if err != nil {
		t.Fatal(err)
	}
	source, size := stageSource(t, t.TempDir())
	return store, &recordingNotifier{}, EnqueueParams{AppID: app.ID, Kind: state.DeploymentKindTarball, SourcePath: source, SourceBytes: size,
		AgentVersions: json.RawMessage(`{"triage":3}`), LogSpool: t.TempDir(), Log: quietLogger(), ActorVia: "cli"}
}

// §9 — a release of agents only is handed to schedd with no build row and no
// published source.
func TestAgentsOnlyEnqueueSkipsTheBuild(t *testing.T) {
	store, notifier, p := agentsOnlyFixture(t)
	result, err := Enqueue(t.Context(), store, notifier, p)
	if err != nil || result.DeploymentID == "" || result.BuildID != "" {
		t.Fatalf("enqueue = %+v, %v", result, err)
	}
	dep, err := store.DeploymentByID(t.Context(), result.DeploymentID)
	if err != nil || dep.Status != state.DeploySnapshotting || dep.SourceSHA256 == "" || string(dep.AgentVersions) != `{"triage":3}` {
		t.Fatalf("deployment = %+v, %v", dep, err)
	}
	var stage state.StageState
	if err := json.Unmarshal(dep.StageState, &stage); err != nil || stage.Current != state.StageSnapshotPrepare || stage.CurrentStartedAt == nil {
		t.Fatalf("stage = %+v, %v; prime recovery needs a started snapshot_prepare", stage, err)
	}
	if _, err := store.BuildByDeployment(t.Context(), dep.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("agents release queued a build: %v", err)
	}
	if len(notifier.calls) != 1 || notifier.calls[0].channel != db.NotifySnapshotPrime {
		t.Fatalf("notifications = %+v", notifier.calls)
	}
}

// A redelivered push resumes the same release instead of making another.
func TestAgentsOnlyEnqueueReplaysADelivery(t *testing.T) {
	store, notifier, p := agentsOnlyFixture(t)
	p.Kind, p.DeliveryID = state.DeploymentKindGitHub, "delivery-1"
	first, err := Enqueue(t.Context(), store, notifier, p)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Enqueue(t.Context(), store, notifier, p)
	if err != nil || second.DeploymentID != first.DeploymentID {
		t.Fatalf("replay = %+v, %v; want %s", second, err, first.DeploymentID)
	}
}

func TestAgentsOnlyEnqueueRefusals(t *testing.T) {
	for name, change := range map[string]func(*EnqueueParams){
		"image":  func(p *EnqueueParams) { p.ImageRef = "docker.io/library/nginx:1.27" },
		"canary": func(p *EnqueueParams) { p.CanaryPreset, p.CanaryTotalSteps = "fast", 3 },
		"retry":  func(p *EnqueueParams) { p.RetryOf = "11111111-1111-1111-1111-111111111111" },
	} {
		t.Run(name, func(t *testing.T) {
			store, notifier, p := agentsOnlyFixture(t)
			change(&p)
			var problem *api.Problem
			if _, err := Enqueue(t.Context(), store, notifier, p); !errors.As(err, &problem) || problem.Code != api.CodeSourceInvalid {
				t.Fatalf("error = %v, want %s", err, api.CodeSourceInvalid)
			}
			if len(notifier.calls) != 0 {
				t.Fatalf("refused release notified: %+v", notifier.calls)
			}
		})
	}
}
