// adr: 20261023181931 — amendment 3: a restore may switch the app to the copy and keep its code.
package apidserver_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

// restorePoint picks a point inside the fixture database's restore range.
func restorePoint(t *testing.T, f switchFixture) string {
	t.Helper()
	source, err := (*(*f.env.Srv()).ManagedPostgres()).Get(context.Background(), *f.env.AcctID(), f.sourceID)
	if err != nil {
		t.Fatal(err)
	}
	if _, latest, ok := source.RestoreRange(time.Now().UTC()); ok {
		return latest.Add(-time.Second).UTC().Format(time.RFC3339Nano)
	}
	return time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
}

func TestRestoreSwitchRecordsASwitchThatKeepsTheLiveRelease(t *testing.T) {
	f := newSwitchFixture(t)
	path := "/v1/apps/" + f.slug + "/database-switches"
	w := f.do(t, http.MethodPost, path, api.CreateDatabaseSwitchRequest{DatabaseID: f.sourceID, Name: "orders-0900", PointInTime: restorePoint(t, f)})
	if w.Code != http.StatusAccepted {
		t.Fatalf("restore switch = %d %s, want 202", w.Code, w.Body)
	}
	var sw api.DatabaseSwitch
	if err := json.Unmarshal(w.Body.Bytes(), &sw); err != nil {
		t.Fatal(err)
	}
	if sw.Phase != "restoring" || !sw.KeepsRelease || sw.FromDeploymentID != f.v3.ID || sw.TargetDeploymentID != f.v3.ID ||
		len(sw.UndoneDeploymentIDs) != 0 || sw.SourceDatabaseID != f.sourceID || sw.TargetName != "orders-0900" {
		t.Fatalf("switch %+v", sw)
	}
	live, err := (*f.env.Store()).DeploymentByID(context.Background(), f.v3.ID)
	if err != nil || live.Status != state.DeployLive {
		t.Fatalf("the request changed the live release: %s (%v)", live.Status, err)
	}
	w = f.do(t, http.MethodPost, path, api.CreateDatabaseSwitchRequest{DatabaseID: f.sourceID, Name: "orders-0901", PointInTime: restorePoint(t, f)})
	if w.Code != http.StatusConflict || switchProblemCode(t, w) != api.CodeDatabaseSwitchInProgress {
		t.Fatalf("second switch = %d %s", w.Code, w.Body)
	}
}

func TestRestoreSwitchRefusals(t *testing.T) {
	f := newSwitchFixture(t)
	path := "/v1/apps/" + f.slug + "/database-switches"
	point := restorePoint(t, f)
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	for _, tt := range []struct {
		name string
		req  api.CreateDatabaseSwitchRequest
		code int
		want string
	}{
		{"no database", api.CreateDatabaseSwitchRequest{Name: "copy", PointInTime: point}, http.StatusBadRequest, api.CodeValidation},
		{"no name", api.CreateDatabaseSwitchRequest{DatabaseID: f.sourceID, PointInTime: point}, http.StatusBadRequest, api.CodeValidation},
		{"bad point", api.CreateDatabaseSwitchRequest{DatabaseID: f.sourceID, Name: "copy", PointInTime: "yesterday"}, http.StatusBadRequest, api.CodeValidation},
		{"future point", api.CreateDatabaseSwitchRequest{DatabaseID: f.sourceID, Name: "copy", PointInTime: future}, http.StatusConflict, api.CodeDatabaseSwitchUnavailable},
		{"unknown database", api.CreateDatabaseSwitchRequest{DatabaseID: "00000000-0000-4000-8000-000000000000", Name: "copy", PointInTime: point}, http.StatusNotFound, api.CodeNotFound},
		{"scope without a live release", api.CreateDatabaseSwitchRequest{DatabaseID: f.sourceID, Name: "copy", PointInTime: point, Scope: "staging"}, http.StatusConflict, api.CodeDatabaseSwitchUnavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := f.do(t, http.MethodPost, path, tt.req)
			if w.Code != tt.code || switchProblemCode(t, w) != tt.want {
				t.Fatalf("= %d %s, want %d %s", w.Code, w.Body, tt.code, tt.want)
			}
		})
	}
	w := f.do(t, http.MethodGet, path, nil)
	var list api.DatabaseSwitchList
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Items) != 0 {
		t.Fatalf("a refused switch was recorded: %d %s", w.Code, w.Body)
	}
}

