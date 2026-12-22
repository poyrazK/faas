// adr: 20261023181931 — a rollback may restore the database; the request, routes and guard.
package apidserver_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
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
	pair := "?expected_current_deployment_id=" + f.v3.ID + "&target_deployment_id=" + f.v1.ID
	read := f.do(t, http.MethodGet, "/v1/apps/"+f.slug+"/database-switches/rollback-preview"+pair, nil)
	var preview api.RollbackDatabaseRestorePreview
	if read.Code != http.StatusOK || json.Unmarshal(read.Body.Bytes(), &preview) != nil || !api.ValidRollbackPlanHash(preview.RestorePlanHash) {
		t.Fatalf("preview = %d %s", read.Code, read.Body)
	}
	if preview.DatabasesUsed == nil || *preview.DatabasesUsed != 2 || preview.DatabaseLimit != 3 ||
		preview.RestoreReadiness == nil || preview.RestoreReadiness.Status != "available" || preview.RestoreReadiness.Range == nil {
		t.Fatalf("missing provider history or capacity: %s", read.Body)
	}
	w := f.do(t, http.MethodPost, rollback, api.RollbackRequest{TargetDeploymentID: &f.v1.ID, RestoreDatabases: true})
	if w.Code != http.StatusConflict || switchProblemCode(t, w) != api.CodeRollbackCrossesRelease {
		t.Fatalf("unacknowledged switch = %d %s, want rollback_crosses_release", w.Code, w.Body)
	}
	var prompt api.Problem
	if json.Unmarshal(w.Body.Bytes(), &prompt) != nil || prompt.RestorePlanHash != preview.RestorePlanHash ||
		!slices.Equal(prompt.CrossedReleases, preview.UndoneReleases) || len(prompt.CrossedReleases) != 2 ||
		prompt.CrossedReleases[0].DeploymentID != f.v2.ID || prompt.CrossedReleases[1].DeploymentID != f.v3.ID ||
		len(prompt.RestorePoints) != 1 || prompt.RestorePoints[0].PointInTime != preview.RestorePoint ||
		prompt.RestorePoints[0].DatabaseID != f.sourceID || !strings.Contains(prompt.RestorePoints[0].Command, "orders-before-v2") {
		t.Fatalf("confirmation = %s, want full preview %+v", w.Body, preview)
	}
	w = f.do(t, http.MethodPost, rollback, api.RollbackRequest{TargetDeploymentID: &f.v1.ID, RestoreDatabases: true,
		AcknowledgeReleases: true, RestorePlanHash: &prompt.RestorePlanHash})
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
		sw.SourceDatabaseName != "orders" || sw.TargetName != "orders-before-v2" || sw.RestorePoint == "" || sw.RestorePoint != preview.RestorePoint {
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
	w = f.do(t, http.MethodPost, appPath+"/rollback", api.RollbackRequest{TargetDeploymentID: &f.v2.ID,
		RestoreDatabases: true, AcknowledgeReleases: true, RestorePlanHash: &preview.RestorePlanHash})
	if w.Code != http.StatusConflict || switchProblemCode(t, w) != api.CodeRestorePlanChanged {
		t.Fatalf("stale restore acknowledgement = %d %s", w.Code, w.Body)
	}
	w = f.do(t, http.MethodGet, appPath+"/database-switches", nil)
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Items) != 0 {
		t.Fatalf("stale acknowledgement created a switch: %d %s", w.Code, w.Body)
	}
}

