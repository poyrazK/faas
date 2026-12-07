package state_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgIssueBatchRollsBackOnQuota(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, app := seedPgAccountAndApp(t, s, ctx)
	deployment := seedPgDeployment(t, s, ctx, app)
	now := time.Now().UTC()
	limits := api.PlanHobby.IssueLimits()
	// The retained-events cap evicts instead of refusing, so the
	// per-minute rate is the quota that can still stop an export.
	limits.EventsPerMinute = 1
	first := state.RecordIssueParams{
		Credential:  state.IssueCredential{AccountID: account.ID, AppID: app.ID, DeploymentID: deployment.ID, Environment: "application"},
		Event:       api.IssueEvent{EventID: uuid.NewString(), OccurredAt: now, ExceptionType: "Error", SourceKind: "exception"},
		Fingerprint: strings.Repeat("a", 64), Title: "Error", PayloadHash: strings.Repeat("b", 64), GroupingVersion: 1, Limits: limits, Now: now,
	}
	second := first
	second.Event.EventID = uuid.NewString()
	_, err := s.RecordIssueBatch(ctx, []state.RecordIssueParams{first, second})
	var limit *state.IssueLimitError
	if !errors.As(err, &limit) || !limit.Rate || limit.NoCapacityAtBatchStart {
		t.Fatalf("expected quota after a rolled-back prefix, got %v", err)
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM issue_events WHERE app_id=$1", app.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("batch left committed events: %d, %v", count, err)
	}
	first.Limits.EventsPerMinute = 2
	second.Limits.EventsPerMinute = 2
	results, err := s.RecordIssueBatch(ctx, []state.RecordIssueParams{first, second})
	if err != nil || len(results) != 2 || results[0].Duplicate || results[1].Duplicate {
		t.Fatalf("retry after increasing quota: %+v, %v", results, err)
	}
	again, err := s.RecordIssueBatch(ctx, []state.RecordIssueParams{first, second})
	if err != nil || len(again) != 2 || !again[0].Duplicate || !again[1].Duplicate {
		t.Fatalf("exact export retry: %+v, %v", again, err)
	}
	third := first
	third.Event.EventID = uuid.NewString()
	_, err = s.RecordIssueBatch(ctx, []state.RecordIssueParams{third, first})
	if !errors.As(err, &limit) || !limit.Rate || !limit.NoCapacityAtBatchStart {
		t.Fatalf("exhausted batch did not mark initial quota: %v", err)
	}
	_, err = s.RecordIssueBatch(ctx, []state.RecordIssueParams{first, third})
	if !errors.As(err, &limit) || !limit.NoCapacityAtBatchStart {
		t.Fatalf("duplicate-only prefix consumed capacity: %v", err)
	}
}

// A full retained-events store evicts its oldest evidence instead of
// refusing new failures (Issues hunt r138, 2026-12-06).
func TestPgIssueEventsCapEvictsOldest(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, app := seedPgAccountAndApp(t, s, ctx)
	deployment := seedPgDeployment(t, s, ctx, app)
	now := time.Now().UTC().Truncate(time.Microsecond)
	limits := api.PlanHobby.IssueLimits()
	limits.EventsPerApp = 2
	var ids []string
	for i, fp := range []string{"a", "a", "c"} {
		in := state.RecordIssueParams{
			Credential:  state.IssueCredential{AccountID: account.ID, AppID: app.ID, DeploymentID: deployment.ID, Environment: "application"},
			Event:       api.IssueEvent{EventID: uuid.NewString(), OccurredAt: now.Add(time.Duration(i) * time.Second), ExceptionType: "Error", SourceKind: "exception"},
			Fingerprint: strings.Repeat(fp, 64), Title: "Error", PayloadHash: strings.Repeat("b", 64), GroupingVersion: 1, Limits: limits, Now: now.Add(time.Duration(i) * time.Second),
		}
		out, err := s.RecordIssue(ctx, in)
		if err != nil {
			t.Fatalf("event %d refused at the cap: %v", i, err)
		}
		ids = append(ids, in.Event.EventID)
		_ = out
	}
	var kept []string
	rows, err := pool.Query(ctx, "SELECT event_id::text FROM issue_events WHERE app_id=$1 ORDER BY received_at", app.ID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		kept = append(kept, id)
	}
	rows.Close()
	if len(kept) != 2 || kept[0] != ids[1] || kept[1] != ids[2] {
		t.Fatalf("kept %v, want the newest two of %v", kept, ids)
	}
	var retained int64
	if err := pool.QueryRow(ctx, "SELECT retained_count FROM issue_event_usage WHERE app_id=$1", app.ID).Scan(&retained); err != nil || retained != 2 {
		t.Fatalf("retained_count=%d err=%v", retained, err)
	}
}