func TestRestoreSwitchPreviewPinsReviewedBindings(t *testing.T) {
	f := newSwitchFixture(t, apidserver.SourceRefManagedPostgresProvider{RetentionSeconds: 3600})
	service := *(*f.env.Srv()).ManagedPostgres()
	bindings := *(*f.env.Srv()).ManagedPostgresBindings()
	peer, err := (*f.env.Store()).CreateApp(t.Context(), state.App{
		AccountID: *f.env.AcctID(), Slug: "reporting", Type: state.AppTypeApp, RAMMB: 256,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bindings.Create(t.Context(), managedpostgres.CreateBindingRequest{
		AccountID: *f.env.AcctID(), AppID: peer.ID, DatabaseID: f.sourceID,
		Scope: api.DefaultEnvScope, EnvironmentKey: "DATABASE_URL", Access: managedpostgres.CredentialReadWrite,
	}); err != nil {
		t.Fatal(err)
	}
	path := "/v1/apps/" + f.slug + "/database-switches"
	req := api.CreateDatabaseSwitchRequest{DatabaseID: f.sourceID, Name: "orders-reviewed", PointInTime: time.Now().UTC().Format(time.RFC3339Nano)}
	preview := func() api.DatabaseRestoreSwitchPreview {
		t.Helper()
		params := url.Values{"database_id": {req.DatabaseID}, "name": {req.Name}, "point_in_time": {req.PointInTime}}
		res := f.do(t, http.MethodGet, path+"/restore-preview?"+params.Encode(), nil)
		var out api.DatabaseRestoreSwitchPreview
		if res.Code != http.StatusOK || res.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(res.Body.Bytes(), &out) != nil {
			t.Fatalf("preview = %d %s", res.Code, res.Body)
		}
		return out
	}
	before := preview()
	if before.OtherAppCount != 1 || len(before.OtherAppNames) != 1 || before.OtherAppNames[0] != peer.Slug {
		t.Fatalf("other apps staying on the source = %+v", before)
	}
	if before.Status != "ready" || before.PlanHash == "" || before.ServingDeploymentID != f.v3.ID ||
		before.SourceDatabase.ID != f.sourceID || len(before.Bindings) != 2 || before.RestoreReadiness == nil || before.RestoreReadiness.Range == nil {
		t.Fatalf("preview = %+v", before)
	}
	checkUntouched := func(expectedLive string) {
		t.Helper()
		if _, err := service.FindByName(t.Context(), *f.env.AcctID(), req.Name); !errors.Is(err, managedpostgres.ErrNotFound) {
			t.Fatalf("preview reserved a copy: %v", err)
		}
		res := f.do(t, http.MethodGet, path, nil)
		var list api.DatabaseSwitchList
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &list) != nil || len(list.Items) != 0 {
			t.Fatalf("switch history after preview or rejection = %d %s", res.Code, res.Body)
		}
		live, err := (*f.env.Store()).LiveDeploymentForScope(t.Context(), *f.env.AppID(), api.DefaultEnvScope)
		if err != nil || live.ID != expectedLive {
			t.Fatalf("live deployment changed: %s (%v)", live.ID, err)
		}
	}
	checkUntouched(f.v3.ID)
	if _, err := bindings.Create(t.Context(), managedpostgres.CreateBindingRequest{
		AccountID: *f.env.AcctID(), AppID: *f.env.AppID(), DatabaseID: f.sourceID,
		Scope: api.DefaultEnvScope, EnvironmentKey: "REPORTING_DATABASE_URL", Access: managedpostgres.CredentialReadWrite,
	}); err != nil {
		t.Fatal(err)
	}
	req.ExpectedPlanHash = before.PlanHash
	if res := f.do(t, http.MethodPost, path, req); res.Code != http.StatusConflict || switchProblemCode(t, res) != "restore_switch_plan_changed" {
		t.Fatalf("apply after binding drift = %d %s", res.Code, res.Body)
	}
	checkUntouched(f.v3.ID)
	fresh := preview()
	if fresh.Status != "ready" || len(fresh.Bindings) != 3 || fresh.PlanHash == before.PlanHash {
		t.Fatalf("refreshed preview = %+v", fresh)
	}
	if err := (*f.env.Store()).MarkDeploymentLive(t.Context(), f.v1.ID); err != nil {
		t.Fatal(err)
	}
	req.ExpectedPlanHash = fresh.PlanHash
	if res := f.do(t, http.MethodPost, path, req); res.Code != http.StatusConflict || switchProblemCode(t, res) != "restore_switch_plan_changed" {
		t.Fatalf("apply after release change = %d %s", res.Code, res.Body)
	}
	checkUntouched(f.v1.ID)
	fresh = preview()
	if fresh.Status != "ready" || fresh.ServingDeploymentID != f.v1.ID || fresh.PlanHash == "" {
		t.Fatalf("preview on new release = %+v", fresh)
	}
	_, token, _ := strings.Cut(fresh.PlanHash, ".")
	_, digest, _ := strings.Cut(token, ".")
	req.ExpectedPlanHash = "v1.1." + digest
	if res := f.do(t, http.MethodPost, path, req); res.Code != http.StatusConflict || switchProblemCode(t, res) != "restore_switch_plan_changed" {
		t.Fatalf("expired apply = %d %s", res.Code, res.Body)
	}
	req.ExpectedPlanHash = fresh.PlanHash
	if res := f.do(t, http.MethodPost, path, req); res.Code != http.StatusAccepted {
		t.Fatalf("apply after fresh review = %d %s", res.Code, res.Body)
	}
	blocked := preview()
	if blocked.Status != "blocked" || blocked.Code != api.CodeDatabaseSwitchInProgress || blocked.PlanHash != "" {
		t.Fatalf("active switch preview = %+v", blocked)
	}
	// A reviewed apply reports the admission blocker itself, not a plan change.
	if res := f.do(t, http.MethodPost, path, req); res.Code != http.StatusConflict || switchProblemCode(t, res) != api.CodeDatabaseSwitchInProgress {
		t.Fatalf("reviewed apply while a switch is active = %d %s", res.Code, res.Body)
	}
}

func TestRestoreSwitchPreviewKeepsPolicyOnlyEvidenceUnknown(t *testing.T) {
	f := newSwitchFixture(t, apidserver.SourceRefManagedPostgresProvider{RetentionSeconds: 3600, PolicyOnly: true})
	path := "/v1/apps/" + f.slug + "/database-switches/restore-preview"
	params := url.Values{"database_id": {f.sourceID}, "name": {"orders-policy"}, "point_in_time": {time.Now().UTC().Format(time.RFC3339Nano)}}
	res := f.do(t, http.MethodGet, path+"?"+params.Encode(), nil)
	var got api.DatabaseRestoreSwitchPreview
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &got) != nil || got.Status != "unknown" ||
		got.Code != "restore_history_bounds_unverified" || got.RestoreReadiness == nil || got.RestoreReadiness.Range != nil || got.PlanHash == "" {
		t.Fatalf("policy-only preview = %d %s", res.Code, res.Body)
	}
}

