//go:build !no_pg

package apidserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

type restoreDrillAPIProvider struct {
	branchAPIProvider
	retentionErr      error
	retentionSeconds  int64
	oldestRecoverable time.Time
	schemaColumnType  string
}

func (p *restoreDrillAPIProvider) QueryReadOnly(_ context.Context, req managedpostgres.ReadOnlyQueryRequest) (managedpostgres.ReadOnlyQueryResult, error) {
	if req.SQL == api.ManagedPostgresSchemaSQL || req.SQL == api.ManagedPostgresRelationSchemaSQL || req.SQL == api.ManagedPostgresMigrationSchemaSQL {
		if p.schemaColumnType == "" {
			return managedpostgres.ReadOnlyQueryResult{}, managedpostgres.ErrUnavailable
		}
		records := [][]string{{"schema", "", "public", ""}, {"relation", "orders", "", "r"}, {"column", "orders", "id", p.schemaColumnType}}
		if req.SQL == api.ManagedPostgresMigrationSchemaSQL {
			records = append(records, []string{"relation_identity", "orders", "", "12345"})
		}
		result := managedpostgres.ReadOnlyQueryResult{RowCount: len(records)}
		for _, name := range []string{"kind", "relation", "name", "definition"} {
			result.Columns = append(result.Columns, managedpostgres.QueryColumn{Name: name, Type: "text"})
		}
		for _, record := range records {
			row := make([]*string, len(record))
			for i := range record {
				row[i] = &record[i]
			}
			result.Rows = append(result.Rows, row)
		}
		return result, nil
	}
	if strings.HasPrefix(req.ProviderResourceID, "PRIVATE_BRANCH_") && req.RestoreDrillTable == `"public"."orders"` &&
		slices.Equal(req.Arguments, []string{"fixture-101"}) {
		found := "t"
		return managedpostgres.ReadOnlyQueryResult{Rows: [][]*string{{&found}}, RowCount: 1}, nil
	}
	if !strings.HasPrefix(req.ProviderResourceID, "PRIVATE_BRANCH_") || req.SQL != "SELECT 1" {
		return managedpostgres.ReadOnlyQueryResult{}, managedpostgres.ErrInvalid
	}
	return managedpostgres.ReadOnlyQueryResult{}, nil
}

func (*restoreDrillAPIProvider) Delete(_ context.Context, req managedpostgres.DeleteRequest) (managedpostgres.DeleteResult, error) {
	if !strings.HasPrefix(req.ProviderResourceID, "PRIVATE_BRANCH_") {
		return managedpostgres.DeleteResult{}, managedpostgres.ErrInvalid
	}
	return managedpostgres.DeleteResult{Done: true}, nil
}

func (p *restoreDrillAPIProvider) ObserveHistoryRetention(context.Context, string) (managedpostgres.HistoryRetentionObservation, error) {
	return managedpostgres.HistoryRetentionObservation{Scope: "PRIVATE_SCOPE", Seconds: p.retentionSeconds, OldestRecoverableAt: p.oldestRecoverable}, p.retentionErr
}

func (*restoreDrillAPIProvider) SetHistoryRetention(context.Context, string, int64) error {
	panic("drill planning tried to change retention")
}

