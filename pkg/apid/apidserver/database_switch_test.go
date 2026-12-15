// adr: 20261023181931 — a rollback may restore the database; the request, routes and guard.
package apidserver_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

type switchDrain struct{}

func (switchDrain) PreviewDrainBlockers(context.Context, string) (state.DrainPreview, error) {
	return state.DrainPreview{}, nil
}

func (switchDrain) DrainPlanForCutover(context.Context, string, string, time.Time) (state.ManagedPostgresDrainPlan, bool, error) {
	return state.ManagedPostgresDrainPlan{}, false, nil
}

// switchFixture is an app with a managed database bound for migrations and
// v1 (no release command) superseded by v2 and v3, whose release commands
// ran while v1 and v2 served: a rollback to v1 crosses v3's release, and a
// switch back to v1 also undoes v2's, the release that replaced v1
// (ADR-20261023181931 amendment, 2026-11-16).
type switchFixture struct {
	env        apidserver.SourceRefTestEnv
	slug       string
	sourceID   string
	v1, v2, v3 state.Deployment
}

func newSwitchFixture(t *testing.T, provider ...apidserver.SourceRefManagedPostgresProvider) switchFixture {
	t.Helper()
	env, _, prepare := cutoverAPIFixture(t, provider...)
	env.SetDatabaseSwitchDrain(switchDrain{})
	if !env.DatabaseSwitchWorkerConfigured() {
		t.Fatal("database switch worker not configured")
	}
	ctx := context.Background()
	store := *env.Store()
	app, err := store.AppByID(ctx, *env.AppID())
	if err != nil {
		t.Fatal(err)
	}
	bindingService := *(*env.Srv()).ManagedPostgresBindings()
	bindings, err := bindingService.List(ctx, *env.AcctID(), prepare.SourceDatabaseID)
	if err != nil {
		t.Fatal(err)
	}
	migrationIndex := slices.IndexFunc(bindings, func(binding managedpostgres.Binding) bool {
		return binding.Access == managedpostgres.CredentialMigration
	})
	if migrationIndex < 0 {
		t.Fatal("fixture has no migration binding")
	}
	migration := bindings[migrationIndex]
	migrationEvidence := state.ReleasePostgresBindings{migration.EnvironmentKey: {
		DatabaseID: prepare.SourceDatabaseID, DatabaseName: "orders", BindingID: migration.ID,
		Access: string(migration.Access), CredentialGeneration: migration.CredentialGeneration,
	}}
	deploy := func(command []string) state.Deployment {
		t.Helper()
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
			ImageDigest: "sha256:switch" + time.Now().Format("150405.000000000"), Status: state.DeploySnapshotting, ReleaseCommand: command})
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []state.DeploymentStatus{state.DeployBuilding, state.DeployImaging, state.DeploySnapshotting} {
			if err := store.UpdateDeploymentStatus(ctx, d.ID, s, ""); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.SetDeploymentRootfs(ctx, d.ID, "/tmp/r.ext4", "apps/"+app.Slug+"/"+d.ID+".ext4", 4096); err != nil {
			t.Fatal(err)
		}
		if len(command) > 0 {
			runRelease(state.WithReleaseTaskPostgresBindings(ctx, migrationEvidence), t, store, *env.AcctID(), app.ID, d.ID)
		}
		if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		got, err := store.DeploymentByID(ctx, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	f := switchFixture{env: env, slug: app.Slug, sourceID: prepare.SourceDatabaseID}
	f.v1 = deploy(nil)
	f.v2 = deploy([]string{"bin/migrate"})
	f.v3 = deploy([]string{"bin/migrate"})
	return f
}

func (f switchFixture) do(t *testing.T, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	if method == http.MethodPost {
		return f.env.Post(t, path, body)
	}
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Authorization", "Bearer "+(*f.env.Key()))
	w := httptest.NewRecorder()
	(*f.env.H()).ServeHTTP(w, req)
	return w
}

func switchProblemCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var p api.Problem
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatalf("problem body %s: %v", w.Body.String(), err)
	}
	return p.Code
}

