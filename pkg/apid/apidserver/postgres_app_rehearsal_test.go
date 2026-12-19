package apidserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPostgresAppRehearsalHTTPVerdict(t *testing.T) {
	hash := sha256.Sum256([]byte("db-backed marker\n"))
	expected := hex.EncodeToString(hash[:])
	for _, tc := range []struct {
		name, body, failure string
		status              int
		truncated           bool
	}{
		{name: "exact", status: http.StatusOK, body: "db-backed marker\n"},
		{name: "wrong hash", status: http.StatusOK, body: "db-backed marker", failure: "rehearsal_http_body_mismatch"},
		{name: "truncated", status: http.StatusOK, body: "db-backed marker\n", truncated: true, failure: "rehearsal_http_body_truncated"},
		{name: "redirect", status: http.StatusFound, body: "db-backed marker\n", failure: "rehearsal_http_status"},
		{name: "app failure", status: http.StatusInternalServerError, body: "db-backed marker\n", failure: "rehearsal_http_status"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := postgresRehearsalHTTPFailure(api.DeploymentResponseCheckResult{
				HTTPStatus: tc.status, Body: tc.body, BodyTruncated: tc.truncated,
			}, expected)
			if got != tc.failure {
				t.Fatalf("failure = %q, want %q", got, tc.failure)
			}
		})
	}
}

