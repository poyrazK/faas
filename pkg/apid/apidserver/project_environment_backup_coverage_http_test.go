//go:build !no_pg

package apidserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestProjectEnvironmentBackupCoverageHTTP(t *testing.T) {
	ctx := t.Context()
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	pool, store, account := *e.Pool(), *e.Store(), *e.Acct()
	createEnv := func(t *testing.T, slug, orgID string) state.ProjectEnvironment {
		t.Helper()
		project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, OrgID: orgID, Slug: slug})
		if err != nil {
			t.Fatal(err)
		}
		env, err := store.ProjectEnvironmentBySlug(ctx, project.AccountID, project.ID, "production")
		if err != nil {
			t.Fatal(err)
		}
		return env
	}
	env, unmonitored := createEnv(t, "shop", ""), createEnv(t, "catalog", "")
	if _, err := pool.Exec(ctx, "UPDATE accounts SET email_verified_at=now() WHERE id=$1", account.ID); err != nil {
		t.Fatal(err)
	}
	service, catalog, registry := newRestoreDrillAPIService(t, pool, &restoreDrillAPIProvider{}, time.Now)
	bindings, err := managedpostgres.NewBindingService(registry, catalog, catalog, customRolesAPISink{}, managedpostgres.BindingServiceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	(*e.S()).WithManagedPostgres(service, nil, bindings, nil, nil, nil)
	db, err := service.Create(ctx, managedpostgres.CreateRequest{AccountID: account.ID, Name: "orders", Spec: graceTestSpec(managedpostgres.ClassDevelopment)})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: env.ProjectID, Slug: "shop-api", WorkloadName: "api", Type: state.AppTypeApp, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	// Production without a release graph or serving deployment uses the default scope.
	_, created, err := catalog.ReserveBinding(ctx, managedpostgres.Binding{
		ID: uuid.NewString(), AccountID: account.ID, AppID: app.ID, DatabaseID: db.ID,
		Scope: state.DefaultEnvScope, EnvironmentKey: "DATABASE_URL", Access: managedpostgres.CredentialReadWrite,
		State: managedpostgres.BindingStateProvisioning, CredentialGeneration: 1, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil || !created {
		t.Fatalf("reserve binding: %v (%t)", err, created)
	}
	deliver, verify := backupCheckEvidenceFixture(t, pool, db, time.Now)
	archive, captured := uuid.NewString(), now.Add(-2*time.Hour)
	delivered := captured.Add(time.Minute)
	deliver(archive, delivered)
	verify(archive, "passed", captured, delivered, delivered.Add(time.Minute))

	path := "/v1/projects/environments/backup-coverage"
	readPage := func(params string, headers map[string]string) api.ProjectEnvironmentBackupCoveragePage {
		t.Helper()
		rec := e.Do(t, http.MethodGet, path+params, nil, headers)
		var page api.ProjectEnvironmentBackupCoveragePage
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" ||
			json.Unmarshal(rec.Body.Bytes(), &page) != nil || !page.CoverageComplete {
			t.Fatalf("read coverage: %d %s", rec.Code, rec.Body)
		}
		return page
	}
	item := func(target state.ProjectEnvironment, status api.ProjectEnvironmentBackupCoverageStatus, reason string) api.ProjectEnvironmentBackupCoverageItem {
		t.Helper()
		page := readPage("?environment_id="+target.ID, nil)
		if len(page.Items) != 1 || page.Items[0].EnvironmentID != target.ID || page.Items[0].Status != status ||
			page.Items[0].Reason != reason || page.Counts[status] != 1 || page.NextCursor != "" {
			t.Fatalf("expected %s/%s: %+v", status, reason, page)
		}
		return page.Items[0]
	}
	setPolicy := func(age int64) {
		t.Helper()
		warn := int64(14400)
		rec := e.Do(t, http.MethodPatch, "/v1/projects/shop/environments/production", api.UpdateProjectEnvironmentRequest{
			PromotionBackupMaxAgeSeconds: &age, PromotionBackupWarnBeforeSeconds: &warn,
		}, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("save policy: %d %s", rec.Code, rec.Body)
		}
	}
	inactive := item(unmonitored, api.BackupCoverageUnmonitored, "backup_policy_disabled")
	if inactive.FollowUp.Code != "inspect_environment_backup_policy" || inactive.FollowUp.MCPTool != "" {
		t.Fatalf("unmonitored environment returned an unusable check: %+v", inactive.FollowUp)
	}
	setPolicy(86400)
	item(env, api.BackupCoverageUnknown, "awaiting_first_evaluation")
	(*e.S()).SweepEnvironmentBackupAlerts(ctx, time.Now().UTC())
	healthy := item(env, api.BackupCoverageHealthy, "backup_fresh")
	if healthy.LastAttemptedAt == nil || healthy.LastSuccessfulCheckAt == nil ||
		!healthy.LastAttemptedAt.Equal(*healthy.LastSuccessfulCheckAt) || healthy.NextCheckAt == nil ||
		!healthy.NextCheckAt.Equal(healthy.LastAttemptedAt.Add(time.Minute)) ||
		healthy.FreshUntil == nil || !healthy.FreshUntil.Equal(captured.Add(24*time.Hour)) ||
		len(healthy.Workloads) != 1 || healthy.Workloads[0].AppID != app.ID {
		t.Fatalf("incomplete successful evidence: %+v", healthy)
	}

	first := readPage("?limit=1", nil)
	if len(first.Items) != 1 || first.NextCursor == "" {
		t.Fatalf("missing first page boundary: %+v", first)
	}
	second := readPage("?limit=1&cursor="+first.NextCursor, nil)
	if len(second.Items) != 1 || second.Items[0].EnvironmentID == first.Items[0].EnvironmentID || second.NextCursor != "" {
		t.Fatalf("invalid continuation: %+v", second)
	}
	if rec := e.Do(t, http.MethodGet, "/v1/projects/environments/backup-alerts?cursor="+first.NextCursor, nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("coverage cursor reused by the alert list: %d %s", rec.Code, rec.Body)
	}
	token, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	key, err := store.CreateAPIKey(ctx, account.ID, hash, "coverage-reader", []string{api.ScopeAgent, api.ScopeProjectEnvironmentRead, api.ScopeManagedPostgresRead})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.(state.KeyProjectLimitStore).SetAPIKeyProjectLimit(ctx, key.ID, []string{env.ProjectID}); err != nil {
		t.Fatal(err)
	}
	limited := readPage("?limit=1", map[string]string{"Authorization": "Bearer " + token})
	if len(limited.Items) != 1 || limited.Items[0].EnvironmentID != env.ID || limited.NextCursor != "" || len(limited.Counts) != 1 {
		t.Fatalf("project limit did not apply before counting and pagination: %+v", limited)
	}

	if _, err := pool.Exec(ctx, "UPDATE project_environment_backup_alert_schedules SET evaluate_at=clock_timestamp() WHERE environment_id=$1", env.ID); err != nil {
		t.Fatal(err)
	}
	unavailable := errors.New("fixture catalog outage")
	err = store.(state.ProjectEnvironmentBackupAlertStore).EvaluateProjectEnvironmentBackupAlert(ctx, time.Now().UTC(),
		func(context.Context, sqlc.DBTX, state.ProjectEnvironmentBackupAlertTarget, []state.App, bool) (state.ProjectEnvironmentBackupEvaluation, error) {
			return state.ProjectEnvironmentBackupEvaluation{}, unavailable
		})
	if !errors.Is(err, unavailable) || !errors.Is(err, state.ErrProjectEnvironmentBackupAlertCheckFailed) {
		t.Fatalf("catalog failure was lost: %v", err)
	}
	failed := item(env, api.BackupCoverageUnknown, "evaluation_failed")
	if failed.LastAttemptedAt == nil || failed.LastSuccessfulCheckAt == nil ||
		!failed.LastAttemptedAt.After(*failed.LastSuccessfulCheckAt) || !failed.LastSuccessfulCheckAt.Equal(*healthy.LastSuccessfulCheckAt) || failed.FreshUntil != nil {
		t.Fatalf("failure erased the prior check or held on to its deadline: %+v", failed)
	}

	t.Run("timed out check leaves later checks runnable", func(t *testing.T) {
		age, warn := int64(86400), int64(14400)
		if _, err := store.UpdateProjectEnvironmentProtectionSettings(ctx, account.ID, unmonitored.ProjectID, unmonitored.Slug,
			state.ProjectEnvironmentProtectionUpdate{BackupMaxAgeSeconds: &age, BackupWarnBeforeSeconds: &warn}); err != nil {
			t.Fatal(err)
		}
		checkAt := time.Now().UTC().Truncate(time.Microsecond)
		if _, err := pool.Exec(ctx, `UPDATE project_environment_backup_alert_schedules
			SET evaluate_at=$3::timestamptz - CASE WHEN environment_id=$1 THEN interval '2 seconds' ELSE interval '1 second' END
			WHERE environment_id IN ($1,$2)`, env.ID, unmonitored.ID, checkAt); err != nil {
			t.Fatal(err)
		}
		alerts := store.(state.ProjectEnvironmentBackupAlertStore)
		evalCtx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		evaluated := ""
		err := alerts.EvaluateProjectEnvironmentBackupAlert(evalCtx, checkAt, func(ctx context.Context, db sqlc.DBTX,
			target state.ProjectEnvironmentBackupAlertTarget, _ []state.App, _ bool) (state.ProjectEnvironmentBackupEvaluation, error) {
			evaluated = target.Environment.ID
			_, err := db.Exec(ctx, "SELECT pg_sleep(10)")
			return state.ProjectEnvironmentBackupEvaluation{}, err
		})
		if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, state.ErrProjectEnvironmentBackupAlertCheckFailed) || evaluated != env.ID {
			t.Fatalf("oldest evaluation = %s, %v", evaluated, err)
		}
		timedOut := item(env, api.BackupCoverageUnknown, "evaluation_failed")
		if timedOut.LastAttemptedAt == nil || !timedOut.LastAttemptedAt.Equal(checkAt) ||
			timedOut.LastSuccessfulCheckAt == nil || !timedOut.LastSuccessfulCheckAt.Equal(*healthy.LastSuccessfulCheckAt) ||
			timedOut.NextCheckAt == nil || !timedOut.NextCheckAt.After(checkAt) {
			t.Fatalf("timeout did not preserve prior evidence and schedule retry: %+v", timedOut)
		}
		evaluated = ""
		err = alerts.EvaluateProjectEnvironmentBackupAlert(t.Context(), checkAt, func(_ context.Context, _ sqlc.DBTX,
			target state.ProjectEnvironmentBackupAlertTarget, _ []state.App, _ bool) (state.ProjectEnvironmentBackupEvaluation, error) {
			evaluated = target.Environment.ID
			return state.ProjectEnvironmentBackupEvaluation{Status: api.BackupCoverageNotApplicable}, nil
		})
		if err != nil || evaluated != unmonitored.ID {
			t.Fatalf("next evaluation = %s, %v, want %s", evaluated, err, unmonitored.ID)
		}
	})

	setPolicy(172800)
	changed := item(env, api.BackupCoverageUnknown, "evaluation_policy_changed")
	if changed.LastSuccessfulCheckAt != nil || changed.PolicyRevision == healthy.PolicyRevision {
		t.Fatalf("changed policy inherited prior evidence: %+v", changed)
	}
	(*e.S()).SweepEnvironmentBackupAlerts(ctx, time.Now().UTC())
	item(env, api.BackupCoverageHealthy, "backup_fresh")
	if _, err := pool.Exec(ctx, `UPDATE project_environment_backup_alert_schedules
		SET evaluate_at=evaluate_at-interval '2 minutes', last_attempted_at=last_attempted_at-interval '2 minutes',
		    last_successful_check_at=last_successful_check_at-interval '2 minutes' WHERE environment_id=$1`, env.ID); err != nil {
		t.Fatal(err)
	}
	item(env, api.BackupCoverageOverdue, "evaluation_overdue")

	t.Run("organization scope", func(t *testing.T) {
		org, err := store.CreateOrg(ctx, state.Org{Slug: "coverage-team", Name: "Coverage Team", Plan: api.PlanPro})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.AddOrgMember(ctx, org.ID, account.ID, state.OrgRoleOwner, nil); err != nil {
			t.Fatal(err)
		}
		company := createEnv(t, "team-shop", org.ID)
		token, hash, err := api.GenerateAPIKey()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateOrgAPIKey(ctx, org.ID, account.ID, hash, "org-coverage-reader", []string{
			api.ScopeProjectEnvironmentRead, api.ScopeManagedPostgresRead,
		}, nil); err != nil {
			t.Fatal(err)
		}
		headers := map[string]string{"Authorization": "Bearer " + token}
		orgPath := "/v1/orgs/" + org.Slug + "/projects/environments/backup-coverage"
		rec := e.Do(t, http.MethodGet, orgPath, nil, headers)
		var page api.ProjectEnvironmentBackupCoveragePage
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &page) != nil || !page.CoverageComplete ||
			len(page.Items) != 1 || page.Items[0].EnvironmentID != company.ID || page.Counts[api.BackupCoverageUnmonitored] != 1 {
			t.Fatalf("organization coverage escaped its scope: %d %s", rec.Code, rec.Body)
		}
		if rec := e.Do(t, http.MethodGet, orgPath+"?cursor="+first.NextCursor, nil, headers); rec.Code != http.StatusBadRequest {
			t.Fatalf("personal cursor reached organization coverage: %d %s", rec.Code, rec.Body)
		}

		peer, err := store.CreateAccount(ctx, "coverage-peer@example.com", api.PlanPro)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.AddOrgMember(ctx, org.ID, peer.ID, state.OrgRoleAdmin, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, "UPDATE accounts SET email_verified_at=now() WHERE id=$1", peer.ID); err != nil {
			t.Fatal(err)
		}
		age, warn := int64(86400), int64(14400)
		if _, err := store.UpdateProjectEnvironmentProtectionSettings(ctx, account.ID, company.ProjectID, company.Slug,
			state.ProjectEnvironmentProtectionUpdate{BackupMaxAgeSeconds: &age, BackupWarnBeforeSeconds: &warn}); err != nil {
			t.Fatal(err)
		}

		checkSubjects := func(want ...state.ProjectEnvironmentBackupAlertSubject) {
			t.Helper()
			checkAt := time.Now().UTC()
			if _, err := pool.Exec(ctx, `UPDATE project_environment_backup_alert_schedules
				SET evaluate_at=$2::timestamptz - interval '1 hour' WHERE environment_id=$1`, company.ID, checkAt); err != nil {
				t.Fatal(err)
			}
			var selected state.ProjectEnvironmentBackupAlertTarget
			err := store.(state.ProjectEnvironmentBackupAlertStore).EvaluateProjectEnvironmentBackupAlert(ctx, checkAt,
				func(_ context.Context, _ sqlc.DBTX, target state.ProjectEnvironmentBackupAlertTarget, _ []state.App, _ bool) (state.ProjectEnvironmentBackupEvaluation, error) {
					selected = target
					return state.ProjectEnvironmentBackupEvaluation{Status: api.BackupCoverageNotApplicable}, nil
				})
			if err != nil || selected.Environment.ID != company.ID || !slices.Equal(selected.Subjects, want) {
				t.Fatalf("selected environment %s and subjects %+v, want %s and %+v: %v", selected.Environment.ID, selected.Subjects, company.ID, want, err)
			}
		}
		firstOwner := state.ProjectEnvironmentBackupAlertSubject{AccountID: account.ID, Plan: string(account.Plan), OwnerEmail: account.Email}
		peerSubject := state.ProjectEnvironmentBackupAlertSubject{AccountID: peer.ID, Plan: string(peer.Plan)}
		checkSubjects(firstOwner, peerSubject)

		actor := uuid.MustParse(account.ID)
		if _, _, err := store.(state.OrgOwnerAddStore).AddOrgOwnerWithActivity(ctx, org.ID, peer.ID, state.OrgActivity{
			OrgID: uuid.MustParse(org.ID), Kind: "org.owner.added", ActorType: state.OrgActivityActorUser,
			ActorAccountID: &actor, ActorLabel: account.Email, ResourceType: "member", ResourceLabel: peer.Email,
			SourceType: "org.owner.added", SourceID: peer.ID, Data: []byte(`{}`),
		}); err != nil {
			t.Fatal(err)
		}
		peerSubject.OwnerEmail = peer.Email
		checkSubjects(firstOwner, peerSubject)
		if _, err := pool.Exec(ctx, "UPDATE accounts SET email_verified_at=NULL WHERE id=$1", account.ID); err != nil {
			t.Fatal(err)
		}
		checkSubjects(peerSubject)
	})
}