func TestDatabaseSwitchRollbackRequiresValidReviewInputs(t *testing.T) {
	f := newSwitchFixture(t)
	empty, hash := "", strings.Repeat("a", 64)
	for _, req := range []api.RollbackRequest{
		{RestoreDatabases: true, AcknowledgeReleases: true, RestorePlanHash: &empty},
		{RestoreDatabases: true, RestorePlanHash: &hash},
		{AcknowledgeReleases: true, RestorePlanHash: &hash},
	} {
		w := f.do(t, http.MethodPost, "/v1/apps/"+f.slug+"/rollback", req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("invalid review = %d %s", w.Code, w.Body)
		}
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

// A ready copy can be reused at the limit. It must still be the reviewed
// copy and unbound at admission.
func TestDatabaseSwitchRollbackRechecksCopyAtCapacity(t *testing.T) {
	f := newSwitchFixture(t)
	base := "/v1/apps/" + f.slug
	path := base + "/database-switches/rollback-preview?expected_current_deployment_id=" + f.v3.ID + "&target_deployment_id=" + f.v1.ID
	read := func() api.RollbackDatabaseRestorePreview {
		t.Helper()
		w := f.do(t, http.MethodGet, path, nil)
		var plan api.RollbackDatabaseRestorePreview
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &plan) != nil {
			t.Fatalf("preview = %d %s", w.Code, w.Body)
		}
		return plan
	}
	first := read()
	point, err := time.Parse(time.RFC3339, first.RestorePoint)
	if err != nil {
		t.Fatal(err)
	}
	service := *(*f.env.Srv()).ManagedPostgres()
	copy, err := service.Restore(t.Context(), managedpostgres.RestoreDatabaseRequest{
		AccountID: *f.env.AcctID(), SourceDatabaseID: f.sourceID, PointInTime: point, Name: first.TargetName, WithinLimit: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	next := read()
	if next.ReusedDatabaseID != copy.ID || next.RestorePlanHash == first.RestorePlanHash || next.DatabasesUsed != nil || next.RestoreReadiness != nil {
		t.Fatalf("expected reuse without a new slot: %+v", next)
	}
	w := f.do(t, http.MethodPost, base+"/rollback", api.RollbackRequest{TargetDeploymentID: &f.v1.ID, RestoreDatabases: true,
		AcknowledgeReleases: true, RestorePlanHash: &first.RestorePlanHash})
	if w.Code != http.StatusConflict || switchProblemCode(t, w) != api.CodeRestorePlanChanged {
		t.Fatalf("stale review = %d %s", w.Code, w.Body)
	}
	bindings := *(*f.env.Srv()).ManagedPostgresBindings()
	if _, err := bindings.Create(t.Context(), managedpostgres.CreateBindingRequest{
		AccountID: *f.env.AcctID(), AppID: *f.env.AppID(), DatabaseID: copy.ID, Scope: "default",
		EnvironmentKey: "OTHER_DATABASE_URL", Access: managedpostgres.CredentialReadWrite,
	}); err != nil {
		t.Fatal(err)
	}
	for _, reply := range []*httptest.ResponseRecorder{
		f.do(t, http.MethodGet, path, nil),
		f.do(t, http.MethodPost, base+"/rollback", api.RollbackRequest{TargetDeploymentID: &f.v1.ID, RestoreDatabases: true,
			AcknowledgeReleases: true, RestorePlanHash: &next.RestorePlanHash}),
	} {
		if reply.Code != http.StatusConflict || switchProblemCode(t, reply) != api.CodeDatabaseSwitchUnavailable || !strings.Contains(reply.Body.String(), "already bound") {
			t.Fatalf("bound target = %d %s", reply.Code, reply.Body)
		}
	}
}

func TestDatabaseSwitchRollbackReservesReplacementAtLimit(t *testing.T) {
	t.Setenv("FAAS_MANAGED_POSTGRES_ROLLBACK_GRACE", "")
	f := newSwitchFixture(t)
	ctx := t.Context()
	service := *(*f.env.Srv()).ManagedPostgres()
	account := *f.env.AcctID()
	source, err := service.Get(ctx, account, f.sourceID)
	if err != nil {
		t.Fatal(err)
	}
	base := "/v1/apps/" + f.slug
	path := base + "/database-switches/rollback-preview?expected_current_deployment_id=" + f.v3.ID + "&target_deployment_id=" + f.v1.ID
	preview := func() api.RollbackDatabaseRestorePreview {
		t.Helper()
		w := f.do(t, http.MethodGet, path, nil)
		var p api.RollbackDatabaseRestorePreview
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &p) != nil {
			t.Fatalf("preview %d %s", w.Code, w.Body)
		}
		return p
	}
	first := preview()
	if first.CapacityMode != "plan" {
		t.Fatalf("first preview %+v", first)
	}
	if _, err := service.Create(ctx, managedpostgres.CreateRequest{AccountID: account, Name: "invoices", Spec: source.Spec}); err != nil {
		t.Fatal(err)
	}
	w := f.do(t, http.MethodGet, path, nil)
	if w.Code != http.StatusForbidden || switchProblemCode(t, w) != "managed_postgres_quota_exceeded" {
		t.Fatalf("replacement without opt-in: %d %s", w.Code, w.Body)
	}
	t.Setenv("FAAS_MANAGED_POSTGRES_ROLLBACK_GRACE", "48h")
	p := preview()
	if p.DatabasesUsed == nil || *p.DatabasesUsed != 3 || p.DatabaseLimit != 3 || p.CapacityMode != "replacement" || p.SourceGraceSeconds != 172800 || p.RestorePlanHash == first.RestorePlanHash {
		t.Fatalf("expected replacement: %+v", p)
	}
	if used, _, err := service.DatabaseRoom(ctx, account); err != nil || used != 3 {
		t.Fatalf("preview consumed capacity: %d %v", used, err)
	}
	unreviewed := f.do(t, http.MethodPost, base+"/rollback", api.RollbackRequest{TargetDeploymentID: &f.v1.ID, RestoreDatabases: true, AcknowledgeReleases: true})
	if unreviewed.Code != http.StatusConflict || switchProblemCode(t, unreviewed) != api.CodeRollbackCrossesRelease || !strings.Contains(unreviewed.Body.String(), "additional billable database") {
		t.Fatalf("missing replacement consent: %d %s", unreviewed.Code, unreviewed.Body)
	}
	post := func(hash string) *httptest.ResponseRecorder {
		return f.do(t, http.MethodPost, base+"/rollback", api.RollbackRequest{TargetDeploymentID: &f.v1.ID, RestoreDatabases: true, AcknowledgeReleases: true, RestorePlanHash: &hash})
	}
	if w := post(first.RestorePlanHash); w.Code != 409 || switchProblemCode(t, w) != api.CodeRestorePlanChanged {
		t.Fatalf("stale approval: %d %s", w.Code, w.Body)
	}
	w = post(p.RestorePlanHash)
	var d api.DeploymentResponse
	if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &d) != nil || d.DatabaseSwitch == nil || d.DatabaseSwitch.TargetDatabaseID == "" {
		t.Fatalf("admission: %d %s", w.Code, w.Body)
	}
	target, err := service.Get(ctx, account, d.DatabaseSwitch.TargetDatabaseID)
	if err != nil || target.State != managedpostgres.StateProvisioning || !target.RestoreSlotUntil.IsZero() || target.RestoreSourceDatabaseID != source.ID {
		t.Fatalf("reserved target %+v: %v", target, err)
	}
	if used, _, err := service.DatabaseRoom(ctx, account); err != nil || used != 4 {
		t.Fatalf("usage %d: %v", used, err)
	}
	if w = post(p.RestorePlanHash); w.Code != 409 || switchProblemCode(t, w) != api.CodeDatabaseSwitchInProgress {
		t.Fatalf("duplicate %d %s", w.Code, w.Body)
	}
	if _, err := service.Restore(ctx, managedpostgres.RestoreDatabaseRequest{AccountID: account, Name: "second", SourceDatabaseID: source.ID, PointInTime: target.RestorePointInTime}); !errors.Is(err, managedpostgres.ErrQuotaExceeded) {
		t.Fatalf("second extra database: %v", err)
	}
}

func TestDatabaseSwitchRollbackCannotStackRecoverySlots(t *testing.T) {
	f := newSwitchFixture(t)
	service := *(*f.env.Srv()).ManagedPostgres()
	account := *f.env.AcctID()
	source, err := service.Get(t.Context(), account, f.sourceID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = service.Create(t.Context(), managedpostgres.CreateRequest{AccountID: account, Name: "invoices", Spec: source.Spec}); err != nil {
		t.Fatal(err)
	}
	if _, err = service.Restore(t.Context(), managedpostgres.RestoreDatabaseRequest{AccountID: account, SourceDatabaseID: source.ID, PointInTime: time.Now().Add(-time.Minute), Name: "temporary"}); err != nil {
		t.Fatal(err)
	}
	w := f.do(t, http.MethodGet, "/v1/apps/"+f.slug+"/database-switches/rollback-preview?expected_current_deployment_id="+f.v3.ID+"&target_deployment_id="+f.v1.ID, nil)
	var problem api.Problem
	if w.Code != 403 || json.Unmarshal(w.Body.Bytes(), &problem) != nil || problem.Code != "managed_postgres_quota_exceeded" || problem.Observed == nil || *problem.Observed != 4 {
		t.Fatalf("quota: %d %s", w.Code, w.Body)
	}
}

// completeSwitch records a completed switch from v3 back to v1 and makes v1
// live, as the worker leaves them.
func completeSwitch(t *testing.T, f switchFixture) {
	t.Helper()
	finishTestSwitch(t, f, false)
}

func finishTestSwitch(t *testing.T, f switchFixture, failed bool) state.DatabaseSwitch {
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
	if failed {
		done.HealthStatus, done.FailureCode = "failed", "health_timeout"
	}
	if _, err := store.SaveDatabaseSwitch(ctx, done, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PrepareDeploymentRollback(ctx, *f.env.AppID(), f.v1.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, f.v1.ID); err != nil {
		t.Fatal(err)
	}
	return done
}

func TestDatabaseSwitchReverification(t *testing.T) {
	for _, failed := range []bool{false, true} {
		f := newSwitchFixture(t)
		done := finishTestSwitch(t, f, failed)
		path := "/v1/apps/" + f.slug + "/database-switches/" + done.ID
		post := func() *httptest.ResponseRecorder { return f.do(t, http.MethodPost, path+"/verify", nil) }
		w := post()
		if !failed {
			if w.Code != http.StatusConflict {
				t.Fatalf("successful switch reopened: %d %s", w.Code, w.Body)
			}
			continue
		}
		var first api.DatabaseSwitch
		if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &first) != nil || first.Verification == nil || first.Verification.Current == nil ||
			first.Verification.Current.Status != "checking" || first.Phase != "health_failed" || first.FailureCode != done.FailureCode || first.TargetDatabaseID != done.TargetDatabaseID || len(first.Verification.History) != 1 {
			t.Fatalf("recheck: %d %s", w.Code, w.Body)
		}
		for _, w := range []*httptest.ResponseRecorder{post(), f.do(t, http.MethodGet, path, nil)} {
			var next api.DatabaseSwitch
			if json.Unmarshal(w.Body.Bytes(), &next) != nil || next.Verification == nil || next.Verification.Current == nil || next.Verification.Current.ID != first.Verification.Current.ID || next.FinishedAt != first.FinishedAt {
				t.Fatalf("lost or duplicated check: %d %s", w.Code, w.Body)
			}
		}
		if w := f.do(t, http.MethodPost, path+"/cancel", nil); w.Code != http.StatusConflict {
			t.Fatalf("cancellable recheck: %d %s", w.Code, w.Body)
		}
	}
}

func TestDatabaseSwitchRejectsInvalidHealthPolicy(t *testing.T) {
	f := newSwitchFixture(t)
	policy := api.DefaultDatabaseSwitchHealthPolicy()
	policy.ConsecutiveSuccesses = 1
	w := f.do(t, http.MethodPost, "/v1/apps/"+f.slug+"/rollback", api.RollbackRequest{TargetDeploymentID: &f.v1.ID, RestoreDatabases: true, HealthPolicy: &policy, AcknowledgeReleases: true})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid policy: %d %s", w.Code, w.Body)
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
