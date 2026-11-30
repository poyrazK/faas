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
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

type restoreDrillAPIProvider struct {
	branchAPIProvider
	retentionErr      error
	retentionSeconds  int64
	oldestRecoverable time.Time
}

func (*restoreDrillAPIProvider) QueryReadOnly(_ context.Context, req managedpostgres.ReadOnlyQueryRequest) (managedpostgres.ReadOnlyQueryResult, error) {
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

func TestManagedPostgresRestoreDrillHTTP(t *testing.T) {
	ctx := t.Context()
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	account := (*e.Acct()).ID
	if err := (*e.Store()).MarkAccountEmailVerified(ctx, account); err != nil {
		t.Fatal(err)
	}
	provider := &restoreDrillAPIProvider{retentionSeconds: 60 * 60}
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
	store, err := managedpostgres.NewPostgresStore(*e.Pool())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	clock := now.Add(-time.Minute)
	provider.oldestRecoverable = clock
	service, err := managedpostgres.NewService(registry, store, managedpostgres.ServiceOptions{
		ProvisioningEnabled: func() bool { return true }, Now: func() time.Time { return clock },
		MaxBranchesPerAccount: func(context.Context, string) (int, error) { return 1, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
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
			(plan.Status == "ready") != (len(plan.CommandArgs) > 0) || strings.Contains(rec.Body.String(), "PRIVATE_") {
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
	policyOnly := planDrill("?point_in_time="+explicitPoint, "unknown", "restore_history_bounds_unverified")
	if policyOnly.BranchCapacity == nil || policyOnly.BranchCapacity.Available != 1 || policyOnly.PointInTime != nil {
		t.Fatalf("policy-only plan must show known capacity without claiming restore evidence: %+v", policyOnly)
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
}
