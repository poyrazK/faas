package state_test

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// An older release that serves again after the fix was rolled back has
// regressed the issue (r132); one still draining beside the live fix has not.
func TestPg_IssueRollbackRegresses(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, app := seedPgAccountAndApp(t, s, ctx)
	old := seedPgDeployment(t, s, ctx, app)
	fix := seedPgDeployment(t, s, ctx, app)
	now := time.Now().UTC().Truncate(time.Microsecond)
	for i, d := range []state.Deployment{old, fix} {
		if _, err := pool.Exec(ctx, "UPDATE deployments SET created_at=$2, status='live' WHERE id=$1", d.ID, now.Add(time.Duration(i-2)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	record := func(dep state.Deployment, at time.Time) api.IssueEventResponse {
		t.Helper()
		e := api.IssueEvent{EventID: uuid.NewString(), OccurredAt: at, ExceptionType: "a", Message: "a", SourceKind: "exception"}
		out, err := s.RecordIssue(ctx, state.RecordIssueParams{Credential: state.IssueCredential{AccountID: account.ID, AppID: app.ID, DeploymentID: dep.ID, Environment: "application"}, Event: e, Fingerprint: strings.Repeat("a", 64), Title: "a", PayloadHash: strings.Repeat("c", 64), GroupingVersion: 1, Limits: api.PlanPro.IssueLimits(), Now: at})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	first := record(old, now.Add(-30*time.Minute))
	if _, err := s.ActOnIssue(ctx, app.ID, first.IssueID, account.ID, api.IssueActionRequest{Action: "resolve", FixedDeploymentID: fix.ID}, now.Add(-29*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if draining := record(old, now.Add(-20*time.Minute)); draining.Regressed {
		t.Fatal("an old release draining beside the live fix regressed the issue")
	}
	if _, err := pool.Exec(ctx, "UPDATE deployments SET status='superseded' WHERE id=$1", fix.ID); err != nil {
		t.Fatal(err)
	}
	if rolledBack := record(old, now.Add(-10*time.Minute)); !rolledBack.Regressed {
		t.Fatal("a rollback to the release before the fix did not regress the issue")
	}
}