func TestRestoreSwitchPreviewBindsRehearsalEvidence(t *testing.T) {
	const probeBody = "restored orders response"
	f := newSwitchFixture(t, apidserver.SourceRefManagedPostgresProvider{RetentionSeconds: 3600})
	ctx := t.Context()
	store := *f.env.Store()
	app, err := store.AppByID(ctx, *f.env.AppID())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, f.v1.ID); err != nil {
		t.Fatal(err)
	}
	review, err := store.ReadReleaseReview(ctx, app.ID, api.DefaultEnvScope)
	if err != nil {
		t.Fatal(err)
	}
	service := *(*f.env.Srv()).ManagedPostgres()
	database, err := service.Get(ctx, app.AccountID, f.sourceID)
	if err != nil {
		t.Fatal(err)
	}
	bindings := *(*f.env.Srv()).ManagedPostgresBindings()
	members, err := bindings.List(ctx, app.AccountID, database.ID)
	if err != nil {
		t.Fatal(err)
	}
	index := slices.IndexFunc(members, func(b managedpostgres.Binding) bool {
		return b.AppID == app.ID && b.Access != managedpostgres.CredentialMigration
	})
	if index < 0 {
		t.Fatal("fixture needs a runtime binding")
	}
	member := members[index]
	id := uuid.NewString()
	now := time.Now().UTC().Truncate(time.Microsecond)
	copyID := uuid.NewSHA1(uuid.NameSpaceOID, []byte(id)).String()
	expires := now.Add(time.Minute)
	account, err := store.AccountByID(ctx, app.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := store.RuntimeAppValuesForDeployment(ctx, app.AccountID, app.ID, f.v1.ID)
	if err != nil {
		t.Fatal(err)
	}
	fence, err := state.NewRuntimeAppConfigFence(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	rehearsal, err := store.CreateAppIfUnderQuota(ctx, state.App{
		ID: copyID, AccountID: app.AccountID, OrgID: app.OrgID, Slug: api.APISandboxSlugPrefix + strings.ReplaceAll(id, "-", ""),
		PreviewOfSlug: state.APISandboxPreviewParent(app.Slug), PreviewExpiresAt: &expires, PreviewPrState: state.PreviewPrStateOpen,
		APISandboxRunID: id, APISandboxScenario: &api.APISandboxScenario{Revision: id}, RAMMB: 256, Type: state.AppTypeApp, Status: state.AppActive,
		Visibility: api.AppVisibilityInternal, PublicAuthMode: api.AppPublicAuthModeInternalOnly,
		Manifest: state.AppManifest{APISandboxRun: true, APISandboxSourceDeploymentID: f.v1.ID,
			APISandboxReplay: &state.APISandboxReplayBinding{
				ParentAppID: app.ID, ArtifactPin: state.APISandboxArtifactPin(f.v1),
				PostgresRehearsal: &state.PostgresAppRehearsalPin{
					Request: api.StartPostgresAppRehearsalRequest{Approved: true, AppID: app.ID, DeploymentID: f.v1.ID,
						ConfigurationHash: review.ConfigurationHash, SourceDatabaseID: database.ID, SourceBindingID: member.ID,
						EnvironmentKey: member.EnvironmentKey, PointInTime: now, ProbePath: "/proof", ExpectedSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(probeBody)))},
					DatabaseHash:             managedpostgres.RestoreSwitchSourceHash(database, nil),
					BindingHash:              managedpostgres.RestoreSwitchSourceHash(database, []managedpostgres.Binding{member}),
					RuntimeConfigFingerprint: fence.Fingerprint,
				},
			}},
	}, api.MustLimitsFor(account.Plan))
	if err != nil {
		t.Fatal(err)
	}
	isolated, err := store.CreateAPISandboxDeployment(ctx, app.AccountID, rehearsal.ID, f.v1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetPreviewPrState(ctx, rehearsal.ID, state.PreviewPrStateTearingDown); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	run, err := store.ClaimAPISandboxRun(ctx, at, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	run.Status, run.SandboxDeploymentID = api.APISandboxRunPassed, isolated.ID
	if err := store.AppendAPISandboxRunStep(ctx, run, api.APISandboxRunStep{Kind: "postgres_rehearsal", HTTPStatus: http.StatusOK}, at); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishAPISandboxRun(ctx, run, at); err != nil {
		t.Fatal(err)
	}
	path := "/v1/apps/" + app.Slug + "/database-switches"
	req := api.CreateDatabaseSwitchRequest{DatabaseID: database.ID, Name: "orders-rehearsed", PointInTime: now.Format(time.RFC3339Nano), RehearsalRunID: id}
	preview := func() api.DatabaseRestoreSwitchPreview {
		t.Helper()
		query := url.Values{"database_id": {req.DatabaseID}, "name": {req.Name}, "point_in_time": {req.PointInTime}, "rehearsal_run_id": {req.RehearsalRunID}}
		response := f.do(t, http.MethodGet, path+"/restore-preview?"+query.Encode(), nil)
		var out api.DatabaseRestoreSwitchPreview
		if err := json.Unmarshal(response.Body.Bytes(), &out); err != nil || response.Code != http.StatusOK || out.Rehearsal == nil {
			t.Fatalf("preview = %d %s (%v)", response.Code, response.Body, err)
		}
		return out
	}
	if out := preview(); out.Code != "restore_rehearsal_cleanup_pending" || out.PlanHash != "" || out.Rehearsal.HTTPStatus != http.StatusOK {
		t.Fatalf("a passing probe with incomplete cleanup must block review: %+v", out)
	}
	if _, err := store.SoftDeleteAppCascade(ctx, rehearsal.ID); err != nil {
		t.Fatal(err)
	}
	fresh := preview()
	if fresh.Rehearsal.Status != "matched" || fresh.PlanHash == "" {
		t.Fatalf("completed rehearsal did not support review: %+v", fresh)
	}
	if result := f.do(t, http.MethodPost, path, req); result.Code != http.StatusBadRequest {
		t.Fatalf("unreviewed apply accepted evidence: %d %s", result.Code, result.Body)
	}
	req.ExpectedPlanHash = fresh.PlanHash
	replaced := req
	replaced.RehearsalRunID = ""
	if res := f.do(t, http.MethodPost, path, replaced); res.Code != http.StatusConflict || switchProblemCode(t, res) != "restore_switch_plan_changed" {
		t.Fatalf("apply without reviewed evidence = %d %s", res.Code, res.Body)
	}
	req.PointInTime = now.Add(-time.Microsecond).Format(time.RFC3339Nano)
	if out := preview(); out.Code != "restore_rehearsal_point_changed" || out.PlanHash != "" {
		t.Fatalf("point drift did not block the rehearsal review: %+v", out)
	}
	if res := f.do(t, http.MethodPost, path, req); res.Code != http.StatusConflict || switchProblemCode(t, res) != "restore_rehearsal_point_changed" {
		t.Fatalf("apply after point drift = %d %s", res.Code, res.Body)
	}
	req.PointInTime = now.Format(time.RFC3339Nano)
	req.ExpectedRehearsalTarget = &api.DatabaseRestoreSwitchTarget{AppID: fresh.AppID, DeploymentID: fresh.ServingDeploymentID}
	tampered := *req.ExpectedRehearsalTarget
	tampered.AppID = uuid.NewString()
	wrongTarget := req
	wrongTarget.ExpectedRehearsalTarget = &tampered
	if res := f.do(t, http.MethodPost, path, wrongTarget); res.Code != http.StatusConflict || switchProblemCode(t, res) != "restore_switch_plan_changed" {
		t.Fatalf("apply with a different reviewed app ID = %d %s", res.Code, res.Body)
	}
	res := f.do(t, http.MethodPost, path, req)
	var sw api.DatabaseSwitch
	if res.Code != http.StatusAccepted || json.Unmarshal(res.Body.Bytes(), &sw) != nil || sw.ID == "" {
		t.Fatalf("apply with reviewed evidence = %d %s", res.Code, res.Body)
	}
	verifyRehearsedRestoreSwitch(t, f, sw.ID, id, probeBody, member)
}

func verifyRehearsedRestoreSwitch(t *testing.T, f switchFixture, switchID, runID, probeBody string, source managedpostgres.Binding) {
	t.Helper()
	ctx := t.Context()
	store := *f.env.Store()
	server := *f.env.Srv()
	bindings := *server.ManagedPostgresBindings()
	accountID, appID := *f.env.AcctID(), *f.env.AppID()
	path := "/v1/apps/" + f.slug + "/database-switches/" + switchID + "/restore/verification"
	deployToken, deployTokenHash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAPIKey(ctx, accountID, deployTokenHash, "deploy without PostgreSQL read", []string{api.ScopeDeployWrite}); err != nil {
		t.Fatal(err)
	}
	if res := f.env.PostWithHeaders(t, path, nil, map[string]string{"Authorization": "Bearer " + deployToken}); res.Code != http.StatusForbidden {
		t.Fatalf("deploy scope without PostgreSQL read verified the switch: %d %s", res.Code, res.Body)
	}
	var probes atomic.Int32
	var targetBindingID atomic.Value
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempt := probes.Add(1)
		var request api.DeploymentResponseCheckRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Path != "/proof" ||
			request.AppID != appID || request.Scope != api.DefaultEnvScope ||
			r.URL.Query().Get("deployment_id") != f.v1.ID || request.Method != "" && request.Method != http.MethodGet {
			t.Errorf("wrong verification probe: %s %+v (%v)", r.URL, request, err)
		}
		body := probeBody
		switch attempt {
		case 2:
			body = "different orders response"
		case 3:
			if _, err := bindings.Delete(r.Context(), accountID, targetBindingID.Load().(string)); err != nil {
				t.Errorf("remove the binding during the probe: %v", err)
			}
		}
		_ = json.NewEncoder(w).Encode(api.DeploymentResponseCheckResult{
			AppID: appID, DeploymentID: f.v1.ID, Scope: api.DefaultEnvScope,
			InstanceID: uuid.NewString(), HTTPStatus: http.StatusOK, Body: body,
		})
	}))
	defer gateway.Close()
	server.WithGatewaydControlURL(gateway.URL)

	readToken, readTokenHash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAPIKey(ctx, accountID, readTokenHash, "restore verification reader", []string{api.ScopeAppsRead, api.ScopeManagedPostgresRead}); err != nil {
		t.Fatal(err)
	}
	readStatus := func(wantProbes int32, query string) api.PostgresRestoreSwitchStatus {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path+query, nil)
		req.Header.Set("Authorization", "Bearer "+readToken)
		res := httptest.NewRecorder()
		(*f.env.H()).ServeHTTP(res, req)
		var out api.PostgresRestoreSwitchStatus
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &out) != nil ||
			out.App != f.slug || out.Switch.ID != switchID || probes.Load() != wantProbes {
			t.Fatalf("read status = %d %s, probe calls = %d", res.Code, res.Body, probes.Load())
		}
		return out
	}
	if out := readStatus(0, ""); out.LatestAttempt != nil || out.LastPass != nil || out.Check != nil {
		t.Fatalf("a new switch acquired verification receipts: %+v", out)
	}
	check := func(phase, status, code string, wantProbes int32) api.PostgresRestoreSwitchVerification {
		t.Helper()
		res := f.do(t, http.MethodPost, path, nil)
		var out api.PostgresRestoreSwitchVerification
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &out) != nil ||
			out.SwitchID != switchID || out.RehearsalRunID != runID || out.SwitchPhase != phase ||
			out.Verification.Status != status || out.Verification.Code != code || out.AttemptID == "" || out.AttemptedAt == nil ||
			probes.Load() != wantProbes || strings.Contains(res.Body.String(), probeBody) ||
			strings.Contains(res.Body.String(), "different orders response") {
			t.Fatalf("verification = %d %s, probe calls = %d", res.Code, res.Body, probes.Load())
		}
		if status == api.RestoreSwitchVerificationPassed &&
			(out.Verification.CheckedAt == nil || out.Verification.EnvironmentKey != source.EnvironmentKey ||
				out.Verification.HTTPStatus != http.StatusOK || out.Verification.ContentCheck != "passed") {
			t.Fatalf("successful verification lost probe evidence: %+v", out)
		}
		return out
	}
	check(state.DatabaseSwitchRestoring, api.RestoreSwitchVerificationPending, "restore_switch_pending", 0)

	target, err := (*server.ManagedPostgres()).FindByName(ctx, accountID, "restore-target")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	claimed, err := store.ClaimDueDatabaseSwitches(ctx, "verification-test", now, now.Add(time.Minute), 1)
	if err != nil || len(claimed) != 1 || claimed[0].ID != switchID || claimed[0].RehearsalRunID != runID {
		t.Fatalf("the switch did not retain the rehearsal: %+v (%v)", claimed, err)
	}
	done := claimed[0]
	done.Phase, done.TargetDatabaseID, done.CutoverID = state.DatabaseSwitchCompleted, target.ID, uuid.NewString()
	done.ActivatedAt, done.ReleaseSwitchedAt, done.FinishedAt = &now, &now, &now
	if _, err := store.SaveDatabaseSwitch(ctx, done, now); err != nil {
		t.Fatal(err)
	}
	check(state.DatabaseSwitchCompleted, api.RestoreSwitchVerificationStale, "restore_switch_binding_changed", 0)
	if _, err := bindings.Delete(ctx, accountID, source.ID); err != nil {
		t.Fatal(err)
	}
	bound, err := bindings.Create(ctx, managedpostgres.CreateBindingRequest{
		AccountID: accountID, AppID: appID, DatabaseID: target.ID, Scope: source.Scope,
		EnvironmentKey: source.EnvironmentKey, Access: source.Access,
	})
	if err != nil || bound.State != managedpostgres.BindingStateReady {
		t.Fatalf("publish target binding: %+v (%v)", bound, err)
	}
	targetBindingID.Store(bound.ID)
	passed := check(state.DatabaseSwitchCompleted, api.RestoreSwitchVerificationPassed, "restore_switch_probe_matched", 1)
	fresh := readStatus(1, "?max_age=30m")
	if fresh.Check == nil || !fresh.Check.Passed || fresh.Check.EvidenceAttemptID != passed.AttemptID {
		t.Fatalf("a fresh passing receipt did not qualify: %+v", fresh.Check)
	}
	const currentGate = "?max_age=30m&require_current=true"
	if out := readStatus(1, currentGate); out.Check == nil || !out.Check.Passed || !out.Check.RequireCurrent ||
		out.Check.CurrentTarget != api.RestoreSwitchCurrentTargetMatched {
		t.Fatalf("current target did not qualify: %+v", out.Check)
	}
	const runtimeKey = "RECOVERY_PROBE_MODE"
	const runtimeValue = "updated-without-a-deploy"
	if err := store.UpsertAppEnv(ctx, accountID, appID, runtimeKey, runtimeValue); err != nil {
		t.Fatal(err)
	}
	if out := readStatus(1, currentGate); out.Check == nil || out.Check.Passed ||
		out.Check.Code != "restore_switch_target_changed" || out.Check.CurrentTarget != api.RestoreSwitchCurrentTargetChanged ||
		out.LastPass == nil || out.LastPass.AttemptID != passed.AttemptID {
		t.Fatalf("runtime configuration changed without invalidating current proof: %+v", out)
	}
	if err := store.DeleteAppEnv(ctx, accountID, appID, runtimeKey); err != nil {
		t.Fatal(err)
	}
	if _, err := bindings.Delete(ctx, accountID, bound.ID); err != nil {
		t.Fatal(err)
	}
	rebound, err := bindings.Create(ctx, managedpostgres.CreateBindingRequest{
		AccountID: accountID, AppID: appID, DatabaseID: source.DatabaseID, Scope: source.Scope,
		EnvironmentKey: source.EnvironmentKey, Access: source.Access,
	})
	if err != nil || rebound.State != managedpostgres.BindingStateReady {
		t.Fatalf("rebind app to the source: %+v (%v)", rebound, err)
	}
	drift := readStatus(1, currentGate)
	if drift.Check == nil || drift.Check.Passed || drift.Check.CurrentTarget != api.RestoreSwitchCurrentTargetChanged ||
		drift.Check.Code != "restore_switch_binding_changed" || drift.Check.EvidenceAttemptID != "" ||
		drift.LatestAttempt == nil || drift.LatestAttempt.AttemptID != passed.AttemptID ||
		drift.LastPass == nil || drift.LastPass.AttemptID != passed.AttemptID {
		t.Fatalf("rebind did not block the current gate with both receipts visible: %+v", drift)
	}
	if out := readStatus(1, "?max_age=30m"); out.Check == nil || !out.Check.Passed || out.Check.RequireCurrent {
		t.Fatalf("historical gate changed after opting in on a different request: %+v", out.Check)
	}
	if _, err := bindings.Delete(ctx, accountID, rebound.ID); err != nil {
		t.Fatal(err)
	}
	bound, err = bindings.Create(ctx, managedpostgres.CreateBindingRequest{
		AccountID: accountID, AppID: appID, DatabaseID: target.ID, Scope: source.Scope,
		EnvironmentKey: source.EnvironmentKey, Access: source.Access,
	})
	if err != nil || bound.State != managedpostgres.BindingStateReady {
		t.Fatalf("republish target binding: %+v (%v)", bound, err)
	}
	targetBindingID.Store(bound.ID)
	// A new ready binding to the same restored database needs a new probe.
	if out := readStatus(1, currentGate); out.Check == nil || out.Check.Passed ||
		out.Check.Code != "restore_switch_target_changed" || out.Check.CurrentTarget != api.RestoreSwitchCurrentTargetChanged {
		t.Fatalf("replacement binding reused a probe against the previous binding: %+v", out.Check)
	}
	failed := check(state.DatabaseSwitchCompleted, api.RestoreSwitchVerificationFailed, "restore_switch_probe_body_mismatch", 2)
	if out := readStatus(2, "?max_age=30m"); out.Check == nil || out.Check.Passed ||
		out.Check.Code != "restore_switch_verification_failed" || out.Switch.Phase != state.DatabaseSwitchCompleted || out.LatestAttempt == nil ||
		out.LatestAttempt.AttemptID != failed.AttemptID || out.LatestAttempt.Verification.Status != api.RestoreSwitchVerificationFailed ||
		out.LastPass == nil || out.LastPass.AttemptID != passed.AttemptID || out.LastPass.Verification.Status != api.RestoreSwitchVerificationPassed {
		t.Fatalf("a failed retry erased or replaced the passing receipt: %+v", out)
	}
	check(state.DatabaseSwitchCompleted, api.RestoreSwitchVerificationStale, "restore_switch_binding_changed", 3)
}