func newRestoreDrillAPIService(t *testing.T, pool *pgxpool.Pool, provider *restoreDrillAPIProvider, now func() time.Time) (*managedpostgres.Service, *managedpostgres.PostgresStore, *managedpostgres.Registry) {
	t.Helper()
	registry, err := managedpostgres.NewRegistry(managedpostgres.Config{
		DefaultRegion: "us-east-1", MaxDatabasesPerAccount: 3, Defaults: map[string]string{"us-east-1": "fixture"},
		Backends: []managedpostgres.BackendConfig{{ID: "fixture", Driver: "fixture", Region: "us-east-1", Namespace: "test"}},
	}, func(string) string { return "" }, map[string]managedpostgres.Factory{
		"fixture": func(managedpostgres.BackendConfig, func(string) string) (managedpostgres.Provider, error) {
			return provider, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	store, err := managedpostgres.NewPostgresStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	service, err := managedpostgres.NewService(registry, store, managedpostgres.ServiceOptions{
		ProvisioningEnabled: func() bool { return true }, Now: now,
		MaxBranchesPerAccount:      func(context.Context, string) (int, error) { return 1, nil },
		AdmitScheduledRestoreDrill: func(context.Context, string, managedpostgres.Database) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return service, store, registry
}

func TestManagedPostgresRestoreDrillHTTP(t *testing.T) {
	ctx := t.Context()
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	account := (*e.Acct()).ID
	if err := (*e.Store()).MarkAccountEmailVerified(ctx, account); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	clock := now.Add(-time.Minute)
	provider := &restoreDrillAPIProvider{retentionSeconds: 60 * 60, oldestRecoverable: clock}
	service, _, _ := newRestoreDrillAPIService(t, *e.Pool(), provider, func() time.Time { return clock })
	source, err := service.Create(ctx, managedpostgres.CreateRequest{AccountID: account, Name: "drill-source", Spec: graceTestSpec(managedpostgres.ClassDevelopment)})
	if err != nil {
		t.Fatalf("create drill source: %v", err)
	}
	clock = now
	(*e.S()).WithManagedPostgres(service, nil, nil, nil, nil, nil)
	dbPath := "/v1/postgres/databases/" + source.ID
	restoreDrills := dbPath + "/restore-drill-runs"
	collection := restoreDrills
	planPath := restoreDrills + "/plan"
	planDrill := func(query, status, code string) api.ManagedPostgresRestoreDrillPlan {
		t.Helper()
		rec := e.Do(t, http.MethodGet, planPath+query, nil, nil)
		var plan api.ManagedPostgresRestoreDrillPlan
		if err := json.Unmarshal(rec.Body.Bytes(), &plan); err != nil || rec.Code != http.StatusOK ||
			rec.Header().Get("Cache-Control") != "no-store" || plan.Status != status || plan.Code != code ||
			plan.SourceDatabaseID != source.ID || plan.CopyTTLSeconds != 7200 || plan.Billing != "standard_branch_usage" ||
			(plan.Status == "ready") != (len(plan.CommandArgs) > 0) ||
			(len(plan.VerificationCommandArgs) > 0) != plan.CanVerifyPolicyPoint() || strings.Contains(rec.Body.String(), "PRIVATE_") {
			t.Fatalf("plan = %d %s (%v), want %s %s", rec.Code, rec.Body, err, status, code)
		}
		return plan
	}
	if rec := e.Do(t, http.MethodGet, planPath+"?expect_table=orders", nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid table plan = %d %s", rec.Code, rec.Body)
	}
	explicitPoint := now.Add(-30 * time.Second).Format(time.RFC3339Nano)
	explicit := planDrill("?expect_table=public.orders&point_in_time="+explicitPoint, "ready", "restore_drill_ready")
	if want := []string{"gregale", "postgres", "restore-drill-run", source.ID, "--point-in-time", explicitPoint, "--expect-table", "public.orders"}; len(explicit.CommandArgs) != 12 || !slices.Equal(explicit.CommandArgs[:8], want) {
		t.Fatalf("command arguments: %v", explicit.CommandArgs)
	}
	planDrill("?point_in_time="+now.Add(-2*time.Hour).Format(time.RFC3339Nano), "blocked", "restore_drill_point_outside_window")
	provider.retentionErr = errors.New("PRIVATE_RETENTION")
	planDrill("", "unknown", "restore_window_unknown")
	provider.retentionErr = nil
	ready := planDrill("", "ready", "restore_drill_ready")
	if ready.PointInTime == nil || !ready.PointInTime.Equal(now.Add(-managedpostgres.LatestRestoreLag)) ||
		ready.BranchCapacity == nil || ready.BranchCapacity.Used != 0 || ready.BranchCapacity.Available != 1 ||
		ready.NextAction != "start_restore_drill" || len(ready.CommandArgs) != 10 || ready.CommandArgs[6] != "--run-id" {
		t.Fatalf("suggested drill plan omitted inputs: %+v", ready)
	}
	checkPath := restoreDrills + "/check"
	if rec := e.Do(t, http.MethodGet, checkPath, nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing max age = %d %s", rec.Code, rec.Body)
	}
	check := func(wantStatus string) api.ManagedPostgresRestoreDrillCheck {
		t.Helper()
		rec := e.Do(t, http.MethodGet, checkPath+"?max_age=7d", nil, nil)
		var result api.ManagedPostgresRestoreDrillCheck
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != http.StatusOK ||
			rec.Header().Get("Cache-Control") != "no-store" || result.Status != wantStatus || result.Passed != (wantStatus == "passed") ||
			result.SourceDatabaseID != source.ID || result.MaxAgeSeconds != 7*24*60*60 || strings.Contains(rec.Body.String(), "PRIVATE_") {
			t.Fatalf("check = %d %s (%v), want %s", rec.Code, rec.Body, err, wantStatus)
		}
		return result
	}
	check("missing")
	request := api.StartManagedPostgresRestoreDrillRequest{RunID: ready.CommandArgs[7], PointInTime: *ready.PointInTime}
	path := collection + "/" + request.RunID
	empty := e.Do(t, http.MethodGet, collection, nil, nil)
	var page api.ManagedPostgresRestoreDrillList
	if err := json.Unmarshal(empty.Body.Bytes(), &page); err != nil || empty.Code != http.StatusOK ||
		empty.Header().Get("Cache-Control") != "no-store" || page.Items == nil || len(page.Items) != 0 {
		t.Fatalf("empty list = %d %s (%v)", empty.Code, empty.Body, err)
	}
	provider.oldestRecoverable = now.Add(-10 * time.Second)
	planDrill("?point_in_time="+explicitPoint, "blocked", "restore_drill_point_outside_window")
	outsideHistory := request
	outsideHistory.RunID = uuid.NewString()
	outsideHistory.PointInTime = now.Add(-30 * time.Second)
	if rec := e.Do(t, http.MethodPost, collection, outsideHistory, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("point outside confirmed history = %d %s", rec.Code, rec.Body)
	}
	provider.oldestRecoverable = time.Time{}
	policyOnly := planDrill("?expect_table=public.orders&point_in_time="+explicitPoint, "unknown", "restore_history_bounds_unverified")
	args := policyOnly.VerificationCommandArgs
	wantArgs := []string{"gregale", "postgres", "restore-drill-run", source.ID, "--point-in-time", explicitPoint, "--expect-table", "public.orders", "--run-id"}
	if policyOnly.BranchCapacity == nil || policyOnly.BranchCapacity.Available != 1 || policyOnly.PointInTime == nil ||
		policyOnly.RestoreReadiness.Range != nil || len(args) != 12 || !slices.Equal(args[:9], wantArgs) ||
		uuid.Validate(args[9]) != nil || !slices.Equal(args[10:], []string{"--wait", "--json"}) {
		t.Fatalf("policy-only plan must pin a verification command without claiming restore evidence: %+v", policyOnly)
	}
	policyDefault := planDrill("", "unknown", "restore_history_bounds_unverified")
	if policyDefault.PointInTime == nil || !policyDefault.PointInTime.Equal(now.Add(-managedpostgres.LatestRestoreLag)) {
		t.Fatalf("policy-only suggested point = %+v", policyDefault)
	}
	provider.retentionSeconds = 10
	planDrill("?point_in_time="+explicitPoint, "blocked", "restore_drill_point_outside_window")
	if rec := e.Do(t, http.MethodPost, collection, outsideHistory, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("point outside the provider policy = %d %s", rec.Code, rec.Body)
	}
	provider.retentionSeconds = 60 * 60
	for _, expected := range []int{http.StatusAccepted, http.StatusOK} {
		if expected == http.StatusOK {
			provider.retentionErr = errors.New("PRIVATE_RETENTION")
		}
		rec := e.Do(t, http.MethodPost, collection, request, nil)
		if rec.Code != expected || rec.Header().Get("Location") != path || strings.Contains(rec.Body.String(), "PRIVATE_") {
			t.Fatalf("start = %d %s, want %d and status location %s", rec.Code, rec.Body, expected, path)
		}
	}
	provider.retentionErr = nil
	planDrill("", "blocked", "restore_drill_queue_full")
	additional := request
	additional.RunID = uuid.NewString()
	queueFull := e.Do(t, http.MethodPost, collection, additional, nil)
	var problem api.Problem
	if err := json.Unmarshal(queueFull.Body.Bytes(), &problem); err != nil ||
		queueFull.Code != http.StatusConflict || problem.Code != "restore_drill_queue_full" {
		t.Fatalf("full restore-drill queue = %d %s (%v)", queueFull.Code, queueFull.Body, err)
	}
	pending := check("pending")
	if pending.LatestAttempt == nil || pending.LatestAttempt.RunID != request.RunID {
		t.Fatalf("pending check omitted the latest attempt: %+v", pending)
	}
	briefPath := restoreDrills + "/recovery-status"
	if rec := e.Do(t, http.MethodGet, briefPath+"?max_age=0s", nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid brief freshness limit = %d %s", rec.Code, rec.Body)
	}
	recoveryBrief := func(query, wantStatus string) api.ManagedPostgresRecoveryBrief {
		t.Helper()
		rec := e.Do(t, http.MethodGet, briefPath+query, nil, nil)
		var brief api.ManagedPostgresRecoveryBrief
		if err := json.Unmarshal(rec.Body.Bytes(), &brief); err != nil || rec.Code != http.StatusOK ||
			rec.Header().Get("Cache-Control") != "no-store" || brief.Database.DatabaseID != source.ID ||
			brief.Database.Status != wantStatus || brief.Database.Evidence == nil {
			t.Fatalf("recovery brief = %d %s (%v), want %s", rec.Code, rec.Body, err, wantStatus)
		}
		return brief
	}
	waiting := recoveryBrief("", "pending")
	if want := []string{"gregale", "postgres", "restore-drill-status", source.ID, request.RunID, "--json"}; waiting.Action == nil ||
		waiting.Action.RunID != request.RunID || waiting.Action.Code != "wait_for_restore_drill" || !slices.Equal(waiting.Action.CommandArgs, want) ||
		waiting.MaxAgeSeconds != 7*24*3600 {
		t.Fatalf("pending recovery brief omitted the exact drill follow-up: %+v", waiting.Action)
	}
	changed := request
	changed.ExpectTable = "public.orders"
	if rec := e.Do(t, http.MethodPost, collection, changed, nil); rec.Code != http.StatusConflict {
		t.Fatalf("changed retry = %d %s", rec.Code, rec.Body)
	}
	reconciler, err := managedpostgres.NewReconciler(service, managedpostgres.ReconcilerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := reconciler.SweepRestoreDrills(ctx); err != nil {
		t.Fatal(err)
	}
	run := e.Do(t, http.MethodGet, path, nil, nil)
	var result api.ManagedPostgresRestoreDrillRun
	if err := json.Unmarshal(run.Body.Bytes(), &result); err != nil || run.Code != http.StatusOK || run.Header().Get("Cache-Control") != "no-store" ||
		result.RunID != request.RunID || result.Status != "passed" || result.Step != "complete" || result.CleanedAt == nil {
		t.Fatalf("status = %d %s (%v)", run.Code, run.Body, err)
	}
	passed := check("passed")
	if passed.LatestAttempt == nil || passed.LatestAttempt.RunID != request.RunID || passed.LatestAttempt.Step != "complete" ||
		passed.LastSuccess == nil || passed.LastSuccess.RunID != request.RunID || passed.CheckAgeSeconds == nil {
		t.Fatalf("passed check omitted the result: %+v", passed)
	}
	if healthy := recoveryBrief("?max_age=24h", "passed"); healthy.Action != nil ||
		healthy.MaxAgeSeconds != 86400 || healthy.Database.Evidence.LastSuccess.RunID != request.RunID {
		t.Fatalf("passing recovery brief omitted evidence or added an action: %+v", healthy)
	}
	clock = now.Add(8 * 24 * time.Hour)
	check("stale")
	clock = now
	detail := e.Do(t, http.MethodGet, dbPath, nil, nil)
	database := decodeManagedPostgresDatabase(t, detail.Body.Bytes())
	if detail.Code != http.StatusOK || database.LatestRestoreDrill == nil || database.LatestRestoreDrill.RunID != request.RunID ||
		database.LatestRestoreDrillAttempt == nil || database.LatestRestoreDrillAttempt.RunID != request.RunID ||
		strings.Contains(detail.Body.String(), "PRIVATE_") {
		t.Fatalf("database detail = %d %s", detail.Code, detail.Body)
	}
	list := e.Do(t, http.MethodGet, collection+"?limit=1", nil, nil)
	if err := json.Unmarshal(list.Body.Bytes(), &page); err != nil || list.Code != http.StatusOK ||
		page.SourceDatabaseID != source.ID || len(page.Items) != 1 || page.Items[0].RunID != request.RunID ||
		page.Items[0].CleanedAt == nil || strings.Contains(list.Body.String(), "PRIVATE_") {
		t.Fatalf("list = %d %s (%v)", list.Code, list.Body, err)
	}
	for _, query := range []string{"limit=101", "cursor=" + uuid.NewString()} {
		if rec := e.Do(t, http.MethodGet, collection+"?"+query, nil, nil); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid pagination = %d %s", rec.Code, rec.Body)
		}
	}
	branch := e.Do(t, http.MethodPost, dbPath+"/restore", api.RestoreManagedPostgresDatabaseRequest{Name: "occupy-slot", TTLSeconds: 7200}, nil)
	if branch.Code != http.StatusCreated {
		t.Fatalf("occupy branch slot: %d %s", branch.Code, branch.Body)
	}
	full := planDrill("", "blocked", "restore_drill_branch_limit")
	if full.BranchCapacity == nil || full.BranchCapacity.Used != 1 || full.BranchCapacity.Available != 0 || full.NextAction != "free_branch_slot" {
		t.Fatalf("plan omitted full branch allowance: %+v", full)
	}

	schedulePath := restoreDrills + "/schedule"
	schedule := func(method string, body any, wantStatus string) api.ManagedPostgresRestoreDrillSchedule {
		t.Helper()
		rec := e.Do(t, method, schedulePath, body, nil)
		var value api.ManagedPostgresRestoreDrillSchedule
		if err := json.Unmarshal(rec.Body.Bytes(), &value); err != nil || rec.Code != http.StatusOK ||
			rec.Header().Get("Cache-Control") != "no-store" || value.Status != wantStatus ||
			value.SourceDatabaseID != source.ID || value.Billing != "standard_branch_usage" ||
			value.LastSuccess == nil || value.LastSuccess.RunID != request.RunID {
			t.Fatalf("schedule %s = %d %s (%v), want %s", method, rec.Code, rec.Body, err, wantStatus)
		}
		return value
	}
	schedule(http.MethodGet, nil, "disabled")
	invalidSchedule := api.SetManagedPostgresRestoreDrillScheduleRequest{EverySeconds: 30}
	if rec := e.Do(t, http.MethodPut, schedulePath, invalidSchedule, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid cadence = %d %s", rec.Code, rec.Body)
	}
	scheduled := schedule(http.MethodPut, api.SetManagedPostgresRestoreDrillScheduleRequest{EverySeconds: 3600, ExpectTable: "public.orders"}, "scheduled")
	if !scheduled.Enabled || scheduled.NextDueAt == nil || !scheduled.NextDueAt.Equal(now.Add(time.Hour)) || scheduled.ExpectTable != "public.orders" {
		t.Fatalf("unexpected active schedule: %+v", scheduled)
	}
	clock = *scheduled.NextDueAt
	if err := reconciler.SweepRestoreDrills(ctx); err != nil {
		t.Fatal(err)
	}
	blocked := schedule(http.MethodGet, nil, "blocked")
	if blocked.Code != "restore_drill_branch_limit" || blocked.NextAction != "free_branch_slot" || blocked.RetryAt == nil || blocked.LastRunID != "" {
		t.Fatalf("missing branch blocker: %+v", blocked)
	}
	alertsPath := restoreDrills + "/alerts"
	alertPolicy := api.ManagedPostgresRecoveryAlertPolicy{MaxAgeSeconds: 86400, BlockedAfterSeconds: 1800}
	if rec := e.Do(t, http.MethodPut, alertsPath, api.ManagedPostgresRecoveryAlertPolicy{MaxAgeSeconds: 0}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid alert policy = %d %s", rec.Code, rec.Body)
	}
	alertsResponse := e.Do(t, http.MethodPut, alertsPath, alertPolicy, nil)
	var alertView api.ManagedPostgresRecoveryAlerts
	if err := json.Unmarshal(alertsResponse.Body.Bytes(), &alertView); err != nil || alertsResponse.Code != http.StatusOK ||
		alertView.DatabaseID != source.ID || alertView.Policy == nil || *alertView.Policy != alertPolicy || alertView.Alerts == nil {
		t.Fatalf("enable recovery alerts = %d %s (%v)", alertsResponse.Code, alertsResponse.Body, err)
	}

	reportPath := "/v1/postgres/recovery"
	if rec := e.Do(t, http.MethodGet, reportPath+"?max_age=0s", nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid report freshness limit = %d %s", rec.Code, rec.Body)
	}
	rec := e.Do(t, http.MethodGet, reportPath+"?max_age=30m", nil, nil)
	var recovery api.ManagedPostgresRecoveryReport
	if err := json.Unmarshal(rec.Body.Bytes(), &recovery); err != nil || rec.Code != http.StatusOK ||
		rec.Header().Get("Cache-Control") != "no-store" || len(recovery.Items) != 2 ||
		recovery.NeedsAttentionCount != 2 || recovery.MaxAgeSeconds != 1800 || strings.Contains(rec.Body.String(), "PRIVATE_") {
		t.Fatalf("recovery report = %d %s (%v)", rec.Code, rec.Body, err)
	}
	item := recovery.Items[0]
	if item.DatabaseID != source.ID || item.Status != "blocked" || item.Code != blocked.Code ||
		item.AlertPolicy == nil || *item.AlertPolicy != alertPolicy ||
		item.Schedule == nil || item.Schedule.RetryAt == nil || !item.Schedule.NextDueAt.Equal(*scheduled.NextDueAt) ||
		item.Evidence == nil || item.Evidence.Status != "stale" || item.Evidence.LastSuccess == nil ||
		item.Evidence.LastSuccess.RunID != request.RunID {
		t.Fatalf("recovery report omitted the schedule blocker or prior SQL check: %+v", item)
	}
	single := recoveryBrief("?max_age=30m", item.Status)
	if want := []string{"gregale", "postgres", "restore-drill-schedule", "status", source.ID, "--json"}; single.Action == nil ||
		single.Action.Code != item.NextAction || !slices.Equal(single.Action.CommandArgs, want) || single.Database.AlertPolicy == nil ||
		*single.Database.AlertPolicy != alertPolicy || single.Database.Schedule.Code != item.Schedule.Code {
		t.Fatalf("recovery brief disagreed with the fleet blocker or omitted policy: %+v", single)
	}
	disabled := schedule(http.MethodDelete, nil, "disabled")
	if disabled.Enabled || disabled.NextDueAt != nil {
		t.Fatalf("did not disable schedule: %+v", disabled)
	}

	alertsResponse = e.Do(t, http.MethodDelete, alertsPath, nil, nil)
	alertView = api.ManagedPostgresRecoveryAlerts{}
	if err := json.Unmarshal(alertsResponse.Body.Bytes(), &alertView); err != nil || alertsResponse.Code != http.StatusOK || alertView.Policy != nil {
		t.Fatalf("disable recovery alerts = %d %s (%v)", alertsResponse.Code, alertsResponse.Body, err)
	}

	t.Run("organization_scope", func(t *testing.T) {
		ctx, identities := t.Context(), *e.Store()
		org, err := identities.CreateOrg(ctx, state.Org{Slug: "postgres-recovery", Name: "Recovery", Plan: api.PlanPro})
		if err != nil {
			t.Fatal(err)
		}
		if err := identities.AddOrgMember(ctx, org.ID, account, state.OrgRoleOwner, nil); err != nil {
			t.Fatal(err)
		}
		if err := identities.UpdateAccountProviderCustomerID(ctx, org.ID, "cus_postgres_recovery"); err != nil {
			t.Fatal(err)
		}
		if err := identities.UpdateAccountStripeSubscriptionItem(ctx, org.ID, "si_postgres_recovery"); err != nil {
			t.Fatal(err)
		}
		orgCtx := managedpostgres.WithOwnership(ctx, org.ID, org.ID)
		company, err := service.Create(orgCtx, managedpostgres.CreateRequest{
			AccountID: org.ID, Name: "company-orders", Spec: graceTestSpec(managedpostgres.ClassDevelopment),
		})
		if err != nil {
			t.Fatal(err)
		}
		key, hash, err := api.GenerateAPIKey()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := identities.CreateOrgAPIKey(ctx, org.ID, account, hash, "recovery reader", []string{api.ScopeManagedPostgresRead}, nil); err != nil {
			t.Fatal(err)
		}
		path := "/v1/orgs/" + org.Slug + "/postgres/recovery"
		headers := map[string]string{"Authorization": "Bearer " + key}
		rec := e.Do(t, http.MethodGet, path, nil, headers)
		var orgReport api.ManagedPostgresRecoveryReport
		if err := json.Unmarshal(rec.Body.Bytes(), &orgReport); err != nil || rec.Code != http.StatusOK ||
			len(orgReport.Items) != 1 || orgReport.Items[0].DatabaseID != company.ID {
			t.Fatalf("organization recovery report mixed ownership: %d %s (%v)", rec.Code, rec.Body, err)
		}
		dbPrefix := "/v1/orgs/" + org.Slug + "/postgres/databases/"
		companyBriefPath := dbPrefix + company.ID + "/restore-drill-runs/recovery-status"
		rec = e.Do(t, http.MethodGet, companyBriefPath, nil, headers)
		var brief api.ManagedPostgresRecoveryBrief
		want := []string{"gregale", "--org", org.Slug, "postgres", "restore-drill-plan", company.ID, "--json"}
		if err := json.Unmarshal(rec.Body.Bytes(), &brief); err != nil || rec.Code != http.StatusOK ||
			brief.Database.DatabaseID != company.ID || brief.Action == nil || !slices.Equal(brief.Action.CommandArgs, want) {
			t.Fatalf("organization recovery brief omitted scoped action: %d %s (%v)", rec.Code, rec.Body, err)
		}
		if rec := e.Do(t, http.MethodGet, dbPrefix+source.ID+"/restore-drill-runs/recovery-status", nil, headers); rec.Code != http.StatusNotFound {
			t.Fatalf("organization recovery brief read a personal database: %d %s", rec.Code, rec.Body)
		}
		_, billingHeaders := sharedAppMember(t, identities, org, state.OrgRoleBilling, api.ScopesAdminOnly)
		if rec := e.Do(t, http.MethodGet, path, nil, billingHeaders); rec.Code != http.StatusForbidden {
			t.Fatalf("billing-only member read the recovery report: %d %s", rec.Code, rec.Body)
		}
		if rec := e.Do(t, http.MethodGet, companyBriefPath, nil, billingHeaders); rec.Code != http.StatusForbidden {
			t.Fatalf("billing-only member read the recovery brief: %d %s", rec.Code, rec.Body)
		}
	})
}

func TestManagedPostgresRestoreDrillScheduleRunNowHTTP(t *testing.T) {
	ctx := t.Context()
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	account := (*e.Acct()).ID
	if err := (*e.Store()).MarkAccountEmailVerified(ctx, account); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	clock := now.Add(-time.Minute)
	provider := &restoreDrillAPIProvider{retentionSeconds: 3600, oldestRecoverable: clock}
	service, _, _ := newRestoreDrillAPIService(t, *e.Pool(), provider, func() time.Time { return clock })
	source, err := service.Create(ctx, managedpostgres.CreateRequest{
		AccountID: account, Name: "immediate-drill", Spec: graceTestSpec(managedpostgres.ClassDevelopment),
	})
	if err != nil {
		t.Fatal(err)
	}
	clock = now
	(*e.S()).WithManagedPostgres(service, nil, nil, nil, nil, nil)
	collection := "/v1/postgres/databases/" + source.ID + "/restore-drill-runs"
	schedulePath := collection + "/schedule"
	rec := e.Do(t, http.MethodPut, schedulePath, api.SetManagedPostgresRestoreDrillScheduleRequest{
		EverySeconds: 3600, CreateOnly: true,
		Checks: []api.ManagedPostgresRestoreDrillRowCheck{{
			Name: "marker", Kind: api.RestoreDrillRowExists, Table: "public.orders", KeyColumn: "id", KeyValue: "fixture-101",
		}},
	}, nil)
	var schedule api.ManagedPostgresRestoreDrillSchedule
	if err := json.Unmarshal(rec.Body.Bytes(), &schedule); err != nil || rec.Code != http.StatusOK ||
		schedule.ScheduleRevision == "" || schedule.NextDueAt == nil {
		t.Fatalf("schedule: %d %s (%v)", rec.Code, rec.Body, err)
	}

	rec = e.Do(t, http.MethodPut, schedulePath, api.SetManagedPostgresRestoreDrillScheduleRequest{
		EverySeconds: 43200, CreateOnly: true,
	}, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "restore_drill_schedule_already_configured") {
		t.Fatalf("setup replaced an active schedule: %d %s", rec.Code, rec.Body)
	}

	rec = e.Do(t, http.MethodGet, schedulePath+"?every_seconds=43200", nil, nil)
	var preview api.ManagedPostgresRestoreDrillSchedule
	if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil || rec.Code != http.StatusOK ||
		preview.ScheduleRevision != schedule.ScheduleRevision || preview.EverySeconds != 3600 || preview.UpdatePreview == nil ||
		preview.UpdatePreview.EverySeconds != 43200 || !slices.Equal(preview.UpdatePreview.CheckNames, []string{"marker"}) ||
		!preview.UpdatePreview.ChangesRevision || preview.UpdatePreview.StrictEvidence != "fresh_run_required" ||
		strings.Contains(rec.Body.String(), "fixture-101") {
		t.Fatalf("preview: %d %s (%v)", rec.Code, rec.Body, err)
	}
	args := []string{"gregale", "postgres", "drill", "schedule", "update", source.ID,
		"--schedule-revision", schedule.ScheduleRevision, "--every", "12h0m0s", "--json"}
	if !slices.Equal(preview.UpdatePreview.ApplyCommandArgs, args) {
		t.Fatalf("preview returned the wrong apply command: %+v", preview.UpdatePreview)
	}
	every := 43200
	edit := api.UpdateManagedPostgresRestoreDrillScheduleRequest{EverySeconds: &every, ScheduleRevision: schedule.ScheduleRevision}
	rec = e.Do(t, http.MethodPatch, schedulePath, edit, nil)
	oldRevision := schedule.ScheduleRevision
	schedule = api.ManagedPostgresRestoreDrillSchedule{}
	if err := json.Unmarshal(rec.Body.Bytes(), &schedule); err != nil || rec.Code != http.StatusOK ||
		schedule.ScheduleRevision == "" || schedule.ScheduleRevision == oldRevision || schedule.EverySeconds != every ||
		!slices.Equal(schedule.CheckNames, []string{"marker"}) || schedule.NextDueAt == nil {
		t.Fatalf("apply: %d %s (%v)", rec.Code, rec.Body, err)
	}
	rec = e.Do(t, http.MethodPatch, schedulePath, edit, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "restore_drill_schedule_revision_changed") {
		t.Fatalf("a stale review applied: %d %s", rec.Code, rec.Body)
	}

	gatePath := collection + "/check?max_age=48h&require_scheduled_checks=true"
	rec = e.Do(t, http.MethodGet, gatePath, nil, nil)
	var missing api.ManagedPostgresRestoreDrillCheck
	want := []string{"gregale", "postgres", "drill", "schedule", "run-now", source.ID,
		"--schedule-revision", schedule.ScheduleRevision, "--wait", "--json"}
	if err := json.Unmarshal(rec.Body.Bytes(), &missing); err != nil || rec.Code != http.StatusOK ||
		missing.Status != "missing" || !slices.Equal(missing.RunNowCommandArgs, want) {
		t.Fatalf("missing evidence follow-up: %d %s (%v)", rec.Code, rec.Body, err)
	}

	req := api.RunManagedPostgresRestoreDrillScheduleRequest{RequestID: uuid.NewString(), ScheduleRevision: schedule.ScheduleRevision}
	for _, code := range []int{http.StatusAccepted, http.StatusOK} {
		rec = e.Do(t, http.MethodPost, schedulePath+"/run-now", req, nil)
		var run api.ManagedPostgresRestoreDrillRun
		if err := json.Unmarshal(rec.Body.Bytes(), &run); err != nil || rec.Code != code ||
			run.RunID != req.RunID(source.ID) || run.ScheduleRevision != schedule.ScheduleRevision ||
			rec.Header().Get("Location") != collection+"/"+run.RunID || strings.Contains(rec.Body.String(), "fixture-101") {
			t.Fatalf("run-now: %d %s (%v)", rec.Code, rec.Body, err)
		}
	}
	reconciler, err := managedpostgres.NewReconciler(service, managedpostgres.ReconcilerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := reconciler.SweepRestoreDrills(ctx); err != nil {
		t.Fatal(err)
	}
	rec = e.Do(t, http.MethodGet, gatePath, nil, nil)
	var gate api.ManagedPostgresRestoreDrillCheck
	if err := json.Unmarshal(rec.Body.Bytes(), &gate); err != nil || rec.Code != http.StatusOK || !gate.Passed ||
		gate.LatestAttempt == nil || gate.LatestAttempt.RunID != req.RunID(source.ID) {
		t.Fatalf("scheduled evidence: %d %s (%v)", rec.Code, rec.Body, err)
	}
	rec = e.Do(t, http.MethodGet, schedulePath, nil, nil)
	var after api.ManagedPostgresRestoreDrillSchedule
	if err := json.Unmarshal(rec.Body.Bytes(), &after); err != nil || rec.Code != http.StatusOK ||
		after.NextDueAt == nil || !after.NextDueAt.Equal(*schedule.NextDueAt) {
		t.Fatalf("cadence after run-now: %d %s (%v)", rec.Code, rec.Body, err)
	}
	replacement := api.UpdateManagedPostgresRestoreDrillScheduleRequest{Checks: []api.ManagedPostgresRestoreDrillRowCheck{{
		Name: "marker", Kind: api.RestoreDrillRowAbsent, Table: "public.orders", KeyColumn: "id", KeyValue: "fixture-102",
	}}}
	rec = e.Do(t, http.MethodPost, schedulePath+"/preview-update", replacement, nil)
	var review api.ManagedPostgresRestoreDrillSchedule
	if err := json.Unmarshal(rec.Body.Bytes(), &review); err != nil || rec.Code != http.StatusOK ||
		review.ScheduleRevision != schedule.ScheduleRevision || review.UpdatePreview == nil || review.UpdatePreview.CheckChanges == nil ||
		!slices.Equal(review.UpdatePreview.CheckChanges.Modified, []string{"marker"}) ||
		!slices.Equal(review.UpdatePreview.ApplyCommandArgs, replacement.CommandArgs(source.ID, "", schedule.ScheduleRevision)) ||
		strings.Contains(rec.Body.String(), "fixture-10") {
		t.Fatalf("replacement review: %d %s (%v)", rec.Code, rec.Body, err)
	}
	replacement.ScheduleRevision, replacement.ReviewDigest = review.ScheduleRevision, review.UpdatePreview.ReviewDigest
	changed := replacement
	changed.Checks = slices.Clone(replacement.Checks)
	changed.Checks[0].KeyValue = "different-fixture"
	rec = e.Do(t, http.MethodPatch, schedulePath, changed, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "restore_drill_schedule_review_changed") {
		t.Fatalf("changed review applied: %d %s", rec.Code, rec.Body)
	}
	rec = e.Do(t, http.MethodPatch, schedulePath, replacement, nil)
	var replaced api.ManagedPostgresRestoreDrillSchedule
	if err := json.Unmarshal(rec.Body.Bytes(), &replaced); err != nil || rec.Code != http.StatusOK ||
		replaced.ScheduleRevision == schedule.ScheduleRevision || replaced.UpdateVerification == nil ||
		!slices.Contains(replaced.UpdateVerification.RunNowCommandArgs, replaced.ScheduleRevision) ||
		!slices.Contains(replaced.UpdateVerification.StrictCheckCommandTemplate, "--require-scheduled-checks") ||
		slices.Contains(replaced.UpdateVerification.StrictCheckCommandTemplate, "--schedule-revision") ||
		!slices.Equal(replaced.UpdateVerification.PinnedCheckCommandTemplate, []string{
			"gregale", "postgres", "drill", "check", source.ID, "--max-age", "<MAX_AGE>",
			"--require-scheduled-checks", "--schedule-revision", replaced.ScheduleRevision, "--json",
		}) ||
		strings.Contains(rec.Body.String(), "fixture-10") {
		t.Fatalf("replacement omitted verification or echoed a key: %d %s (%v)", rec.Code, rec.Body, err)
	}
	rec = e.Do(t, http.MethodGet, gatePath, nil, nil)
	gate = api.ManagedPostgresRestoreDrillCheck{}
	if err := json.Unmarshal(rec.Body.Bytes(), &gate); err != nil || rec.Code != http.StatusOK || gate.Passed ||
		gate.ScheduleRevision != replaced.ScheduleRevision || gate.Status != "missing" {
		t.Fatalf("replacement reused prior strict evidence: %d %s (%v)", rec.Code, rec.Body, err)
	}
}
