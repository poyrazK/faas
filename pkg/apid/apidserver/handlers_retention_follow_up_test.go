package apidserver_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/savedinsightnotify"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestSavedRetentionFollowUpUsesCapturedMembersAndReturnWindow(t *testing.T) {
	e, _, returned := flagEventsRuntime(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	(*e.S()).EnablePlatformFlagForAll(platformflags.SavedInsights)
	ctx := t.Context()
	store, account := *e.Store(), (*e.Acct()).ID
	project, err := store.ProjectBySlug(ctx, account, "flags-events")
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.ProjectEnvironmentBySlug(ctx, account, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account, ProjectID: project.ID, Slug: "staging"}); err != nil {
		t.Fatal(err)
	}
	second, _, err := store.CreatePlatformTenant(ctx, account, "second", "Second account", 100)
	if err != nil {
		t.Fatal(err)
	}
	outsider, _, err := store.CreatePlatformTenant(ctx, account, "other-segment", "Other segment", 100)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	channel, err := store.CreateNotificationChannel(ctx, state.NotificationChannel{AccountID: account, Name: "Product team", Kind: "slack"}, 10)
	if err != nil {
		t.Fatal(err)
	}
	fired := now.AddDate(0, 0, -16)
	until := fired.AddDate(0, 0, 14)
	returnStep := api.InsightStepRequest{Event: "paid", Where: map[string]string{"result": "settled"}}
	report, err := store.CreateSavedInsight(ctx, state.SavedInsight{
		AccountID: account, EnvironmentID: env.ID, Key: "checkout", Name: "Checkout retention", Kind: api.SavedInsightKindRetention,
		Query: []byte(`{"start":{"event":"checkout"},"return":{"event":"edited_event"}}`), RangeDays: 28, CreatedBy: account,
		AlertComparison: api.SavedInsightAlertRetentionPeriodDrop, AlertThreshold: .05, AlertMinEntrants: 1,
		AlertSegmentProperty: "device", NextCheckAt: &now, ChannelIDs: []string{channel.ID},
	}, 10)
	if err != nil {
		t.Fatal(err)
	}
	alertID := uuid.NewString()
	mobile := "mobile"
	snapshot := &api.RetentionAlertSnapshot{ID: alertID, ReportName: "Checkout retention", OccurredAt: fired, Unit: "customer", Period: "day", Checkpoint: 7,
		ReturnStep: &returnStep, MissedAccountsCaptured: true, Alert: api.SavedInsightAlert{SegmentProperty: "device"},
		Segments: &api.RetentionAlertSegments{Property: "device", Rows: []api.RetentionAlertSegment{
			{Kind: "value", Value: &mobile, Current: api.RetentionAlertSegmentCounts{Eligible: 2}},
			{Kind: "missing", Current: api.RetentionAlertSegmentCounts{Eligible: 1}},
		}},
	}
	applied, err := store.SettleSavedInsight(ctx, state.SavedInsightSettle{
		ID: report.ID, ClaimedUpdatedAt: report.UpdatedAt, Now: now, NextCheckAt: &now, AlertState: state.SavedInsightFiring, RetentionAlert: snapshot,
		RetentionMissedAccounts: []state.SavedRetentionMissedAccount{{Segment: 0, CustomerID: returned}, {Segment: 0, CustomerID: second.ID}, {Segment: 1, CustomerID: outsider.ID}},
	})
	if !applied || err != nil {
		t.Fatalf("settle = %t, %v", applied, err)
	}
	event := func(id, name, result string, at time.Time) state.FlagConversionEvent {
		return state.FlagConversionEvent{CustomerID: id, Name: name, At: at, Properties: map[string]string{"result": result}}
	}
	events := []state.FlagConversionEvent{
		event(returned, "paid", "settled", fired),
		event(returned, "paid", "settled", fired.Add(time.Hour)),
		event(second.ID, "paid", "settled", fired.Add(-time.Microsecond)),
		event(second.ID, "paid", "settled", until),
		event(second.ID, "paid", "pending", fired.Add(time.Hour)),
		event(second.ID, "edited_event", "settled", fired.Add(time.Hour)),
		event(outsider.ID, "paid", "settled", fired.Add(time.Hour)),
	}
	ingested, err := store.IngestFlagEvents(ctx, state.FlagEventIngest{Scope: state.FeatureFlagScope{AccountID: account, ProjectID: project.ID, EnvironmentID: env.ID},
		Quota: 100, MaxNames: 10, MaxPropertyKeys: 10, Now: now, Analytics: true, Events: events})
	if err != nil || ingested.Accepted != len(events) {
		t.Fatalf("seed analytics = %+v, %v", ingested, err)
	}
	root := "/v1/projects/flags-events/environments/production/insights"
	res := e.Do(t, http.MethodPost, root+"/saved/checkout/retention-alert-history/"+alertID+"/segments/0/follow-up-cohort", api.SaveRetentionFollowUpRequest{Name: "Mobile follow-up"}, nil)
	var saved api.InsightSavedAccountCohort
	if err := json.Unmarshal(res.Body.Bytes(), &saved); res.Code != http.StatusCreated || err != nil || saved.Accounts != 2 ||
		saved.Source.RetentionFollowUp == nil || saved.Source.RetentionFollowUp.AlertID != alertID || saved.Source.RetentionFollowUp.ReturnStep.Event != "paid" ||
		saved.Source.RetentionFollowUp.FollowUpDays != 14 || saved.Source.RetentionFollowUp.ReturnStep.Where["result"] != "settled" {
		t.Fatalf("save = %d %s", res.Code, res.Body.String())
	}
	path := "/saved-cohorts/" + saved.ID + "/retention-follow-up"
	res = e.Do(t, http.MethodGet, root+path, nil, nil)
	var progress api.RetentionFollowUpProgress
	if err := json.Unmarshal(res.Body.Bytes(), &progress); res.Code != http.StatusOK || err != nil || progress.Accounts != 2 ||
		progress.Returned == nil || *progress.Returned != 1 || progress.Available == nil || *progress.Available != 2 ||
		progress.Status != "complete" || !progress.From.Equal(fired) || !progress.Until.Equal(until) {
		t.Fatalf("progress = %d %s", res.Code, res.Body.String())
	}
	priorAlert := *snapshot
	priorAlert.ID = uuid.NewString()
	priorAlert.OccurredAt = fired.AddDate(0, 0, -15)
	applied, err = store.SettleSavedInsight(ctx, state.SavedInsightSettle{
		ID: report.ID, ClaimedUpdatedAt: report.UpdatedAt, Now: now, NextCheckAt: &now,
		AlertState: state.SavedInsightFiring, RetentionAlert: &priorAlert,
		RetentionMissedAccounts: []state.SavedRetentionMissedAccount{{Segment: 0, CustomerID: returned}, {Segment: 0, CustomerID: second.ID}},
	})
	if !applied || err != nil {
		t.Fatalf("settle earlier alert = %t, %v", applied, err)
	}
	priorPath := root + "/saved/checkout/retention-alert-history/" + priorAlert.ID + "/segments/0/follow-up-cohort"
	res = e.Do(t, http.MethodPost, priorPath, api.SaveRetentionFollowUpRequest{Name: "Earlier mobile follow-up"}, nil)
	var prior api.InsightSavedAccountCohort
	if err := json.Unmarshal(res.Body.Bytes(), &prior); res.Code != http.StatusCreated || err != nil || prior.Accounts != 2 {
		t.Fatalf("save earlier follow-up = %d %s", res.Code, res.Body.String())
	}
	const boardName = "Retention review"
	res = e.Do(t, http.MethodPost, root+"/dashboards", api.AnalyticsDashboardCreateRequest{Name: boardName}, nil)
	var board api.AnalyticsDashboard
	if err := json.Unmarshal(res.Body.Bytes(), &board); res.Code != http.StatusCreated || err != nil || board.Revision != 1 {
		t.Fatalf("create dashboard = %d %s", res.Code, res.Body.String())
	}
	boardPath := root + "/dashboards/" + board.ID
	comparison := api.AnalyticsDashboardRetentionFollowUp{ReportKey: report.Key, AlertID: alertID,
		CohortID: saved.ID, BaselineCohortID: prior.ID}
	trend := api.AnalyticsDashboardRetentionRecoveryTrend{ReportKey: report.Key, AlertID: priorAlert.ID, CohortID: prior.ID}
	cards := []api.AnalyticsDashboardCard{{ReportKey: report.Key}, {RetentionFollowUp: &comparison}, {RetentionRecoveryTrend: &trend}}
	update := api.AnalyticsDashboardUpdateRequest{Revision: board.Revision, Cards: &cards}
	if res := e.Do(t, http.MethodPut, boardPath, update, nil); res.Code != http.StatusUnprocessableEntity {
		t.Fatalf("pin pending comparison = %d %s", res.Code, res.Body.String())
	}
	trendOnly := []api.AnalyticsDashboardCard{{RetentionRecoveryTrend: &trend}}
	if res := e.Do(t, http.MethodPut, boardPath, api.AnalyticsDashboardUpdateRequest{Revision: 1, Cards: &trendOnly}, nil); res.Code != http.StatusUnprocessableEntity {
		t.Fatalf("pin pending trend = %d %s", res.Code, res.Body.String())
	}
	runner := savedinsightnotify.Runner{Store: store, Now: func() time.Time { return now }}
	if err := runner.RunRetentionFollowUpCloseoutsOnce(ctx); err != nil {
		t.Fatal(err)
	}
	res = e.Do(t, http.MethodGet, root+path, nil, nil)
	if err := json.Unmarshal(res.Body.Bytes(), &progress); res.Code != http.StatusOK || err != nil || progress.FinalizedAt == nil || !progress.FinalizedAt.Equal(now) {
		t.Fatalf("saved progress = %d %s", res.Code, res.Body.String())
	}
	alertPath := root + "/saved/checkout/retention-alert-history/" + alertID
	res = e.Do(t, http.MethodGet, alertPath, nil, nil)
	var restored api.RetentionAlertSnapshot
	if err := json.Unmarshal(res.Body.Bytes(), &restored); res.Code != http.StatusOK || err != nil || !restored.CanNotifyMissedTarget ||
		len(restored.FollowUps) != 1 || restored.FollowUps[0].CohortID != saved.ID || restored.FollowUps[0].Result == nil ||
		restored.FollowUps[0].Result.Returned == nil || *restored.FollowUps[0].Result.Returned != 1 {
		t.Fatalf("linked closeout = %d %s", res.Code, res.Body.String())
	}
	baselines := restored.FollowUps[0].EarlierFollowUps
	if len(baselines) != 1 || baselines[0].CohortID != prior.ID || baselines[0].Result.Accounts != 2 ||
		baselines[0].Result.Returned == nil || *baselines[0].Result.Returned != 0 || baselines[0].Result.FinalizedAt == nil {
		t.Fatalf("linked baselines = %+v", baselines)
	}
	reversed := comparison
	reversed.CohortID, reversed.BaselineCohortID = prior.ID, saved.ID
	reversedCards := []api.AnalyticsDashboardCard{{RetentionFollowUp: &reversed}}
	if res := e.Do(t, http.MethodPut, boardPath, api.AnalyticsDashboardUpdateRequest{Revision: 1, Cards: &reversedCards}, nil); res.Code != http.StatusUnprocessableEntity {
		t.Fatalf("pin reversed comparison = %d %s", res.Code, res.Body.String())
	}
	foreignTrend := trend
	foreignTrend.CohortID = saved.ID
	foreignCards := []api.AnalyticsDashboardCard{{RetentionRecoveryTrend: &foreignTrend}}
	if res := e.Do(t, http.MethodPut, boardPath, api.AnalyticsDashboardUpdateRequest{Revision: 1, Cards: &foreignCards}, nil); res.Code != http.StatusUnprocessableEntity {
		t.Fatalf("pin trend for a different alert's cohort = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodPut, boardPath, update, nil)
	if err := json.Unmarshal(res.Body.Bytes(), &board); res.Code != http.StatusOK || err != nil ||
		board.Revision != 2 || len(board.Cards) != 3 || board.Cards[1].RetentionFollowUp == nil || *board.Cards[1].RetentionFollowUp != comparison ||
		board.Cards[2].RetentionRecoveryTrend == nil || *board.Cards[2].RetentionRecoveryTrend != trend {
		t.Fatalf("pin comparison and trend = %d %s", res.Code, res.Body.String())
	}
	legacy := api.AnalyticsDashboardUpdateRequest{Revision: 2, ReportKeys: []string{}}
	if res := e.Do(t, http.MethodPut, boardPath, legacy, nil); res.Code != http.StatusOK {
		t.Fatalf("legacy update = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodGet, root+"/dashboards", nil, nil)
	var boards api.AnalyticsDashboardList
	if err := json.Unmarshal(res.Body.Bytes(), &boards); res.Code != http.StatusOK || err != nil || len(boards.Dashboards) != 1 ||
		len(boards.Dashboards[0].ReportKeys) != 0 || len(boards.Dashboards[0].Cards) != 2 ||
		boards.Dashboards[0].Cards[0].RetentionFollowUp == nil || *boards.Dashboards[0].Cards[0].RetentionFollowUp != comparison ||
		boards.Dashboards[0].Cards[1].RetentionRecoveryTrend == nil || *boards.Dashboards[0].Cards[1].RetentionRecoveryTrend != trend {
		t.Fatalf("reopen dashboard = %d %s", res.Code, res.Body.String())
	}
	laterAlert := *snapshot
	laterAlert.ID = uuid.NewString()
	laterAlert.OccurredAt = fired.AddDate(0, 0, 1)
	applied, err = store.SettleSavedInsight(ctx, state.SavedInsightSettle{
		ID: report.ID, ClaimedUpdatedAt: report.UpdatedAt, Now: now, NextCheckAt: &now,
		AlertState: state.SavedInsightFiring, RetentionAlert: &laterAlert,
		RetentionMissedAccounts: []state.SavedRetentionMissedAccount{{Segment: 0, CustomerID: returned}, {Segment: 0, CustomerID: second.ID}},
	})
	if !applied || err != nil {
		t.Fatalf("settle later alert = %t, %v", applied, err)
	}
	laterPath := root + "/saved/checkout/retention-alert-history/" + laterAlert.ID + "/segments/0/follow-up-cohort"
	res = e.Do(t, http.MethodPost, laterPath, api.SaveRetentionFollowUpRequest{Name: "Later mobile follow-up"}, nil)
	var laterCohort api.InsightSavedAccountCohort
	if err := json.Unmarshal(res.Body.Bytes(), &laterCohort); res.Code != http.StatusCreated || err != nil {
		t.Fatalf("save later follow-up = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodGet, "/v1/projects/flags-events/environments/staging/insights"+path, nil, nil)
	if res.Code != http.StatusNotFound {
		t.Fatalf("foreign environment progress = %d %s", res.Code, res.Body.String())
	}
	saveTargetPath := alertPath + "/segments/0/follow-up-cohort"
	target := 10_000
	if res := e.Do(t, http.MethodPost, saveTargetPath, api.SaveRetentionFollowUpRequest{
		Name: "Notification without a target", FollowUpDays: 30, NotifyIfTargetMissed: true,
	}, nil); res.Code != http.StatusUnprocessableEntity {
		t.Fatalf("notification without a target = %d %s", res.Code, res.Body.String())
	}
	if res := e.Do(t, http.MethodPost, saveTargetPath, api.SaveRetentionFollowUpRequest{
		Name: "Target after cutoff", TargetReturnRateBPS: &target,
	}, nil); res.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expired target = %d %s", res.Code, res.Body.String())
	}
	invalid := 10_001
	if res := e.Do(t, http.MethodPost, saveTargetPath, api.SaveRetentionFollowUpRequest{
		Name: "Invalid target", FollowUpDays: 30, TargetReturnRateBPS: &invalid,
	}, nil); res.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid target = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodPost, saveTargetPath, api.SaveRetentionFollowUpRequest{
		Name: "Mobile return target", FollowUpDays: 30, TargetReturnRateBPS: &target, NotifyIfTargetMissed: true,
	}, nil)
	var targeted api.InsightSavedAccountCohort
	if err := json.Unmarshal(res.Body.Bytes(), &targeted); res.Code != http.StatusCreated || err != nil ||
		targeted.Source.RetentionFollowUp == nil || targeted.Source.RetentionFollowUp.TargetReturnRateBPS == nil ||
		*targeted.Source.RetentionFollowUp.TargetReturnRateBPS != target || !targeted.Source.RetentionFollowUp.NotifyIfTargetMissed {
		t.Fatalf("save target = %d %s", res.Code, res.Body.String())
	}
	targetPath := root + "/saved-cohorts/" + targeted.ID + "/retention-follow-up"
	listCohorts := func(base string) []api.InsightSavedAccountCohort {
		t.Helper()
		res := e.Do(t, http.MethodGet, base+"/saved-cohorts", nil, nil)
		var list api.InsightSavedAccountCohortList
		if err := json.Unmarshal(res.Body.Bytes(), &list); res.Code != http.StatusOK || err != nil {
			t.Fatalf("list cohorts = %d %s", res.Code, res.Body.String())
		}
		return list.Cohorts
	}
	listedTarget := func() api.InsightSavedAccountCohort {
		t.Helper()
		for _, cohort := range listCohorts(root) {
			if cohort.ID == targeted.ID {
				return cohort
			}
		}
		t.Fatal("targeted cohort missing from account cohort list")
		return api.InsightSavedAccountCohort{}
	}
	if row := listedTarget(); row.RetentionFollowUpResult != nil || row.RetentionAlertAvailable == nil || !*row.RetentionAlertAvailable {
		t.Fatalf("open follow-up list row = %+v", row)
	}
	if rows := listCohorts("/v1/projects/flags-events/environments/staging/insights"); len(rows) != 0 {
		t.Fatalf("foreign environment cohort list = %+v", rows)
	}
	res = e.Do(t, http.MethodGet, targetPath, nil, nil)
	var targetProgress api.RetentionFollowUpProgress
	if err := json.Unmarshal(res.Body.Bytes(), &targetProgress); res.Code != http.StatusOK || err != nil ||
		targetProgress.TargetReturnRateBPS == nil || *targetProgress.TargetReturnRateBPS != target || targetProgress.TargetVerdict != "" {
		t.Fatalf("pending target = %d %s", res.Code, res.Body.String())
	}
	clock := fired.AddDate(0, 0, 30)
	runner.Now = func() time.Time { return clock }
	if err := runner.RunRetentionFollowUpCloseoutsOnce(ctx); err != nil {
		t.Fatal(err)
	}
	res = e.Do(t, http.MethodGet, targetPath, nil, nil)
	if err := json.Unmarshal(res.Body.Bytes(), &targetProgress); res.Code != http.StatusOK || err != nil ||
		targetProgress.FinalizedAt == nil || targetProgress.TargetVerdict != api.RetentionFollowUpTargetMet {
		t.Fatalf("finalized target = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodGet, alertPath, nil, nil)
	if err := json.Unmarshal(res.Body.Bytes(), &restored); res.Code != http.StatusOK || err != nil ||
		len(restored.FollowUps) != 2 || restored.FollowUps[1].CohortID != targeted.ID ||
		restored.FollowUps[1].Result == nil || restored.FollowUps[1].Result.TargetVerdict != api.RetentionFollowUpTargetMet {
		t.Fatalf("alert target = %d %s", res.Code, res.Body.String())
	}
	if row := listedTarget(); row.RetentionFollowUpResult == nil || row.RetentionFollowUpResult.FinalizedAt == nil ||
		!row.RetentionFollowUpResult.FinalizedAt.Equal(clock) || row.RetentionFollowUpResult.TargetVerdict != api.RetentionFollowUpTargetMet {
		t.Fatalf("finalized follow-up list row = %+v", row)
	}
	var removed int64
	for _, day := range []time.Time{fired, fired.Add(time.Hour)} {
		deleted, err := store.DeleteAnalyticsEventsOfDay(ctx, env.ID, day, len(events))
		if err != nil {
			t.Fatal(err)
		}
		removed += deleted
	}
	if removed < 2 {
		t.Fatalf("removed %d events from the return days", removed)
	}
	previousAlertPath := root + "/saved/checkout/retention-alert-history/" + priorAlert.ID
	res = e.Do(t, http.MethodGet, previousAlertPath, nil, nil)
	var previous api.RetentionAlertSnapshot
	if err := json.Unmarshal(res.Body.Bytes(), &previous); res.Code != http.StatusOK || err != nil ||
		len(previous.FollowUps) != 1 || previous.FollowUps[0].CohortID != prior.ID || len(previous.FollowUps[0].EarlierFollowUps) != 0 {
		t.Fatalf("previous alert trend = %d %s", res.Code, res.Body.String())
	}
	later := previous.FollowUps[0].LaterFollowUps
	if len(later) != 2 || later[0].CohortID != saved.ID || later[0].Result.FinalizedAt == nil || !later[0].Result.Until.Equal(until) ||
		later[0].Result.Accounts != 2 || later[0].Result.Returned == nil || *later[0].Result.Returned != 1 ||
		later[1].CohortID != laterCohort.ID || later[1].Result.FinalizedAt == nil || later[1].Result.Returned == nil || *later[1].Result.Returned != 1 {
		t.Fatalf("saved trend point after raw event removal = %+v", later)
	}
	if deleted, err := store.DeleteSavedInsight(ctx, env.ID, report.Key); err != nil || !deleted {
		t.Fatalf("delete source report = %t, %v", deleted, err)
	}
	if row := listedTarget(); row.RetentionAlertAvailable == nil || *row.RetentionAlertAvailable ||
		row.RetentionFollowUpResult == nil || row.RetentionFollowUpResult.TargetVerdict != api.RetentionFollowUpTargetMet {
		t.Fatalf("follow-up after source report deletion = %+v", row)
	}
}
