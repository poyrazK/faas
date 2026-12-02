package apidserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

type projectCaptureStore struct {
	state.Store // teststorecheck:allow project apply type-asserts the optional capture staging store
	state.CommitChangesStore
	intents map[string]json.RawMessage
}

func (s *projectCaptureStore) StageCommitChangesDeployment(_ context.Context, _, _, deployment string, desired json.RawMessage, _ bool) (bool, error) {
	s.intents[deployment] = desired
	return false, nil
}

func (*projectCaptureStore) ClaimCommitChangesDeployments(context.Context) ([]state.CommitChangesDeploymentIntent, error) {
	return nil, nil
}

func (*projectCaptureStore) ReconcileCommitChangesDeployment(context.Context, string) error {
	return nil
}

func TestProjectApplyStagesWorkloadPostgresChanges(t *testing.T) {
	s, base, acct, key := projectSecretsTestServer(t, api.ScopesAdminOnly)
	resp := projectSecretsRequest(t, s, key, "/v1/projects", "", nil)
	if resp.Code != http.StatusOK {
		t.Fatalf("initial apply = %d %s", resp.Code, resp.Body.String())
	}
	var first api.ApplyResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	apps, err := base.MemStore.AppsForProject(t.Context(), acct.ID, first.ProjectID)
	if err != nil || len(apps) == 0 {
		t.Fatalf("project apps = %+v, err = %v", apps, err)
	}
	app := apps[0]
	manifest := app.Manifest
	manifest.ExecutionMode = api.ExecutionModeWorker
	app, err = base.MemStore.UpdateApp(t.Context(), app.ID, state.UpdateAppParams{Manifest: &manifest})
	if err != nil {
		t.Fatal(err)
	}
	store := &projectCaptureStore{Store: s.store, intents: make(map[string]json.RawMessage)}
	s.store = store
	s.EnablePlatformFlagForAll(platformflags.PostgresChanges)

	root := t.TempDir()
	dir := filepath.Join(root, app.RootDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM alpine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := "queue_bindings:\n  - {name: orders, queue_name: orders}\npostgres_changes:\n  connection_url_env: ORDERS_DB\n  queue_name: orders\n  feeds: [{name: orders, table: public.orders, columns: [id]}]\n"
	if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte(spec), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, noTriggers := range []bool{false, true} {
		result := s.applyBuildsForAddedChangedOrdered(t.Context(), httptest.NewRequest("POST", "/v1/projects", nil),
			acct, state.Project{ID: first.ProjectID}, root, []reposcan.Workload{{Name: app.WorkloadName}},
			nil, nil, []state.App{app}, "production", "", noTriggers, nil)
		if len(result) != 1 || result[0].Error != "" || result[0].DeploymentID == "" {
			t.Fatalf("enqueue = %+v", result)
		}
		desired, staged := store.intents[result[0].DeploymentID]
		if staged == noTriggers {
			t.Fatalf("staged = %t with noTriggers = %t", staged, noTriggers)
		}
		if staged {
			var got deploymentPostgresChanges
			if err := json.Unmarshal(desired, &got); err != nil || got.PutPostgresChangesRequest == nil || got.QueueName != "orders" ||
				len(got.Feeds) != 1 || got.QueueBindings == nil || len(*got.QueueBindings) != 1 ||
				(*got.QueueBindings)[0].QueueName != "orders" || got.OwnerEnv != "ORDERS_DB" {
				t.Fatalf("staged intent = %s, err = %v", desired, err)
			}
			if install := result[0].PostgresChanges; install == nil || install.OwnerEnv != "ORDERS_DB" || install.Request.QueueName != "orders" {
				t.Fatalf("project owner install = %+v", install)
			}
		} else if result[0].PostgresChanges != nil {
			t.Fatal("no-triggers returned an owner install step")
		}
	}
}
