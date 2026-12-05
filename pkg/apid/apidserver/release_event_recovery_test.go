//go:build !no_pg

package apidserver_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestReleaseEventRecoveryInvoicePostgresHTTP(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	store := (*e.Store()).(*state.PgStore)
	ctx := t.Context()
	account := (*e.Acct()).ID
	project, err := store.CreateProject(ctx, state.Project{AccountID: account, Slug: "invoice-recovery"})
	if err != nil {
		t.Fatal(err)
	}
	stage, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account, ProjectID: project.ID, Slug: "staging"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{ID: uuid.NewString(), AccountID: account, ProjectID: project.ID, Slug: "invoice-recovery", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5})
	if err != nil {
		t.Fatal(err)
	}
	createRelease := func(threshold, traffic int) state.Deployment {
		t.Helper()
		config := &state.DeploymentEventSubscriptionConfig{

			Subscriptions: []api.EventSubscriptionSpec{{
				Source: "billing.*", Type: "invoice.paid",
				Filter: fmt.Appendf(nil, `{"data":{"amount":{"$gt":%d}}}`, threshold),
			}},
		}
		release, err := store.CreateDeployment(state.ContextWithDeploymentEventSubscriptionConfig(ctx, config), state.Deployment{
			AppID: app.ID, Kind: state.DeploymentKindImage, Status: state.DeployPending, ImageDigest: fmt.Sprintf("sha256:%d", threshold),
			TrafficPercent: traffic, TrafficPercentExplicit: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, release.ID); err != nil {
			t.Fatal(err)
		}
		return release
	}
	publish := func(id string, amount int) {
		t.Helper()
		res := e.Do(t, http.MethodPost, "/v1/events:publish", api.PublishEventRequest{
			Source: "billing.us", ID: id, Type: "invoice.paid", Data: fmt.Appendf(nil, `{"amount":%d}`, amount),
		}, nil)
		if res.Code != http.StatusAccepted {
			t.Fatalf("publish %s = %d %s", id, res.Code, res.Body)
		}
	}
	stable := createRelease(100, 100)
	candidate := createRelease(200, 0)
	path := "/v1/deployments/" + candidate.ID + "/event-recovery"
	if rec := e.Do(t, http.MethodGet, path, nil, nil); rec.Code != http.StatusConflict {
		t.Fatalf("before cutover = %d %s", rec.Code, rec.Body)
	}
	publish("outside-before", 150)
	if _, err := store.UpdateDeploymentTraffic(ctx, candidate.ID, 100, stable.ID); err != nil {
		t.Fatal(err)
	}
	publish("invoice-50", 50)
	publish("invoice-250", 250)
	publish("invoice-150", 150)
	publish("invoice-160", 160)
	publish("invoice-170", 170)
	res := e.Do(t, http.MethodPost, "/v1/events:publish", api.PublishEventRequest{
		Source: "billing.us", ID: "invoice-staging", Type: "invoice.paid", EnvironmentID: stage.ID, Data: json.RawMessage(`{"amount":150}`),
	}, nil)
	if res.Code != http.StatusAccepted {
		t.Fatalf("publish staging invoice = %d %s", res.Code, res.Body)
	}
	settleReleaseRecoveryReceipts(t, store)
	if err := store.RestoreDeploymentTrafficIfCurrent(ctx, app.ID, stable.ID, candidate.ID); err != nil {
		t.Fatal(err)
	}
	publish("outside-after", 150)
	settleReleaseRecoveryReceipts(t, store)

	var page api.ReleaseEventRecoveryPreview
	res = e.Do(t, http.MethodGet, path+"?limit=1", nil, nil)
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &page) != nil || page.RestoredDeploymentID != stable.ID || page.ExaminedCount != 1 ||
		page.NextCursor == "" || len(page.Receipts) != 0 || page.Skipped["filtered"] != 1 {
		t.Fatalf("first preview page = %d %s", res.Code, res.Body)
	}
	res = e.Do(t, http.MethodGet, path+"?limit=2&after="+page.NextCursor, nil, nil)
	page = api.ReleaseEventRecoveryPreview{}
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &page) != nil || page.ExaminedCount != 2 || len(page.Receipts) != 1 || page.Receipts[0].EventID != "invoice-150" ||
		page.Receipts[0].ReceiptURL != api.EventReceiptURL("billing.us", "invoice-150") ||
		page.Skipped["already_captured"] != 1 || page.Selection == "" {
		t.Fatalf("recovery page = %d %s", res.Code, res.Body)
	}
	readToken, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAPIKey(ctx, account, hash, "event-recovery-read", []string{api.ScopeAppsRead}); err != nil {
		t.Fatal(err)
	}
	req := api.ReleaseEventRecoveryRequest{Selection: page.Selection}
	if rec := e.Do(t, http.MethodPost, path, req, map[string]string{"Authorization": "Bearer " + readToken}); rec.Code != http.StatusForbidden {
		t.Fatalf("approve with read key = %d %s", rec.Code, rec.Body)
	}
	var job api.EventReplayBackfillJobResponse
	approvalKey := map[string]string{"Idempotency-Key": "invoice-recovery-approval"}
	res = e.Do(t, http.MethodPost, path, req, approvalKey)
	if res.Code != http.StatusAccepted || json.Unmarshal(res.Body.Bytes(), &job) != nil || res.Header().Get("Location") != "/v1/event-replays/"+job.ID ||
		!job.ScanComplete || job.Progress.Pending != 1 || job.Progress.Matched != 1 || job.ReleaseDeploymentID != candidate.ID {
		t.Fatalf("create backfill = %d %s", res.Code, res.Body)
	}
	var repeated api.EventReplayBackfillJobResponse
	retry := e.Do(t, http.MethodPost, path, req, approvalKey)
	if retry.Code != http.StatusAccepted || json.Unmarshal(retry.Body.Bytes(), &repeated) != nil || repeated.ID != job.ID {
		t.Fatalf("idempotent retry = %d %s", retry.Code, retry.Body)
	}
	if rec := e.Do(t, http.MethodPost, path, req, nil); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate selection = %d %s", rec.Code, rec.Body)
	}
	statusPath := "/v1/deployments/" + candidate.ID + "/status"
	readStatus := func() *api.ReleaseEventRecoveryStatus {
		t.Helper()
		var status api.ResourceStatus
		res := e.Do(t, http.MethodGet, statusPath, nil, nil)
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &status) != nil || status.EventRecovery == nil {
			t.Fatalf("release verification status = %d %s", res.Code, res.Body)
		}
		return status.EventRecovery
	}
	if status := readStatus(); len(status.Jobs) != 1 || status.Jobs[0].JobID != job.ID || status.Jobs[0].RoutingPending != 1 {
		t.Fatalf("unadmitted recovery = %+v", status)
	}
	admitReleaseRecoveryRecipients(t, store)
	job, err = store.GetEventReplayBackfill(ctx, account, job.ID)
	if err != nil || job.State != "completed" || job.Progress.Enqueued != 1 || job.Execution == nil || job.Execution.Queued != 1 {
		t.Fatalf("completed backfill = %+v, %v", job, err)
	}
	items, err := store.ListEventReplayBackfillItems(ctx, account, job.ID, api.EventReplayBackfillItemsQuery{})
	if err != nil || len(items.Items) != 1 || items.Items[0].EventID != "invoice-150" || items.Items[0].State != "enqueued" ||
		items.Items[0].InvocationID == "" || items.Items[0].ReplayGeneration == nil || items.Items[0].AttemptHistoryURL == "" {
		t.Fatalf("backfill items = %+v, %v", items, err)
	}
	claim := func(id string) state.Invocation {
		t.Helper()
		inv, err := store.ClaimInvocation(ctx, id, "fixture-handler", 30)
		if err != nil {
			t.Fatal(err)
		}
		return inv
	}
	succeeded := claim(items.Items[0].InvocationID)
	if err := store.CompleteInvocationClaim(ctx, succeeded.ID, state.InvocationClaim{Attempt: succeeded.Attempts, ReplayGeneration: succeeded.ReplayGeneration}, nil); err != nil {
		t.Fatal(err)
	}
	if status := readStatus(); status.Jobs[0].Execution.Succeeded != 1 || status.Jobs[0].VerifiedAt == nil {
		t.Fatalf("verified invoice recovery = %+v", status.Jobs[0])
	}

	res = e.Do(t, http.MethodGet, path, nil, nil)
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &page) != nil || len(page.Receipts) != 2 {
		t.Fatalf("next recovery selection = %d %s", res.Code, res.Body)
	}
	var second api.EventReplayBackfillJobResponse
	res = e.Do(t, http.MethodPost, path, api.ReleaseEventRecoveryRequest{Selection: page.Selection}, nil)
	if res.Code != http.StatusAccepted || json.Unmarshal(res.Body.Bytes(), &second) != nil || second.Progress.Matched != 2 {
		t.Fatalf("approve second selection = %d %s", res.Code, res.Body)
	}
	admitReleaseRecoveryRecipients(t, store)
	secondItemsPath := "/v1/event-replays/" + second.ID + "/items"
	var secondItems api.EventReplayBackfillItemsResponse
	res = e.Do(t, http.MethodGet, secondItemsPath, nil, nil)
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &secondItems) != nil || len(secondItems.Items) != 2 ||
		secondItems.Items[0].EventID != "invoice-160" || secondItems.Items[1].EventID != "invoice-170" {
		t.Fatalf("second backfill items = %d %s", res.Code, res.Body)
	}
	dead := claim(secondItems.Items[0].InvocationID)
	if err := store.FailInvocation(ctx, dead.ID, "fixture handler failed", time.Second, 1, state.WithInvocationClaim(dead)); err != nil {
		t.Fatal(err)
	}
	letters, err := store.ListDeadLetterEvents(ctx, app.ID, 10, "")
	if err != nil || len(letters) != 1 || letters[0].SourceID != dead.ID {
		t.Fatalf("dead letter for recovery item = %+v, %v", letters, err)
	}
	if _, err := store.ReplayDeadLetterInvocation(ctx, account, app.ID, state.DeadLetterInvocationReplayTarget{
		DeadLetterID: letters[0].ID, InvocationID: dead.ID, ReplayGeneration: dead.ReplayGeneration,
	}); err != nil {
		t.Fatal(err)
	}
	later := claim(dead.ID)
	if later.ReplayGeneration != dead.ReplayGeneration+1 {
		t.Fatalf("dead-letter replay generation = %d", later.ReplayGeneration)
	}
	if err := store.CompleteInvocationClaim(ctx, later.ID, state.InvocationClaim{Attempt: later.Attempts, ReplayGeneration: later.ReplayGeneration}, nil); err != nil {
		t.Fatal(err)
	}
	if status := readStatus(); status.Jobs[0].Execution.DeadLettered != 1 || status.Jobs[0].Execution.Succeeded != 0 {
		t.Fatalf("later replay generation supplied evidence: %+v", status.Jobs[0])
	}
	missing := secondItems.Items[1].InvocationID
	if _, err := (*e.Pool()).Exec(ctx, `DELETE FROM invocations WHERE id::text=ANY($1::text[])`, []string{succeeded.ID, dead.ID, missing}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PruneInvocationAttemptHistory(ctx, time.Now().Add(365*24*time.Hour), 100); err != nil {
		t.Fatal(err)
	}
	status := readStatus()
	if len(status.Jobs) != 2 || status.Jobs[0].JobID != second.ID || status.Jobs[0].Execution.DeadLettered != 1 ||
		status.Jobs[0].Execution.Unknown != 1 || status.Jobs[0].VerifiedAt != nil ||
		status.Jobs[1].Execution.SavedResults != 1 || status.Jobs[1].VerifiedAt == nil {
		t.Fatalf("retained release recovery = %+v", status.Jobs)
	}
	res = e.Do(t, http.MethodGet, secondItemsPath, nil, nil)
	secondItems = api.EventReplayBackfillItemsResponse{}
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &secondItems) != nil || len(secondItems.Items) != 2 ||
		secondItems.Items[0].Execution == nil || secondItems.Items[0].Execution.State != "dead_lettered" || secondItems.Items[0].Execution.Source != "recovery_result" ||
		secondItems.Items[1].Execution == nil || secondItems.Items[1].Execution.State != "unknown" {
		t.Fatalf("retained backfill item evidence = %d %s", res.Code, res.Body)
	}
	var timeline api.ReleaseTimeline
	res = e.Do(t, http.MethodGet, "/v1/deployments/"+candidate.ID+"/timeline", nil, nil)
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &timeline) != nil || timeline.EventRecovery == nil || len(timeline.EventRecovery.Jobs) != 2 {
		t.Fatalf("release recovery timeline = %d %s", res.Code, res.Body)
	}
	var approved, verified int
	for _, event := range timeline.Events {
		switch event.Kind {
		case api.ReleaseEventEventRecoveryBackfillApproved:
			approved++
		case api.ReleaseEventEventRecoveryBackfillVerified:
			verified++
		}
	}
	if approved != 2 || verified != 1 {
		t.Fatalf("timeline shows %d approvals and %d verified jobs", approved, verified)
	}
}

func settleReleaseRecoveryReceipts(t *testing.T, store *state.PgStore) {
	t.Helper()
	for {
		work, err := store.ClaimDuePublishedEventForRecipientAdoption(t.Context(), time.Now())
		if errors.Is(err, state.ErrNotFound) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := store.InitializePublishedEventRecipients(t.Context(), work, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	admitReleaseRecoveryRecipients(t, store)
}

func admitReleaseRecoveryRecipients(t *testing.T, store *state.PgStore) {
	t.Helper()
	for {
		work, err := store.ClaimDuePublishedEventRecipient(t.Context(), time.Now())
		if errors.Is(err, state.ErrNotFound) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.AdmitPublishedEventRecipient(t.Context(), state.PublishedEventRoutingClaim{
			OutboxID: work.OutboxID, SubscriptionID: work.Recipient.ID, ClaimToken: work.ClaimToken, Generation: work.Generation, BackfillJobID: work.BackfillJobID,
		}); err != nil {
			t.Fatal(err)
		}
	}
}