// Closed issues whose evidence aged out stop counting against the issue
// cap; at the storage ceiling the stalest of them is pruned.
func TestPgIssueCapCountsOnlyActiveGroups(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, app := seedPgAccountAndApp(t, s, ctx)
	deployment := seedPgDeployment(t, s, ctx, app)
	now := time.Now().UTC().Truncate(time.Microsecond)
	limits := api.PlanHobby.IssueLimits()
	limits.IssuesPerApp = 1
	record := func(fp string) (api.IssueEventResponse, error) {
		return s.RecordIssue(ctx, state.RecordIssueParams{
			Credential:  state.IssueCredential{AccountID: account.ID, AppID: app.ID, DeploymentID: deployment.ID, Environment: "application"},
			Event:       api.IssueEvent{EventID: uuid.NewString(), OccurredAt: now, ExceptionType: "Error", SourceKind: "exception"},
			Fingerprint: strings.Repeat(fp, 64), Title: "Error " + fp, PayloadHash: strings.Repeat("b", 64), GroupingVersion: 1, Limits: limits, Now: now,
		})
	}
	first, err := record("a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := record("c"); !errors.Is(err, state.ErrIssueQuota) {
		t.Fatalf("open issue at the cap admitted a second: %v", err)
	}
	if _, err := pool.Exec(ctx, "UPDATE app_issues SET state='resolved', resolved_at=now() WHERE id=$1", first.IssueID); err != nil {
		t.Fatal(err)
	}
	if _, err := record("c"); !errors.Is(err, state.ErrIssueQuota) {
		t.Fatalf("resolved issue with retained events stopped counting: %v", err)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM issue_events WHERE app_id=$1", app.ID); err != nil {
		t.Fatal(err)
	}
	second, err := record("c")
	if err != nil {
		t.Fatalf("resolved issue without evidence still counted: %v", err)
	}
	// Fill the storage ceiling with closed, empty groups older than the
	// rest; the next new issue prunes the stalest one.
	if _, err := pool.Exec(ctx, "UPDATE app_issues SET state='ignored', ignored_until=now()+interval '1 day' WHERE id=$1", second.IssueID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM issue_events WHERE app_id=$1", app.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO app_issues(account_id,app_id,environment,fingerprint,grouping_version,title,state,resolved_at,first_seen_at,last_seen_at)
		SELECT $1,$2,'application',lpad(to_hex(n),64,'0'),1,'old','resolved',now(),now()-interval '30 days',now()-interval '30 days' FROM generate_series(1,2) n`, account.ID, app.ID); err != nil {
		t.Fatal(err)
	}
	var before int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM app_issues WHERE app_id=$1", app.ID).Scan(&before); err != nil || before != api.IssueGroupRowsCapMultiplier {
		t.Fatalf("setup rows=%d err=%v", before, err)
	}
	if _, err := record("d"); err != nil {
		t.Fatalf("ceiling did not prune a stale group: %v", err)
	}
	var after, stale int
	if err := pool.QueryRow(ctx, "SELECT count(*), count(*) FILTER (WHERE title='old') FROM app_issues WHERE app_id=$1", app.ID).Scan(&after, &stale); err != nil || after != before || stale != 1 {
		t.Fatalf("after prune rows=%d stale=%d err=%v", after, stale, err)
	}
}

// Exercise the PgStore boundary directly so the exact-package coverage gate
// includes the release-aware Issues persistence paths, not only their callers.
func TestPg_IssueStoreLifecycle(t *testing.T) {
	s, ctx := pgStore(t)
	account, app := seedPgAccountAndApp(t, s, ctx)
	deployment := seedPgDeployment(t, s, ctx, app)
	store := state.IssueStore(s)
	now := time.Now().UTC().Truncate(time.Microsecond)
	hash := []byte(strings.Repeat("h", 32))
	limits := api.PlanPro.IssueLimits()

	token, err := store.CreateIssueToken(ctx, account.ID, app.ID, api.CreateIssueIngestTokenRequest{
		DeploymentID: deployment.ID,
		Environment:  "application",
		Name:         "coverage-test",
		ExpiresAt:    now.Add(time.Hour),
	}, hash, limits)
	if err != nil {
		t.Fatalf("CreateIssueToken: %v", err)
	}
	credential, err := store.FindIssueToken(ctx, hash, now)
	if err != nil || credential.ID != token.ID || credential.AppID != app.ID {
		t.Fatalf("FindIssueToken = %+v, %v", credential, err)
	}
	if _, err := store.FindIssueToken(ctx, []byte("unknown"), now); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("unknown token error = %v, want ErrNotFound", err)
	}
	tokens, err := store.ListIssueTokens(ctx, app.ID)
	if err != nil || len(tokens) != 1 || tokens[0].ID != token.ID {
		t.Fatalf("ListIssueTokens = %+v, %v", tokens, err)
	}

	event := api.IssueEvent{
		EventID:       uuid.NewString(),
		OccurredAt:    now,
		ExceptionType: "DateFormatError",
		Message:       "invalid customer date format",
		SourceKind:    "exception",
		Frames:        []api.IssueFrame{{File: "export.go", Function: "generate", Line: 12, InApp: true}},
	}
	in := state.RecordIssueParams{
		Credential:      credential,
		Event:           event,
		Fingerprint:     strings.Repeat("a", 64),
		Title:           "DateFormatError: invalid customer date format",
		PayloadHash:     strings.Repeat("b", 64),
		GroupingVersion: 1,
		Limits:          limits,
		Now:             now,
	}
	configuredRules, err := store.SetIssueOwnershipRules(ctx, app.ID, account.ID, []api.IssueOwnershipRule{{SourceKind: "exception", AssigneeAccountID: account.ID}})
	if err != nil || len(configuredRules.Rules) != 1 {
		t.Fatalf("SetIssueOwnershipRules = %+v, %v", configuredRules, err)
	}
	loadedRules, err := store.GetIssueOwnershipRules(ctx, app.ID)
	if err != nil || len(loadedRules.Rules) != 1 || loadedRules.Rules[0].AssigneeAccountID != account.ID {
		t.Fatalf("GetIssueOwnershipRules = %+v, %v", loadedRules, err)
	}
	first, err := store.RecordIssue(ctx, in)
	if err != nil || first.IssueID == "" || first.Duplicate {
		t.Fatalf("RecordIssue first = %+v, %v", first, err)
	}
	createdIssue, err := store.GetIssueDetail(ctx, app.ID, first.IssueID, now.Add(-time.Hour), now.Add(time.Hour), state.IssueDetailCursors{})
	if err != nil || createdIssue.Issue.AssigneeAccountID != account.ID || len(createdIssue.Activity) != 2 {
		t.Fatalf("auto-assigned issue = %+v, %v", createdIssue, err)
	}
	duplicate, err := store.RecordIssue(ctx, in)
	if err != nil || !duplicate.Duplicate || duplicate.IssueID != first.IssueID {
		t.Fatalf("RecordIssue duplicate = %+v, %v", duplicate, err)
	}
	conflict := in
	conflict.PayloadHash = strings.Repeat("c", 64)
	if _, err := store.RecordIssue(ctx, conflict); !errors.Is(err, state.ErrIssueEventConflict) {
		t.Fatalf("reused event ID error = %v, want ErrIssueEventConflict", err)
	}

	listed, err := store.ListIssues(ctx, app.ID, state.IssueListFilter{State: "open", Environment: "application"}, state.IssueCursor{})
	if err != nil || len(listed.Items) != 1 || listed.Items[0].ID != first.IssueID {
		t.Fatalf("ListIssues = %+v, %v", listed, err)
	}
	detail, err := store.GetIssueDetail(ctx, app.ID, first.IssueID, now.Add(-time.Hour), now.Add(time.Hour), state.IssueDetailCursors{})
	if err != nil || len(detail.Events) != 1 || len(detail.Releases) != 1 || detail.Impact.ObservedEvents != 1 {
		t.Fatalf("GetIssueDetail = %+v, %v", detail, err)
	}

	assigned, err := store.ActOnIssue(ctx, app.ID, first.IssueID, account.ID, api.IssueActionRequest{Action: "assign", AssigneeAccountID: account.ID}, now)
	if err != nil || assigned.AssigneeAccountID != account.ID {
		t.Fatalf("assign issue = %+v, %v", assigned, err)
	}
	resolved, err := store.ActOnIssue(ctx, app.ID, first.IssueID, account.ID, api.IssueActionRequest{Action: "resolve", FixedDeploymentID: deployment.ID}, now.Add(time.Second))
	if err != nil || resolved.State != "resolved" || resolved.ResolvedAt == nil {
		t.Fatalf("resolve issue = %+v, %v", resolved, err)
	}
	reopened, err := store.ActOnIssue(ctx, app.ID, first.IssueID, account.ID, api.IssueActionRequest{Action: "reopen"}, now.Add(2*time.Second))
	if err != nil || reopened.State != "open" {
		t.Fatalf("reopen issue = %+v, %v", reopened, err)
	}
	ignoredUntil := now.Add(2 * time.Minute)
	if _, err := store.ActOnIssue(ctx, app.ID, first.IssueID, account.ID, api.IssueActionRequest{Action: "ignore", IgnoredUntil: &ignoredUntil}, now.Add(time.Second)); err != nil {
		t.Fatalf("ignore issue: %v", err)
	}
	if err := s.MaintainIssues(ctx, ignoredUntil.Add(time.Second)); err != nil {
		t.Fatalf("MaintainIssues: %v", err)
	}
	if err := store.RevokeIssueToken(ctx, app.ID, token.ID); err != nil {
		t.Fatalf("RevokeIssueToken: %v", err)
	}
	if _, err := store.FindIssueToken(ctx, hash, now); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("revoked token error = %v, want ErrNotFound", err)
	}
}