func TestDatabaseSwitchRollbackRecordsTheSwitchWithoutTouchingTheRelease(t *testing.T) {
	f := newSwitchFixture(t)
	rollback := "/v1/apps/" + f.slug + "/rollback"
	w := f.do(t, http.MethodPost, rollback, api.RollbackRequest{TargetDeploymentID: &f.v1.ID, RestoreDatabases: true})
	if w.Code != http.StatusConflict || switchProblemCode(t, w) != api.CodeRollbackCrossesRelease {
		t.Fatalf("unacknowledged switch = %d %s, want rollback_crosses_release", w.Code, w.Body)
	}
	w = f.do(t, http.MethodPost, rollback, api.RollbackRequest{TargetDeploymentID: &f.v1.ID, RestoreDatabases: true, AcknowledgeReleases: true})
	if w.Code != http.StatusAccepted {
		t.Fatalf("switch = %d %s, want 202", w.Code, w.Body)
	}
	var resp api.DeploymentResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.DatabaseSwitch == nil {
		t.Fatalf("response %s: %v", w.Body, err)
	}
	sw := *resp.DatabaseSwitch
	if sw.Phase != "restoring" || sw.FromDeploymentID != f.v3.ID || sw.TargetDeploymentID != f.v1.ID || sw.TargetRevision != f.v1.Revision ||
		!slices.Equal(sw.UndoneDeploymentIDs, []string{f.v2.ID, f.v3.ID}) || sw.SourceDatabaseID != f.sourceID ||
		sw.SourceDatabaseName != "orders" || sw.TargetName != "orders-before-v2" || sw.RestorePoint == "" {
		t.Fatalf("switch %+v", sw)
	}
	store := *f.env.Store()
	ctx := context.Background()
	for id, want := range map[string]state.DeploymentStatus{f.v1.ID: state.DeploySuperseded, f.v3.ID: state.DeployLive} {
		got, err := store.DeploymentByID(ctx, id)
		if err != nil || got.Status != want {
			t.Fatalf("the request changed %s to %s, want %s (%v)", id, got.Status, want, err)
		}
	}

	w = f.do(t, http.MethodPost, rollback, api.RollbackRequest{TargetDeploymentID: &f.v1.ID, RestoreDatabases: true, AcknowledgeReleases: true})
	if w.Code != http.StatusConflict || switchProblemCode(t, w) != api.CodeDatabaseSwitchInProgress {
		t.Fatalf("second switch = %d %s", w.Code, w.Body)
	}
	w = f.do(t, http.MethodGet, "/v1/apps/"+f.slug+"/database-switches", nil)
	var list api.DatabaseSwitchList
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Items) != 1 || list.Items[0].ID != sw.ID {
		t.Fatalf("list = %d %s", w.Code, w.Body)
	}
	w = f.do(t, http.MethodGet, "/v1/apps/"+f.slug+"/database-switches/"+sw.ID, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get = %d %s", w.Code, w.Body)
	}
	w = f.do(t, http.MethodPost, "/v1/apps/"+f.slug+"/database-switches/"+sw.ID+"/cancel", nil)
	var cancelled api.DatabaseSwitch
	if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &cancelled) != nil || cancelled.CancelRequestedAt == "" {
		t.Fatalf("cancel = %d %s", w.Code, w.Body)
	}
	if w = f.do(t, http.MethodGet, "/v1/apps/"+f.slug+"/database-switches/00000000-0000-4000-8000-000000000000", nil); w.Code != http.StatusNotFound {
		t.Fatalf("unknown switch = %d", w.Code)
	}
}

