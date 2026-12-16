package buildimagepins_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/buildimagepins"
	"github.com/onebox-faas/faas/pkg/state"
)

type fakeStore struct {
	apps  []state.App
	live  map[string]string // app id -> live deployment id
	built map[string]string // app id -> latest built deployment id
}

type builtStore struct{ fakeStore }

func (f builtStore) LatestBuiltDeploymentForScope(_ context.Context, appID, _ string) (state.Deployment, error) {
	if id, ok := f.built[appID]; ok {
		return state.Deployment{ID: id, AppID: appID, Status: state.DeployBuilt}, nil
	}
	return state.Deployment{}, state.ErrNotFound
}

func (builtStore) ListReplacedBuiltDeployments(context.Context, time.Time, int) ([]state.ReplacedBuiltDeployment, error) {
	return nil, nil
}

func (builtStore) RetireBuiltDeployment(context.Context, string) (bool, error) { return false, nil }

func (builtStore) BuildImagePinned(context.Context, string) (bool, error) { return false, nil }

func (f fakeStore) ListApps(context.Context, string) ([]state.App, error) { return f.apps, nil }

func (f fakeStore) LiveDeploymentForScope(_ context.Context, appID, _ string) (state.Deployment, error) {
	if id, ok := f.live[appID]; ok {
		return state.Deployment{ID: id, AppID: appID}, nil
	}
	return state.Deployment{}, state.ErrNotFound
}

func reader(services ...string) state.App {
	options := &api.DockerfileBuildOptions{}
	for _, s := range services {
		options.Contexts = append(options.Contexts, api.DockerfileBuildContext{Name: s, Service: s})
	}
	return state.App{ID: "app-web", WorkloadName: "web", ProjectID: "p1", Manifest: state.AppManifest{DockerfileBuild: options}}
}

// adr: 20261209221722 — a service context pins the deployment the apply
// queued for that service, else the service's live deployment.
func TestPins(t *testing.T) {
	ctx := context.Background()
	base := state.App{ID: "app-base", WorkloadName: "base", ProjectID: "p1"}
	tools := state.App{ID: "app-tools", WorkloadName: "tools", ProjectID: "p1"}
	other := state.App{ID: "app-other", WorkloadName: "tools", ProjectID: "p2"}
	store := fakeStore{apps: []state.App{base, tools, other}, live: map[string]string{"app-tools": "dep-tools", "app-other": "dep-other"}}

	p := buildimagepins.New(store, "acct", "p1", "", []state.App{base, reader("base", "tools")})
	p.Record(base, "dep-base")
	pins, refusal, err := p.Pins(ctx, reader("base", "tools"))
	if err != nil || refusal != "" {
		t.Fatalf("Pins = %q, %v", refusal, err)
	}
	want := []state.DeploymentDependencyPin{
		{Service: "base", AppID: "app-base", DeploymentID: "dep-base", Kind: state.DependencyPinImage},
		{Service: "tools", AppID: "app-tools", DeploymentID: "dep-tools", Kind: state.DependencyPinImage},
	}
	if len(pins) != 2 || pins[0] != want[0] || pins[1] != want[1] {
		t.Fatalf("pins = %+v", pins)
	}

	// Selected but not queued: the dependency failed earlier in the apply.
	p = buildimagepins.New(store, "acct", "p1", "", []state.App{base})
	if _, refusal, _ := p.Pins(ctx, reader("base")); !strings.Contains(refusal, "did not queue a build") {
		t.Fatalf("refusal = %q", refusal)
	}
	// Unchanged and never deployed here.
	if _, refusal, _ := p.Pins(ctx, reader("nope")); !strings.Contains(refusal, "no live or built deployment") {
		t.Fatalf("refusal = %q", refusal)
	}
	// A build without service contexts has no pins.
	if pins, refusal, err := p.Pins(ctx, state.App{}); pins != nil || refusal != "" || err != nil {
		t.Fatalf("plain build: %v %q %v", pins, refusal, err)
	}
}

// adr: 20261209221722 amendment 2 — an unchanged base image nothing runs pins
// its latest built deployment.
func TestPinsBuilt(t *testing.T) {
	ctx := context.Background()
	base := state.App{ID: "app-base", WorkloadName: "base", ProjectID: "p1"}
	store := builtStore{fakeStore{apps: []state.App{base}, built: map[string]string{"app-base": "dep-built"}}}
	pins, refusal, err := buildimagepins.New(store, "acct", "p1", "", nil).Pins(ctx, reader("base"))
	if err != nil || refusal != "" || len(pins) != 1 || pins[0].DeploymentID != "dep-built" {
		t.Fatalf("Pins = %+v %q %v", pins, refusal, err)
	}
	// A store without built deployments refuses as before.
	if _, refusal, _ := buildimagepins.New(store.fakeStore, "acct", "p1", "", nil).Pins(ctx, reader("base")); refusal == "" {
		t.Fatal("pinned without a live or built deployment")
	}
}
