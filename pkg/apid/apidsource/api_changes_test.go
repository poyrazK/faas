package apidsource

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20270101120000
func TestEnqueueChecksAPIChanges(t *testing.T) {
	ctx, store := context.Background(), state.NewMemStore()
	app := mustSeedApp(t, store)
	const v1 = `{"openapi":"3.1.0","paths":{"/a":{"get":{"responses":{"200":{"description":"ok"}}}},"/b":{"get":{"responses":{"200":{"description":"ok"}}}}}}`
	const v2 = `{"openapi":"3.1.0","paths":{"/a":{"get":{"responses":{"200":{"description":"ok"}}}}}}`
	deploy := func(doc string, accept bool) (string, error) {
		t.Helper()
		path := stageMigrations(t, map[string]string{"openapi.json": doc})
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		res, err := Enqueue(ctx, store, &recordingNotifier{}, EnqueueParams{AppID: app.ID, Kind: state.DeploymentKindTarball, SourcePath: path,
			SourceBytes: info.Size(), LogSpool: t.TempDir(), Log: quietLogger(), AcceptAPIChanges: accept})
		if err != nil {
			return "", err
		}
		if err := store.MarkDeploymentLive(ctx, res.DeploymentID); err != nil {
			t.Fatal(err)
		}
		return res.DeploymentID, nil
	}
	want := func(id, status string, accepted bool) {
		t.Helper()
		got, err := store.DeploymentAPIChanges(ctx, id)
		if err != nil || got.Status != status || got.Accepted != accepted {
			t.Fatalf("check = %+v, %v; want %s", got, err, status)
		}
	}
	manifest := app.Manifest
	manifest.APIChangeCheck = api.APIChangePolicyBlock
	if _, err := store.UpdateApp(ctx, app.ID, state.UpdateAppParams{Manifest: &manifest}); err != nil {
		t.Fatal(err)
	}
	// The seeded app's own release, if any, had no document.
	first, err := deploy(v1, false)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.DeploymentAPIDocument(ctx, first); err != nil || string(got) != v1 {
		t.Fatalf("document = %s, %v", got, err)
	}
	same, err := deploy(v1, false)
	if err != nil {
		t.Fatal(err)
	}
	want(same, api.APIChangesClear, false)
	before, _ := store.ListDeploymentsForApp(ctx, app.ID, 0, 0)
	var problem *api.Problem
	if _, err := deploy(v2, false); !errors.As(err, &problem) || problem.Code != api.CodeAPIChanges {
		t.Fatalf("blocked = %v", err)
	}
	if after, _ := store.ListDeploymentsForApp(ctx, app.ID, 0, 0); len(after) != len(before) {
		t.Fatal("a refused deploy left a deployment")
	}
	accepted, err := deploy(v2, true)
	if err != nil {
		t.Fatal(err)
	}
	want(accepted, api.APIChangesBreaking, true)
	unreadable, err := deploy("not OpenAPI", false)
	if err != nil {
		t.Fatalf("an unreadable document stops the deploy: %v", err)
	}
	want(unreadable, api.APIChangesUnavailable, false)
}