func TestMigrationSwitchUsesPreviewHistoryAndCancellation(t *testing.T) {
	f := newSwitchFixture(t)
	store := *f.env.Store()
	sw, err := store.CreateDatabaseSwitch(t.Context(), state.DatabaseSwitch{
		ID: uuid.NewString(), AccountID: *f.env.AcctID(), AppID: *f.env.AppID(), Scope: state.DefaultEnvScope,
		SourceDatabaseID: f.sourceID, TargetDatabaseID: uuid.NewString(), TargetName: "orders-native",
		MigrationOperationID: uuid.NewString(), FromDeploymentID: f.v3.ID, TargetDeploymentID: f.v3.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/apps/" + f.slug + "/database-switches"
	stable := f.do(t, http.MethodGet, path, nil)
	var stableList api.DatabaseSwitchList
	if stable.Code != http.StatusOK || json.Unmarshal(stable.Body.Bytes(), &stableList) != nil || len(stableList.Items) != 0 {
		t.Fatalf("stable history = %d %s", stable.Code, stable.Body)
	}
	for method, suffix := range map[string]string{http.MethodGet: "", http.MethodPost: "/cancel"} {
		w := f.do(t, method, path+"/"+sw.ID+suffix, nil)
		if w.Code != http.StatusNotFound {
			t.Fatalf("stable %s = %d %s", method, w.Code, w.Body)
		}
	}
	preview := f.do(t, http.MethodGet, path+"/migration", nil)
	var list api.MigrationDatabaseSwitchList
	if preview.Code != http.StatusOK || json.Unmarshal(preview.Body.Bytes(), &list) != nil || len(list.Items) != 1 ||
		list.Items[0].ID != sw.ID || list.Items[0].RestorePoint != "" || list.Items[0].MigrationOperationID != sw.MigrationOperationID {
		t.Fatalf("migration history = %d %s", preview.Code, preview.Body)
	}
	w := f.do(t, http.MethodGet, path+"/migration/"+sw.ID, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("migration get = %d %s", w.Code, w.Body)
	}
	w = f.do(t, http.MethodPost, path+"/migration/"+sw.ID+"/cancel", nil)
	if w.Code != http.StatusAccepted {
		t.Fatalf("migration cancel = %d %s", w.Code, w.Body)
	}
}

func TestDatabaseSwitchRollbackRefusals(t *testing.T) {
	f := newSwitchFixture(t)
	rollback := "/v1/apps/" + f.slug + "/rollback"
	current := f.v3.ID
	w := f.do(t, http.MethodPost, rollback, api.RollbackRequest{TargetDeploymentID: &f.v1.ID, RestoreDatabases: true,
		AcknowledgeReleases: true, ExpectedCurrentDeploymentID: &current})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("checked switch = %d %s, want 400", w.Code, w.Body)
	}
	// v3's release ran while v2 served, so the rollback crosses nothing, but
	// v3 replaced v2: the switch undoes v3's release (the 2026-11-16
	// amendment). Before it, the most common bad-migration rollback was
	// refused with "nothing to restore". It still needs acknowledging.
	w = f.do(t, http.MethodPost, rollback, api.RollbackRequest{TargetDeploymentID: &f.v2.ID, RestoreDatabases: true})
	if w.Code != http.StatusConflict || switchProblemCode(t, w) != api.CodeRollbackCrossesRelease {
		t.Fatalf("unacknowledged switch to the previous release = %d %s, want rollback_crosses_release", w.Code, w.Body)
	}
	w = f.do(t, http.MethodPost, rollback, api.RollbackRequest{TargetDeploymentID: &f.v2.ID, RestoreDatabases: true, AcknowledgeReleases: true})
	var resp api.DeploymentResponse
	if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.DatabaseSwitch == nil ||
		!slices.Equal(resp.DatabaseSwitch.UndoneDeploymentIDs, []string{f.v3.ID}) || resp.DatabaseSwitch.TargetName != "orders-before-v3" {
		t.Fatalf("switch to the previous release = %d %s, want 202 undoing v3", w.Code, w.Body)
	}

	plain := newReleaseHistory(t, "switch-unconfigured")
	if code, p := plain.rollback(t, api.RollbackRequest{TargetDeploymentID: &plain.v1.ID, RestoreDatabases: true, AcknowledgeReleases: true}); code != http.StatusConflict ||
		p.Code != api.CodeDatabaseSwitchUnavailable {
		t.Fatalf("switch without managed PostgreSQL = %d %+v", code, p)
	}
}

func TestDatabaseSwitchRollbackPreviewIncludesTheReplacingRelease(t *testing.T) {
	f := newSwitchFixture(t)
	appPath := "/v1/apps/" + f.slug
	pair := "?expected_current_deployment_id=" + f.v3.ID + "&target_deployment_id=" + f.v2.ID
	codeCheck := f.do(t, http.MethodGet, appPath+"/rollbacks/preflight"+pair, nil)
	var warnings []api.BindingCheckFinding
	if codeCheck.Code != http.StatusOK || json.Unmarshal(codeCheck.Body.Bytes(), &warnings) != nil ||
		slices.ContainsFunc(warnings, func(w api.BindingCheckFinding) bool { return w.Code == api.CodeRollbackCrossesRelease }) {
		t.Fatalf("code rollback preflight = %d %s, want no crossed tasks", codeCheck.Code, codeCheck.Body)
	}

	path := appPath + "/database-switches/rollback-preview" + pair
	w := f.do(t, http.MethodGet, path, nil)
	var preview api.RollbackDatabaseRestorePreview
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &preview) != nil {
		t.Fatalf("restore preview = %d %s, headers %v", w.Code, w.Body, w.Header())
	}
	if preview.CurrentDeploymentID != f.v3.ID || preview.TargetDeploymentID != f.v2.ID ||
		preview.SourceDatabase.ID != f.sourceID || preview.SourceDatabase.Name != "orders" || preview.TargetName != "orders-before-v3" ||
		len(preview.UndoneReleases) != 1 || preview.UndoneReleases[0].DeploymentID != f.v3.ID ||
		preview.UndoneReleases[0].Status != string(state.AppTaskSucceeded) {
		t.Fatalf("restore preview = %+v, want the database and only v3's release task", preview)
	}
	point, err := time.Parse(time.RFC3339, preview.RestorePoint)
	started, startedErr := time.Parse(time.RFC3339Nano, preview.UndoneReleases[0].StartedAt)
	if err != nil || startedErr != nil || !point.Before(started) || started.Sub(point) > time.Second {
		t.Fatalf("restore point = %q, want the last whole second before %q", preview.RestorePoint, preview.UndoneReleases[0].StartedAt)
	}
	w = f.do(t, http.MethodGet, appPath+"/database-switches", nil)
	var list api.DatabaseSwitchList
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Items) != 0 {
		t.Fatalf("preview recorded a database switch: %d %s", w.Code, w.Body)
	}
	store := *f.env.Store()
	live, err := store.LiveDeploymentForScope(t.Context(), *f.env.AppID(), f.v3.Scope)
	if err != nil || live.ID != f.v3.ID {
		t.Fatalf("serving deployment after preview = %q, %v", live.ID, err)
	}
	next, err := store.CreateDeployment(t.Context(), state.Deployment{
		AppID: *f.env.AppID(), Scope: f.v3.Scope, Kind: state.DeploymentKindImage,
		ImageDigest: "sha256:preview-next", Status: state.DeploySnapshotting,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(t.Context(), next.ID); err != nil {
		t.Fatal(err)
	}
	w = f.do(t, http.MethodGet, path, nil)
	if w.Code != http.StatusConflict || switchProblemCode(t, w) != "rollback_deployment_changed" {
		t.Fatalf("stale restore preview = %d %s", w.Code, w.Body)
	}
}

func TestDatabaseSwitchRollbackPreviewRequiresAMigrationBinding(t *testing.T) {
	f := newSwitchFixture(t)
	ctx, account := t.Context(), *f.env.AcctID()
	service := *(*f.env.Srv()).ManagedPostgresBindings()
	bindings, err := service.List(ctx, account, f.sourceID)
	if err != nil {
		t.Fatal(err)
	}
	migration := slices.IndexFunc(bindings, func(binding managedpostgres.Binding) bool {
		return binding.Access == managedpostgres.CredentialMigration
	})
	if migration < 0 {
		t.Fatal("fixture has no migration binding")
	}
	if _, err := service.Delete(ctx, account, bindings[migration].ID); err != nil {
		t.Fatal(err)
	}
	path := "/v1/apps/" + f.slug + "/database-switches/rollback-preview?expected_current_deployment_id=" + f.v3.ID + "&target_deployment_id=" + f.v2.ID
	w := f.do(t, http.MethodGet, path, nil)
	var problem api.Problem
	if w.Code != http.StatusConflict || json.Unmarshal(w.Body.Bytes(), &problem) != nil ||
		problem.Code != api.CodeDatabaseSwitchUnavailable || !strings.Contains(problem.Detail, "migration binding") {
		t.Fatalf("preview without a migration binding = %d %s", w.Code, w.Body)
	}
}

func TestDatabaseSwitchRollbackRejectsAReboundMigrationDatabase(t *testing.T) {
	f := newSwitchFixture(t)
	ctx, account, appID := t.Context(), *f.env.AcctID(), *f.env.AppID()
	store := *f.env.Store()
	bindings := *(*f.env.Srv()).ManagedPostgresBindings()
	items, err := bindings.List(ctx, account, f.sourceID)
	if err != nil {
		t.Fatal(err)
	}
	migrationIndex := slices.IndexFunc(items, func(binding managedpostgres.Binding) bool {
		return binding.Access == managedpostgres.CredentialMigration
	})
	if migrationIndex < 0 {
		t.Fatal("fixture has no migration binding")
	}
	migration := items[migrationIndex]
	current, err := store.CreateDeployment(ctx, state.Deployment{
		AppID: appID, Scope: f.v3.Scope, Kind: state.DeploymentKindImage, Status: state.DeploySnapshotting,
		ImageDigest: "sha256:switch-rebound", ReleaseCommand: []string{"bin/migrate"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetDeploymentRootfs(ctx, current.ID, "/tmp/r.ext4", "apps/"+f.slug+"/"+current.ID+".ext4", 4096); err != nil {
		t.Fatal(err)
	}
	runRelease(state.WithReleaseTaskPostgresBindings(ctx, state.ReleasePostgresBindings{
		migration.EnvironmentKey: {
			DatabaseID: f.sourceID, DatabaseName: "orders", BindingID: migration.ID,
			Access: string(migration.Access), CredentialGeneration: migration.CredentialGeneration,
		},
	}), t, store, account, appID, current.ID)
	if err := store.MarkDeploymentLive(ctx, current.ID); err != nil {
		t.Fatal(err)
	}

	databases := *(*f.env.Srv()).ManagedPostgres()
	source, err := databases.Get(ctx, account, f.sourceID)
	if err != nil {
		t.Fatal(err)
	}
	next, err := databases.Create(ctx, managedpostgres.CreateRequest{AccountID: account, Name: "orders-v2", Spec: source.Spec})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bindings.Delete(ctx, account, migration.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := bindings.Create(ctx, managedpostgres.CreateBindingRequest{AccountID: account, AppID: appID,
		DatabaseID: next.ID, Scope: migration.Scope, EnvironmentKey: migration.EnvironmentKey, Access: migration.Access}); err != nil {
		t.Fatal(err)
	}

	w := f.do(t, http.MethodGet, "/v1/deployments/"+current.ID+"/diff?against="+f.v3.ID, nil)
	var diff api.ReleaseDiff
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &diff) != nil || diff.Bindings == nil {
		t.Fatalf("historical diff = %d %s", w.Code, w.Body)
	}
	record := diff.Bindings.Migration
	if !record.FromKnown || !record.ToKnown || len(record.Items) != 1 {
		t.Fatalf("historical migration = %+v", record)
	}
	evidence := record.Items[0]
	if evidence.Key != migration.EnvironmentKey || evidence.Change != "unchanged" ||
		evidence.From == nil || evidence.From.DatabaseID != f.sourceID ||
		evidence.To == nil || evidence.To.DatabaseID != f.sourceID || evidence.To.DatabaseName != "orders" {
		t.Fatalf("historical migration = %+v", record)
	}

	appPath := "/v1/apps/" + f.slug
	for _, w := range []*httptest.ResponseRecorder{
		f.do(t, http.MethodGet, appPath+"/database-switches/rollback-preview?expected_current_deployment_id="+current.ID+"&target_deployment_id="+f.v3.ID, nil),
		f.do(t, http.MethodPost, appPath+"/rollback", api.RollbackRequest{TargetDeploymentID: &f.v3.ID, RestoreDatabases: true, AcknowledgeReleases: true}),
	} {
		var problem api.Problem
		if w.Code != http.StatusConflict || json.Unmarshal(w.Body.Bytes(), &problem) != nil ||
			problem.Code != "migration_database_changed" || !strings.Contains(problem.Detail, "received orders") ||
			!strings.Contains(problem.Detail, "restore source is orders-v2") {
			t.Fatalf("restore against the rebound database = %d %s", w.Code, w.Body)
		}
	}
}

func TestDatabaseSwitchRollbackChecksSchemaTaskBindings(t *testing.T) {
	for _, tc := range []struct {
		name     string
		bindings state.ReleasePostgresBindings
		code     string
	}{
		{"different database", state.ReleasePostgresBindings{"OTHER_MIGRATION_URL": {
			DatabaseID: uuid.NewString(), DatabaseName: "other", BindingID: uuid.NewString(),
			Access: "migration", CredentialGeneration: 1,
		}}, "migration_database_changed"},
		{"missing evidence", nil, api.CodeDatabaseSwitchUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSwitchFixture(t)
			ctx := t.Context()
			store := *f.env.Store()
			now := time.Now().UTC()
			tokenDigest := sha256.Sum256([]byte("test schema task attach token"))
			task, err := store.CreateAppTask(ctx, state.CreateAppTaskParams{
				AccountID: *f.env.AcctID(), AppID: *f.env.AppID(), DeploymentID: f.v3.ID,
				Kind:        state.AppTaskKindSchema,
				Command:     api.AppTaskSQLCommandFor("OTHER_MIGRATION_URL", []byte("SELECT 1")),
				Interactive: &state.AppTaskInteractive{TokenSHA256: tokenDigest[:]},
				CreatedAt:   now,
			})
			if err != nil {
				t.Fatal(err)
			}
			claimed, err := store.ClaimNextAppTask(ctx, "schedd", now, time.Minute)
			if err != nil || claimed.ID != task.ID {
				t.Fatalf("claim schema task = %+v, %v", claimed, err)
			}
			running := state.WithReleaseTaskPostgresBindings(ctx, tc.bindings)
			if _, err := store.MarkAppTaskRunning(running, task.ID, *claimed.LeaseToken, time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
			exit := 0
			if _, err := store.CompleteAppTask(ctx, state.CompleteAppTaskParams{
				ID: task.ID, LeaseToken: *claimed.LeaseToken, Status: state.AppTaskSucceeded,
				ExitCode: &exit, FinishedAt: time.Now().UTC(),
			}); err != nil {
				t.Fatal(err)
			}
			path := "/v1/apps/" + f.slug + "/database-switches/rollback-preview?expected_current_deployment_id=" + f.v3.ID + "&target_deployment_id=" + f.v2.ID
			w := f.do(t, http.MethodGet, path, nil)
			var problem api.Problem
			if w.Code != http.StatusConflict || json.Unmarshal(w.Body.Bytes(), &problem) != nil || problem.Code != tc.code {
				t.Fatalf("rollback preview = %d %s, want 409 %s", w.Code, w.Body, tc.code)
			}
		})
	}
}

// The switch's copy becomes the app's database, so it cannot take the
// restore slot (ADR-20261031123259): at the plan's database limit the
// rollback is refused before a switch is recorded.
func TestDatabaseSwitchRollbackNeedsRoomForTheCopy(t *testing.T) {
	f := newSwitchFixture(t)
	ctx := context.Background()
	service := *(*f.env.Srv()).ManagedPostgres()
	source, err := service.Get(ctx, *f.env.AcctID(), f.sourceID)
	if err != nil {
		t.Fatal(err)
	}
	// The source and the cutover fixture's restore target, plus this one,
	// fill Pro's three databases.
	if _, err := service.Create(ctx, managedpostgres.CreateRequest{AccountID: *f.env.AcctID(), Name: "invoices", Spec: source.Spec}); err != nil {
		t.Fatal(err)
	}
	appPath := "/v1/apps/" + f.slug
	for _, w := range []*httptest.ResponseRecorder{
		f.do(t, http.MethodGet, appPath+"/database-switches/rollback-preview?expected_current_deployment_id="+f.v3.ID+"&target_deployment_id="+f.v1.ID, nil),
		f.do(t, http.MethodPost, appPath+"/rollback", api.RollbackRequest{TargetDeploymentID: &f.v1.ID, RestoreDatabases: true, AcknowledgeReleases: true}),
	} {
		var p api.Problem
		if w.Code != http.StatusForbidden || json.Unmarshal(w.Body.Bytes(), &p) != nil || p.Code != "managed_postgres_quota_exceeded" ||
			p.Limit == nil || *p.Limit != 3 || p.Observed == nil || *p.Observed != 3 {
			t.Fatalf("switch at the limit = %d %s, want 403 managed_postgres_quota_exceeded with 3 of 3", w.Code, w.Body)
		}
	}
	w := f.do(t, http.MethodGet, appPath+"/database-switches", nil)
	var list api.DatabaseSwitchList
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Items) != 0 {
		t.Fatalf("a refused switch was recorded: %d %s", w.Code, w.Body)
	}
}

// completeSwitch records a completed switch from v3 back to v1 and makes v1
// live, as the worker leaves them.
func completeSwitch(t *testing.T, f switchFixture) {
	t.Helper()
	ctx := context.Background()
	store := *f.env.Store()
	now := time.Now().UTC()
	sw, err := store.CreateDatabaseSwitch(ctx, state.DatabaseSwitch{AccountID: *f.env.AcctID(), AppID: *f.env.AppID(), Scope: "default",
		FromDeploymentID: f.v3.ID, TargetDeploymentID: f.v1.ID, UndoneDeploymentIDs: []string{f.v3.ID},
		SourceDatabaseID: f.sourceID, TargetName: "orders-before-v3", RestorePoint: now.Add(-time.Minute), CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.ClaimDueDatabaseSwitches(ctx, "test", now.Add(time.Second), now.Add(time.Minute), 1)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim %v %v", claimed, err)
	}
	done := claimed[0]
	done.Phase, done.TargetDatabaseID, done.CutoverID = state.DatabaseSwitchCompleted, sw.SourceDatabaseID, sw.ID
	done.ActivatedAt, done.ReleaseSwitchedAt, done.FinishedAt = &now, &now, &now
	if _, err := store.SaveDatabaseSwitch(ctx, done, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PrepareDeploymentRollback(ctx, *f.env.AppID(), f.v1.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, f.v1.ID); err != nil {
		t.Fatal(err)
	}
}

func TestRollbackToAReleaseASwitchUndidIsRefused(t *testing.T) {
	f := newSwitchFixture(t)
	completeSwitch(t, f)
	w := f.do(t, http.MethodPost, "/v1/apps/"+f.slug+"/rollback", api.RollbackRequest{TargetDeploymentID: &f.v3.ID, AcknowledgeReleases: true})
	if w.Code != http.StatusConflict || switchProblemCode(t, w) != api.CodeRollbackTargetDatabaseRestored {
		t.Fatalf("rollback to an undone release = %d %s", w.Code, w.Body)
	}
	// v2's release is still in the database; v3's undone one is no longer
	// listed as crossed.
	w = f.do(t, http.MethodPost, "/v1/apps/"+f.slug+"/rollback", api.RollbackRequest{TargetDeploymentID: &f.v2.ID})
	if w.Code == http.StatusConflict && switchProblemCode(t, w) == api.CodeRollbackCrossesRelease {
		t.Fatalf("rollback to v2 still crosses the undone release: %s", w.Body)
	}
}
