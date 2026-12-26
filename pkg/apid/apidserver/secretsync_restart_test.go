// adr: 20261223170000
package apidserver_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// A synced group value restarts an app where it serves. After the first
// production release that is the production scope, also while a pinned old
// revision still runs in default.
func TestSecretSyncRestartFollowsTheProductionRelease(t *testing.T) {
	srv, store, acct, project, app := apidserver.NewProjectLifecycleFixture(t)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	manifest := app.Manifest
	manifest.RevisionPinTTLSeconds = 3600
	app, err := store.UpdateApp(ctx, app.ID, state.UpdateAppParams{Manifest: &manifest})
	must(err)
	group, err := store.CreateSecretGroup(ctx, state.SecretGroup{AccountID: acct.ID, Name: "shared"}, 10)
	must(err)
	_, _, err = store.LinkSecretGroup(ctx, "shared", state.SecretGroupLink{AccountID: acct.ID,
		Target: state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetApp, AppID: app.ID, Scope: api.DefaultEnvScope}}, 10)
	must(err)
	for _, scope := range []string{api.DefaultEnvScope, "production"} {
		deployment := createRollbackContractDeployment(t, store, app, scope, false)
		instance, err := store.CreateInstance(ctx, app.ID, deployment.ID, string(state.StateColdBooting), 256, state.DefaultLocalNodeName, uuid.NewString())
		must(err)
		must(store.UpdateInstanceState(ctx, instance.ID, string(state.StateRunning)))
		if scope == "production" {
			_, err = store.PublishProjectReleaseSet(ctx, acct.ID, project.ID, "production", 1800, []state.ProjectReleaseMember{{AppID: app.ID, DeploymentID: deployment.ID}})
			must(err)
		}
	}
	time.Sleep(5 * time.Millisecond)
	identity, err := agekey.GenerateClassicIdentity()
	must(err)
	_, err = store.SetSecretGroupValue(ctx, "shared", state.SecretGroupValue{AccountID: acct.ID, Key: "TOKEN", Ciphertext: []byte("sealed"),
		Kid: identity.Recipient().String(), ValueHash: "v1"}, 10)
	must(err)

	notifier := &apidserver.RuntimeConfigRestartNotifier{}
	*srv.Notif() = notifier
	must(srv.RestartSecretSyncTargetForTest(ctx, acct, state.SecretSync{AccountID: acct.ID, TargetKind: state.SecretSyncTargetSecretGroup, SecretGroupID: group.ID}))
	var payload struct {
		AppID string `json:"app_id"`
		Scope string `json:"scope"`
	}
	if err := json.Unmarshal([]byte(*notifier.Payload()), &payload); err != nil || payload.AppID != app.ID || payload.Scope != "production" {
		t.Fatalf("restart payload = %q (%v), want app %s in production", *notifier.Payload(), err, app.ID)
	}
}
