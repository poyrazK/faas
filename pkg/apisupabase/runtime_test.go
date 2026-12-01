package apisupabase

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

type bindingRuntimeFixture struct {
	parent state.App
	live   []state.Deployment
	values map[string]state.RuntimeAppValuesSnapshot
}

func (m *bindingRuntimeFixture) AppBySlug(context.Context, string) (state.App, error) {
	return m.parent, nil
}
func (m *bindingRuntimeFixture) LiveDeployments(context.Context, string) ([]state.Deployment, error) {
	return m.live, nil
}
func (m *bindingRuntimeFixture) DeploymentByID(_ context.Context, id string) (state.Deployment, error) {
	for _, d := range m.live {
		if d.ID == id {
			return d, nil
		}
	}
	return state.Deployment{}, state.ErrNotFound
}
func (m *bindingRuntimeFixture) RuntimeAppValuesForDeployment(_ context.Context, _, _, deploymentID string) (state.RuntimeAppValuesSnapshot, error) {
	return m.values[deploymentID], nil
}

func TestProductionRefUsesExactServingProjection(t *testing.T) {
	prod, other := strings.Repeat("p", 20), strings.Repeat("s", 20)
	app := state.App{ID: "parent", AccountID: "account", Slug: "parent"}
	row := func(ref string) state.AppEnv {
		return state.AppEnv{Key: productionKey, Value: "https://" + ref + ".supabase.co"}
	}
	current := state.RuntimeAppValuesSnapshot{RuntimeAppEnvSnapshot: state.RuntimeAppEnvSnapshot{
		AppID: app.ID, AccountID: app.AccountID, DeploymentID: "serving", Scope: "production",
		Values: []state.AppEnv{row(prod)},
	}}
	fixture := &bindingRuntimeFixture{
		parent: app, live: []state.Deployment{
			{ID: "older", AppID: app.ID, Scope: "default", Status: state.DeployLive},
			{ID: "serving", AppID: app.ID, Scope: "production", Status: state.DeployLive, TrafficPercent: 100},
		}, values: map[string]state.RuntimeAppValuesSnapshot{"serving": current},
	}
	assert := func(want string, wantErr error) {
		t.Helper()
		ref, err := ProductionRef(t.Context(), fixture, app)
		if ref != want || !errors.Is(err, wantErr) {
			t.Fatalf("ref %q, err %v; want %q, %v", ref, err, want, wantErr)
		}
	}
	assert(prod, nil)
	// No legacy-default fallback if the real serving snapshot has no URL.
	empty := current
	empty.Values = nil
	fixture.values["serving"] = empty
	assert("", ErrProductionUnproven)
	sealed := current
	sealed.SecretGrants.OverrideEnvSecrets = json.RawMessage(`{"SUPABASE_URL":"secretref:current"}`)
	fixture.values["serving"] = sealed
	assert("", ErrProductionUnproven)
	fixture.live = append(fixture.live, state.Deployment{ID: "canary", AppID: app.ID, Scope: "production", Status: state.DeployLive, TrafficPercent: 5})
	canary := current
	canary.DeploymentID = "canary"
	canary.Values = []state.AppEnv{row(other)}
	fixture.values["serving"], fixture.values["canary"] = current, canary
	assert("", ErrProductionUnproven)
}

func TestPreviewBindingBecomesStaleWhenProductionMoves(t *testing.T) {
	prod, stage := strings.Repeat("p", 20), strings.Repeat("s", 20)
	parent := state.App{ID: "parent", AccountID: "account", Slug: "parent"}
	expires := time.Now().Add(time.Hour)
	preview := state.App{ID: "preview", AccountID: parent.AccountID, PreviewOfSlug: parent.Slug, PreviewPrNumber: 42,
		PreviewPrState: state.PreviewPrStateOpen, PreviewExpiresAt: &expires}
	body, err := json.Marshal(Target{ProjectRef: stage, ProductionRef: prod, PublishableKey: "sb_publishable_" + strings.Repeat("a", 25), PRNumber: 42})
	if err != nil {
		t.Fatal(err)
	}
	binding := state.RuntimeAppValuesSnapshot{RuntimeAppEnvSnapshot: state.RuntimeAppEnvSnapshot{
		Values: []state.AppEnv{{Key: BindingKey, Value: string(body)}},
	}}
	fixture := &bindingRuntimeFixture{parent: parent, live: []state.Deployment{
		{ID: "serving", AppID: parent.ID, Scope: "default", Status: state.DeployLive, TrafficPercent: 100},
	}, values: make(map[string]state.RuntimeAppValuesSnapshot)}
	setRef := func(ref string) {
		fixture.values["serving"] = state.RuntimeAppValuesSnapshot{
			RuntimeAppEnvSnapshot: state.RuntimeAppEnvSnapshot{AppID: parent.ID, AccountID: parent.AccountID, DeploymentID: "serving",
				Values: []state.AppEnv{{Key: productionKey, Value: "https://" + ref + ".supabase.co"}}},
		}
	}
	setRef(prod)
	if err := CheckBinding(t.Context(), fixture, preview, binding); err != nil {
		t.Fatal(err)
	}
	setRef(stage)
	if err := CheckBinding(t.Context(), fixture, preview, binding); !errors.Is(err, ErrStaleBinding) {
		t.Fatalf("stale binding got %v", err)
	}
	if err := CheckBinding(t.Context(), fixture, preview, state.RuntimeAppValuesSnapshot{}); err != nil {
		t.Fatalf("unbound preview was affected: %v", err)
	}
}