// The control-plane fixture supplies a started isolated guest and a private
// gateway response. Managed-copy provisioning is exercised in its own package.
func TestPostgresAppRehearsalPrivateProbeClosesFailedRun(t *testing.T) {
	e := setup(t, api.PlanPro)
	attachTestManagedPostgres(t, e.s, 3)
	ctx := t.Context()
	parent, err := e.store.CreateApp(ctx, state.App{
		AccountID: e.acct.ID, Slug: "rehearsal-parent", Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 256,
	})
	if err != nil {
		t.Fatal(err)
	}
	source, err := e.store.CreateDeployment(ctx, state.Deployment{
		ID: uuid.NewString(), AppID: parent.ID, Kind: state.DeploymentKindTarball, Status: state.DeployLive,
		OverrideEnv: json.RawMessage(`{"PRODUCTION_ONLY":"must-not-be-cloned"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.SetDeploymentRootfs(ctx, source.ID, "/apps/rehearsal.ext4", "/apps/rehearsal.ext4", 1048576); err != nil {
		t.Fatal(err)
	}
	source, err = e.store.DeploymentByID(ctx, source.ID)
	if err != nil {
		t.Fatal(err)
	}
	fingerprint, problem := e.s.postgresRecoveryRuntimeFingerprint(ctx, parent.AccountID, parent.ID, source.ID)
	if problem != nil {
		t.Fatal(problem)
	}
	id := uuid.NewString()
	request := api.StartPostgresAppRehearsalRequest{
		Approved: true, AppID: parent.ID, DeploymentID: source.ID, ConfigurationHash: strings.Repeat("a", 64),
		SourceDatabaseID: uuid.NewString(), SourceBindingID: uuid.NewString(), EnvironmentKey: "DATABASE_URL",
		PointInTime: time.Now().UTC().Truncate(time.Microsecond).Add(-time.Minute),
		ProbePath:   "/proof", ExpectedSHA256: strings.Repeat("b", 64),
	}
	app, problem := e.s.buildProductionReplayApp(e.acct, parent, source, id, productionReplayScenario(id, request.ProbePath, []byte("{}")), state.APISandboxReplayBinding{
		ParentAppID: parent.ID, ArtifactPin: state.APISandboxArtifactPin(source),
		PostgresRehearsal: &state.PostgresAppRehearsalPin{
			Request: request, DatabaseHash: strings.Repeat("c", 64), RuntimeConfigFingerprint: fingerprint,
		},
	})
	if problem != nil {
		t.Fatal(problem)
	}
	app.ID = uuid.NewSHA1(uuid.NameSpaceOID, []byte(t.Name())).String()
	app.Visibility, app.PublicAuthMode = api.AppVisibilityInternal, api.AppPublicAuthModeInternalOnly
	app, err = e.store.CreateAppIfUnderQuota(ctx, app, api.MustLimitsFor(e.acct.Plan))
	if err != nil {
		t.Fatal(err)
	}
	isolated, err := e.store.CreateAPISandboxDeployment(ctx, e.acct.ID, app.ID, source.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(isolated.ReleaseCommand) != 0 || strings.Contains(string(isolated.OverrideEnv), "PRODUCTION_ONLY") {
		t.Fatal("source settings escaped into the private rehearsal")
	}
	if err := e.store.UpdateDeploymentStatus(ctx, isolated.ID, state.DeployLive, ""); err != nil {
		t.Fatal(err)
	}
	if rec := e.do(t, http.MethodGet, "/v1/apps/"+app.Slug, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("private app visible through the normal app API: %d %s", rec.Code, rec.Body)
	}
	const restoredBody = "private restored row"
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var probe api.DeploymentResponseCheckRequest
		if err := json.NewDecoder(r.Body).Decode(&probe); err != nil ||
			r.URL.Path != "/v1/internal/apps/"+app.Slug+"/response-check" || r.URL.Query().Get("deployment_id") != isolated.ID ||
			probe.AppID != app.ID || probe.Method != http.MethodGet || probe.Path != "/proof" || probe.Scope != api.DefaultEnvScope {
			t.Errorf("probe did not target the isolated deployment: %s %+v (%v)", r.URL, probe, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(api.DeploymentResponseCheckResult{
			AppID: app.ID, DeploymentID: isolated.ID, InstanceID: uuid.NewString(), Scope: probe.Scope,
			Method: probe.Method, HTTPStatus: 200, Body: restoredBody,
		})
	}))
	defer gateway.Close()
	e.s.WithGatewaydControlURL(gateway.URL)
	if err := e.s.processAPISandboxOperation(ctx, dueSandboxOperations{e.store}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.processAPISandboxRun(ctx, e.store); err != nil {
		t.Fatal(err)
	}
	closed, err := e.store.AppByID(ctx, app.ID)
	if err != nil || closed.PreviewPrState != state.PreviewPrStateTearingDown {
		t.Fatalf("failed check left the private app running: %s (%v)", closed.PreviewPrState, err)
	}
	path := "/v1/apps/" + parent.Slug + "/postgres/app-recovery-rehearsals/" + id
	before := e.do(t, http.MethodGet, path, nil, nil)
	var receipt api.PostgresAppRehearsal
	if err := json.Unmarshal(before.Body.Bytes(), &receipt); err != nil || before.Code != http.StatusOK ||
		receipt.Status != "failed" || receipt.FailureCode != "rehearsal_http_body_mismatch" || receipt.HTTPStatus != 200 ||
		receipt.BodyMatched == nil || *receipt.BodyMatched || receipt.Cleanup != "pending" ||
		strings.Contains(before.Body.String(), restoredBody) {
		t.Fatalf("incorrect or unredacted receipt: %d %s (%v)", before.Code, before.Body, err)
	}
	if err := e.s.cleanupDevSessionResources(ctx, closed); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.SoftDeleteAppCascade(ctx, app.ID); err != nil {
		t.Fatal(err)
	}
	after := e.do(t, http.MethodGet, path, nil, nil)
	if err := json.Unmarshal(after.Body.Bytes(), &receipt); err != nil || after.Code != http.StatusOK || receipt.Cleanup != "complete" {
		t.Fatalf("cleanup receipt: %d %s (%v)", after.Code, after.Body, err)
	}
}

type rehearsalAdmissionProvider struct{ composeTestProvider }

func (p rehearsalAdmissionProvider) Capabilities() managedpostgres.Capabilities {
	caps := p.composeTestProvider.Capabilities()
	caps.CredentialAccess = append(caps.CredentialAccess, managedpostgres.CredentialReadOnly)
	return caps
}

func TestNamedPostgresAppRehearsalPinsEnvironmentLifetime(t *testing.T) {
	e := setup(t, api.PlanPro)
	clock := time.Now().UTC().Add(-2 * time.Minute).Truncate(time.Microsecond)
	pgStore := attachManagedPostgresProvider(t, e.s, 3, "firecracker", rehearsalAdmissionProvider{}, managedpostgres.ServiceOptions{
		Now:                   func() time.Time { return clock },
		MaxBranchesPerAccount: func(context.Context, string) (int, error) { return 1, nil },
	})
	ctx := t.Context()
	project, err := e.store.CreateProject(ctx, state.Project{
		AccountID: e.acct.ID, Slug: "rehearsal-project", ScanSource: state.ProjectScanSourceCompose,
	})
	if err != nil {
		t.Fatal(err)
	}
	environment, err := e.store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{
		AccountID: e.acct.ID, ProjectID: project.ID, Slug: "staging",
	})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := e.store.CreateApp(ctx, state.App{
		AccountID: e.acct.ID, ProjectID: project.ID, Slug: "rehearsal-stage", Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 256,
	})
	if err != nil {
		t.Fatal(err)
	}
	release, err := e.store.CreateDeployment(ctx, state.Deployment{
		ID: uuid.NewString(), AppID: parent.ID, Scope: environment.Slug, Kind: state.DeploymentKindTarball,
		Status: state.DeployLive, TrafficPercent: 100, TrafficPercentExplicit: true,
		OverrideEnv: json.RawMessage(`{"SOURCE_ONLY":"must-not-be-cloned"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.SetDeploymentRootfs(ctx, release.ID, "/apps/named-rehearsal.ext4", "/apps/named-rehearsal.ext4", 1048576); err != nil {
		t.Fatal(err)
	}
	if err := e.store.MarkDeploymentLive(ctx, release.ID); err != nil {
		t.Fatal(err)
	}
	release, err = e.store.DeploymentByID(ctx, release.ID)
	if err != nil {
		t.Fatal(err)
	}
	review, err := e.store.ReadReleaseReview(ctx, parent.ID, environment.Slug)
	if err != nil || len(review.ServingDeploymentIDs) != 1 || review.EnvironmentID != environment.ID {
		t.Fatalf("named release review = %+v (%v)", review, err)
	}
	database, err := e.s.managedPostgres.Create(ctx, managedpostgres.CreateRequest{
		AccountID: e.acct.ID, Name: "rehearsal-orders",
		Spec: managedpostgres.Spec{Region: "eu", PostgresMajor: 17, Class: managedpostgres.ClassDevelopment,
			Availability: managedpostgres.AvailabilitySingleZone, ScaleToZero: true, StorageLimitBytes: 1 << 30, RestoreWindowSeconds: 3600},
	})
	if err != nil {
		t.Fatal(err)
	}
	binding, err := e.s.managedPostgresBindings.Create(ctx, managedpostgres.CreateBindingRequest{
		AccountID: e.acct.ID, AppID: parent.ID, DatabaseID: database.ID, Scope: environment.Slug,
		EnvironmentKey: "DATABASE_URL", Access: managedpostgres.CredentialReadWrite,
	})
	if err != nil || binding.State != managedpostgres.BindingStateReady {
		t.Fatalf("named binding = %+v (%v)", binding, err)
	}
	request := api.StartPostgresAppRehearsalRequest{
		Approved: true, Scope: environment.Slug, ProjectID: project.ID, EnvironmentID: environment.ID,
		AppID: parent.ID, DeploymentID: release.ID, ConfigurationHash: review.ConfigurationHash,
		SourceDatabaseID: database.ID, SourceBindingID: binding.ID, EnvironmentKey: binding.EnvironmentKey,
		PointInTime: clock.Add(time.Minute),
		ProbePath:   "/proof", ExpectedSHA256: strings.Repeat("b", 64),
	}
	clock = clock.Add(2 * time.Minute)
	readToken, readHash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.CreateAPIKey(ctx, e.acct.ID, readHash, "rehearsal-reader", []string{api.ScopeAppsRead, api.ScopeManagedPostgresRead}); err != nil {
		t.Fatal(err)
	}
	preflight := func(environmentID string) api.PostgresAppRehearsalAdmission {
		t.Helper()
		q := url.Values{
			"app_id": {request.AppID}, "scope": {request.Scope}, "project_id": {request.ProjectID}, "environment_id": {environmentID},
			"deployment_id": {request.DeploymentID}, "configuration_hash": {request.ConfigurationHash},
			"source_database_id": {request.SourceDatabaseID}, "source_binding_id": {request.SourceBindingID},
			"environment_key": {request.EnvironmentKey}, "point_in_time": {request.PointInTime.Format(time.RFC3339Nano)},
		}
		rec := e.do(t, http.MethodGet, "/v1/apps/"+parent.Slug+"/postgres/app-recovery-rehearsals/preflight?"+q.Encode(), nil,
			map[string]string{"Authorization": "Bearer " + readToken})
		var admission api.PostgresAppRehearsalAdmission
		if err := json.Unmarshal(rec.Body.Bytes(), &admission); err != nil || rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("preflight = %d %s (%v)", rec.Code, rec.Body, err)
		}
		return admission
	}
	t.Setenv("FAAS_POSTGRES_APP_REHEARSAL", "0")
	if got := preflight(environment.ID); got.Status != "blocked" || got.Code != "rehearsal_hosted_disabled" {
		t.Fatalf("disabled rehearsal runner looked eligible: %+v", got)
	}
	t.Setenv("FAAS_POSTGRES_APP_REHEARSAL", "1")
	e.s.WithGatewaydControlURL("http://127.0.0.1:1")
	approved := preflight(environment.ID)
	if approved.Status != "requires_approval" || approved.AppCapacity == nil ||
		approved.AppCapacity.Used != 0 || approved.AppCapacity.Available != api.MustLimitsFor(e.acct.Plan).DeveloperApps ||
		!api.ValidRestoreIdentityDigest(approved.RuntimeConfigFingerprint) {
		t.Fatalf("supported rehearsal did not pin runtime configuration and capacity: %+v", approved)
	}
	request.RuntimeConfigFingerprint = approved.RuntimeConfigFingerprint
	if got := preflight(uuid.NewString()); got.Status != "blocked" || got.Code != "rehearsal_environment_changed" {
		t.Fatalf("preflight accepted a different environment lifetime: %+v", got)
	}
	if count, err := e.store.CountDeveloperApps(ctx, e.acct.ID); err != nil || count != 0 {
		t.Fatalf("admission reserved an app: %d (%v)", count, err)
	}
	if rows, err := pgStore.List(ctx, e.acct.ID); err != nil || len(rows) != 1 || rows[0].ID != database.ID {
		t.Fatalf("admission changed the database inventory: %+v (%v)", rows, err)
	}

	planPath := "/v1/postgres/databases/" + database.ID + "/restore-drill-runs/plan"
	var nativePlan api.ManagedPostgresRestoreDrillPlan
	planned := e.do(t, http.MethodGet, planPath+"?app_rehearsal=true", nil, nil)
	if err := json.Unmarshal(planned.Body.Bytes(), &nativePlan); err != nil || planned.Code != http.StatusOK ||
		nativePlan.Status != "ready" || nativePlan.Code != api.RestoreRehearsalPolicyCandidate ||
		nativePlan.PointInTime == nil || !nativePlan.PointInTime.Equal(clock.Add(-managedpostgres.LatestRestoreLag)) ||
		nativePlan.RestoreReadiness == nil || nativePlan.RestoreReadiness.Range != nil || len(nativePlan.CommandArgs) != 0 {
		t.Fatalf("native app restore plan: %d %s (%v)", planned.Code, planned.Body, err)
	}

	check := func(maxAge string) api.PostgresAppRehearsalCheck {
		t.Helper()
		q := url.Values{"database_id": {database.ID}, "scope": {environment.Slug}, "max_age": {maxAge}}
		rec := e.do(t, http.MethodGet, "/v1/apps/"+parent.Slug+"/postgres/app-recovery-rehearsals/check?"+q.Encode(), nil,
			map[string]string{"Authorization": "Bearer " + readToken})
		var verdict api.PostgresAppRehearsalCheck
		if err := json.Unmarshal(rec.Body.Bytes(), &verdict); err != nil || rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("check = %d %s (%v)", rec.Code, rec.Body, err)
		}
		return verdict
	}
	if verdict := check("24h"); verdict.Status != "missing" || verdict.Passed {
		t.Fatalf("empty rehearsal history qualified: %+v", verdict)
	}

	reserve := func(req api.StartPostgresAppRehearsalRequest) (state.App, string) {
		t.Helper()
		id := uuid.NewString()
		app, problem := e.s.buildProductionReplayApp(e.acct, parent, release, id, productionReplayScenario(id, req.ProbePath, []byte("{}")), state.APISandboxReplayBinding{
			ParentAppID: parent.ID, ArtifactPin: state.APISandboxArtifactPin(release),
			PostgresRehearsal: &state.PostgresAppRehearsalPin{
				Request: req, DatabaseHash: managedpostgres.RestoreSwitchSourceHash(database, nil),
				BindingHash: managedpostgres.RestoreSwitchSourceHash(database, []managedpostgres.Binding{binding}),
			},
		})
		if problem != nil {
			t.Fatal(problem)
		}
		app.ID = uuid.NewSHA1(uuid.NameSpaceOID, []byte("gregale-postgres-app-rehearsal:"+parent.ID+":"+id)).String()
		app.Visibility, app.PublicAuthMode = api.AppVisibilityInternal, api.AppPublicAuthModeInternalOnly
		app, err := e.store.CreateAppIfUnderQuota(ctx, app, api.MustLimitsFor(e.acct.Plan))
		if err != nil {
			t.Fatal(err)
		}
		return app, id
	}
	stale := request
	stale.EnvironmentID = uuid.NewString()
	sandbox, _ := reserve(stale)
	if _, err := e.store.CreateAPISandboxDeployment(ctx, e.acct.ID, sandbox.ID, release.ID); !errors.Is(err, state.ErrReleaseReviewChanged) {
		t.Fatalf("different environment lifetime seeded a sandbox: %v", err)
	}
	if err := e.store.MarkAccountEmailVerified(ctx, e.acct.ID); err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	submitPath := "/v1/apps/" + parent.Slug + "/postgres/app-recovery-rehearsals/" + id
	writeRuntimeConfig := func(raw string) {
		t.Helper()
		values, hash, err := api.NormalizeProjectEnvironmentConfig(json.RawMessage(raw))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.store.CreateProjectEnvironmentConfigVersion(ctx, state.ProjectEnvironmentConfig{
			AccountID: parent.AccountID, ProjectID: project.ID, EnvironmentSlug: environment.Slug, Values: values, ConfigHash: hash,
		}); err != nil {
			t.Fatal(err)
		}
	}
	writeRuntimeConfig(`{"RECOVERY_MODE":"changed-before-submission"}`)
	if rejected := e.do(t, http.MethodPut, submitPath, request, nil); rejected.Code != http.StatusConflict ||
		!strings.Contains(rejected.Body.String(), "rehearsal_configuration_changed") {
		t.Fatalf("submission accepted a stale runtime fingerprint: %d %s", rejected.Code, rejected.Body)
	}
	if _, err := e.store.AppBySlugIncludingDeleted(ctx, apiSandboxSlug(id)); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("rejected rehearsal reserved an isolated app: %v", err)
	}
	reviewed := preflight(environment.ID)
	if reviewed.Status != "requires_approval" || !api.ValidRestoreIdentityDigest(reviewed.RuntimeConfigFingerprint) ||
		reviewed.RuntimeConfigFingerprint == request.RuntimeConfigFingerprint {
		t.Fatalf("refreshed plan did not observe changed runtime configuration: %+v", reviewed)
	}
	request.RuntimeConfigFingerprint = reviewed.RuntimeConfigFingerprint
	var submitted api.PostgresAppRehearsal
	submission := e.do(t, http.MethodPut, submitPath, request, nil)
	if err := json.Unmarshal(submission.Body.Bytes(), &submitted); err != nil || submission.Code != http.StatusAccepted ||
		submitted.ID != id || !submitted.PointInTime.Equal(request.PointInTime) {
		t.Fatalf("native rehearsal submission: %d %s (%v)", submission.Code, submission.Body, err)
	}
	sandbox, err = e.store.AppBySlugIncludingDeleted(ctx, apiSandboxSlug(id))
	if err != nil {
		t.Fatal(err)
	}
	probe := func(databaseID, environmentID string) *httptest.ResponseRecorder {
		t.Helper()
		q := url.Values{"database_id": {databaseID}, "scope": {environment.Slug},
			"project_id": {project.ID}, "environment_id": {environmentID}}
		return e.do(t, http.MethodGet, "/v1/apps/"+parent.Slug+"/postgres/app-recovery-rehearsals/"+id+"/probe?"+q.Encode(), nil,
			map[string]string{"Authorization": "Bearer " + readToken})
	}
	copy, err := e.store.CreateAPISandboxDeployment(ctx, e.acct.ID, sandbox.ID, release.ID)
	if err != nil || copy.Scope != api.DefaultEnvScope || copy.AppID != sandbox.ID ||
		copy.ID == release.ID || strings.Contains(string(copy.OverrideEnv), "SOURCE_ONLY") {
		t.Fatalf("named release did not seed a separate private deployment: %+v (%v)", copy, err)
	}
	if _, err := e.store.SetPreviewPrState(ctx, sandbox.ID, state.PreviewPrStateTearingDown); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	run, err := e.store.ClaimAPISandboxRun(ctx, at, time.Minute)
	if err != nil || run.ID != id {
		t.Fatalf("claim named rehearsal = %+v (%v)", run, err)
	}
	run.Status, run.SandboxDeploymentID = api.APISandboxRunPassed, copy.ID
	if err := e.store.AppendAPISandboxRunStep(ctx, run, api.APISandboxRunStep{Kind: "postgres_rehearsal", HTTPStatus: http.StatusOK}, at); err != nil {
		t.Fatal(err)
	}
	if err := e.store.FinishAPISandboxRun(ctx, run, at); err != nil {
		t.Fatal(err)
	}
	if rec := probe(database.ID, environment.ID); rec.Code != http.StatusConflict {
		t.Fatalf("reused an HTTP check before cleanup: %d %s", rec.Code, rec.Body)
	}
	if _, err := e.store.SoftDeleteAppCascade(ctx, sandbox.ID); err != nil {
		t.Fatal(err)
	}
	rec := probe(database.ID, environment.ID)
	var saved api.PostgresAppRehearsalProbe
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil || rec.Code != http.StatusOK ||
		rec.Header().Get("Cache-Control") != "no-store" || saved.RunID != id || saved.AppID != parent.ID ||
		saved.EnvironmentID != environment.ID || saved.SourceDatabaseID != database.ID ||
		saved.ProbePath != request.ProbePath || saved.ExpectedSHA256 != request.ExpectedSHA256 {
		t.Fatalf("probe reuse = %d %s (%v)", rec.Code, rec.Body, err)
	}
	if rec := probe(uuid.NewString(), environment.ID); rec.Code != http.StatusNotFound {
		t.Fatalf("reused a probe for an unrelated database: %d %s", rec.Code, rec.Body)
	}
	read := func() api.PostgresAppRehearsal {
		t.Helper()
		path := "/v1/apps/" + parent.Slug + "/postgres/app-recovery-rehearsals/" + id
		response := e.do(t, http.MethodGet, path, nil, nil)
		var result api.PostgresAppRehearsal
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != http.StatusOK {
			t.Fatalf("status = %d %s (%v)", response.Code, response.Body, err)
		}
		return result
	}
	if out := read(); out.SourceStatus != "current" || out.Scope != environment.Slug || out.EnvironmentID != environment.ID || out.ProjectID != project.ID {
		t.Fatalf("named status lost the pinned environment: %+v", out)
	}
	selection := restoreSwitchSelection{
		intent: state.DatabaseSwitch{
			Scope: environment.Slug, SourceDatabaseID: request.SourceDatabaseID, RestorePoint: request.PointInTime, FromDeploymentID: release.ID,
		},
		source: database, bindings: []managedpostgres.Binding{binding},
	}
	expected := &api.DatabaseRestoreSwitchTarget{AppID: parent.ID, DeploymentID: release.ID, ProjectID: project.ID, EnvironmentID: environment.ID}
	if evidence, err := e.s.inspectRestoreSwitchRehearsal(ctx, parent, selection, id, expected); err != nil || evidence.Status != "matched" {
		t.Fatalf("same-environment switch did not match completed evidence: %+v (%v)", evidence, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	if err != nil {
		t.Fatal(err)
	}
	switchPreview, _, problem := e.s.inspectRestoreSwitch(req, e.acct, parent, api.CreateDatabaseSwitchRequest{
		DatabaseID: database.ID, Name: "rehearsal-orders-restored", Scope: environment.Slug,
		PointInTime: request.PointInTime.Format(time.RFC3339Nano), RehearsalRunID: id,
		ExpectedRehearsalTarget: expected,
	}, e.store)
	if problem != nil || switchPreview.Status != "ready" || switchPreview.PlanHash == "" ||
		switchPreview.RestoreReadiness == nil || switchPreview.RestoreReadiness.Range != nil {
		t.Fatalf("successful native rehearsal did not qualify its exact restore point: %+v (%v)", switchPreview, problem)
	}
	wrongEnvironment := *expected
	wrongEnvironment.EnvironmentID = uuid.NewString()
	if evidence, err := e.s.inspectRestoreSwitchRehearsal(ctx, parent, selection, id, &wrongEnvironment); err != nil || evidence.Code != "restore_switch_plan_changed" {
		t.Fatalf("switch accepted a different saved environment ID: %+v (%v)", evidence, err)
	}
	if verdict := check("24h"); !verdict.Passed || verdict.EvidenceRunID != id || verdict.EnvironmentID != environment.ID {
		t.Fatalf("current cleaned up rehearsal did not qualify: %+v", verdict)
	}
	if verdict := check("1ns"); verdict.Status != "stale" || verdict.Passed || verdict.Code != "rehearsal_evidence_too_old" {
		t.Fatalf("old rehearsal qualified: %+v", verdict)
	}
	writeRuntimeConfig(`{"RECOVERY_MODE":"edited"}`)
	currentReview, err := e.store.ReadReleaseReview(ctx, parent.ID, environment.Slug)
	if err != nil || currentReview.ConfigurationHash != request.ConfigurationHash {
		t.Fatalf("runtime drift must leave the release review unchanged: %+v (%v)", currentReview, err)
	}
	if verdict := check("24h"); verdict.Passed || verdict.Status != "stale" || verdict.Code != "rehearsal_configuration_changed" ||
		verdict.LastSuccess == nil || verdict.LastSuccess.ID != id {
		t.Fatalf("changed runtime configuration qualified: %+v", verdict)
	}
	if evidence, err := e.s.inspectRestoreSwitchRehearsal(ctx, parent, selection, id, expected); err != nil ||
		evidence.Status != "blocked" || evidence.Code != "restore_rehearsal_configuration_changed" {
		t.Fatalf("switch evidence ignored changed runtime configuration: %+v (%v)", evidence, err)
	}
	parent, err = e.store.RenameApp(ctx, parent.AccountID, parent.Slug, "rehearsal-renamed")
	if err != nil {
		t.Fatal(err)
	}
	if verdict := check("24h"); verdict.Status != "stale" || verdict.Passed || verdict.Code != "rehearsal_configuration_changed" ||
		verdict.LatestAttempt == nil || verdict.LatestAttempt.ID != id || verdict.LastSuccess == nil || verdict.LastSuccess.ID != id {
		t.Fatalf("renaming the app should preserve its passing rehearsal and flag configuration drift: %+v", verdict)
	}
	if rec := probe(database.ID, environment.ID); rec.Code != http.StatusOK {
		t.Fatalf("renamed app could not reuse its saved probe: %d %s", rec.Code, rec.Body)
	}
	_, pendingID := reserve(request)
	if verdict := check("24h"); verdict.Status != "pending" || verdict.Passed ||
		verdict.LatestAttempt == nil || verdict.LatestAttempt.ID != pendingID ||
		verdict.LastSuccess == nil || verdict.LastSuccess.ID != id {
		t.Fatalf("newer pending attempt failed to block older evidence: %+v", verdict)
	}
	if err := e.store.DeleteProjectEnvironment(state.WithEnvironmentDeleteRetiresDeployments(ctx), e.acct.ID, project.ID, environment.Slug); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{
		AccountID: e.acct.ID, ProjectID: project.ID, Slug: environment.Slug,
	}); err != nil {
		t.Fatal(err)
	}
	if out := read(); !out.HTTPCheckPassed() || out.Cleanup != "complete" || out.EnvironmentID != environment.ID ||
		out.SourceStatus != "changed" || out.SourceCode != "rehearsal_environment_changed" || out.NextAction != "refresh_rehearsal_plan" {
		t.Fatalf("status did not preserve the historical verdict and report drift: %+v", out)
	}
	if verdict := check("24h"); verdict.Status != "missing" || verdict.Passed ||
		verdict.EnvironmentID == environment.ID || verdict.LatestAttempt != nil || verdict.LastSuccess != nil {
		t.Fatalf("replacement environment inherited rehearsal evidence: %+v", verdict)
	} else if rec := probe(database.ID, verdict.EnvironmentID); rec.Code != http.StatusNotFound {
		t.Fatalf("replacement environment could reuse an old probe: %d %s", rec.Code, rec.Body)
	}
	selection.intent.Scope = api.DefaultEnvScope
	if evidence, err := e.s.inspectRestoreSwitchRehearsal(ctx, parent, selection, id, nil); err != nil || evidence.Code != "restore_rehearsal_scope_changed" {
		t.Fatalf("default scope accepted a named rehearsal: %+v (%v)", evidence, err)
	}
	selection.intent.Scope = environment.Slug
	if evidence, err := e.s.inspectRestoreSwitchRehearsal(ctx, parent, selection, id, expected); err != nil || evidence.Code != "restore_rehearsal_environment_changed" {
		t.Fatalf("replacement environment accepted a stale rehearsal: %+v (%v)", evidence, err)
	}
}