func TestRestoreSwitchEvidenceExpiresDuringCurrentTargetCheck(t *testing.T) {
	checkedAt := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	clock := checkedAt.Add(59 * time.Minute)
	deployment, database := uuid.NewString(), uuid.NewString()
	status := api.PostgresRestoreSwitchStatus{
		Switch: api.DatabaseSwitch{Phase: "completed", TargetDeploymentID: deployment, TargetDatabaseID: database},
		LatestAttempt: &api.PostgresRestoreSwitchVerification{
			DeploymentID: deployment, TargetDatabaseID: database, AttemptID: uuid.NewString(), AttemptedAt: &checkedAt,
			Verification: api.PostgresRestoreSwitchProbe{Status: api.RestoreSwitchVerificationPassed, CheckedAt: &checkedAt},
		},
	}
	check := apidserver.EvaluateRestoreSwitchVerificationForTest(status, time.Hour, func() time.Time { return clock }, func(check *api.PostgresRestoreSwitchCheck) {
		if !check.Passed {
			t.Fatalf("fresh receipt did not reach target confirmation: %+v", check)
		}
		check.RequireCurrent, check.CurrentTarget = true, api.RestoreSwitchCurrentTargetMatched
		clock = clock.Add(2 * time.Minute)
	})
	if check.Passed || !check.RequireCurrent || check.Status != "stale" || check.Code != "restore_switch_verification_expired" ||
		check.EvidenceAttemptID != "" || check.EvidenceAgeSeconds == nil || *check.EvidenceAgeSeconds != 3660 || !check.EvaluatedAt.Equal(clock) {
		t.Fatalf("expired switch evidence qualified: %+v", check)
	}
}
