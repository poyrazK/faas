package state_test

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20270101150000
func TestPgReleaseCauseIssuesAreNewInTheRelease(t *testing.T) {
	s, _, ctx := pgStoreWithPool(t)
	account, app := seedPgAccountAndApp(t, s, ctx)
	before, release := seedPgDeployment(t, s, ctx, app), seedPgDeployment(t, s, ctx, app)
	now := time.Now().UTC().Truncate(time.Microsecond)
	raise := func(deployment, fingerprint, title, file string, at time.Time) string {
		t.Helper()
		out, err := s.RecordIssue(ctx, state.RecordIssueParams{Credential: state.IssueCredential{AccountID: account.ID, AppID: app.ID, DeploymentID: deployment, Environment: "application"},
			Event: api.IssueEvent{EventID: uuid.NewString(), OccurredAt: at, ExceptionType: title, Message: "private", SourceKind: "exception", Route: "GET /orders",
				Frames: []api.IssueFrame{{File: file, Line: 42, InApp: true}}},
			Fingerprint: strings.Repeat(fingerprint, 64), Title: title, PayloadHash: strings.Repeat("b", 64), GroupingVersion: 1, Limits: api.PlanPro.IssueLimits(), Now: now})
		if err != nil {
			t.Fatal(err)
		}
		return out.IssueID
	}
	raise(before.ID, "a", "OldError", "/app/old.js", now.Add(-time.Hour))
	raise(release.ID, "a", "OldError", "/app/old.js", now)
	broken := raise(release.ID, "c", "NewError", "/app/first.js", now.Add(-time.Minute))
	raise(release.ID, "c", "NewError", "/app/newest.js", now)
	raise(before.ID, "d", "GoneError", "/app/gone.js", now.Add(-time.Hour))

	got, err := s.ReleaseCauseIssues(ctx, app.ID, release.ID, before.ID, 10)
	if err != nil || len(got) != 1 {
		t.Fatalf("new errors = %+v, %v; want only NewError", got, err)
	}
	if got[0].ID != broken || got[0].Title != "NewError" || got[0].Events != 2 || got[0].Event.Route != "GET /orders" ||
		len(got[0].Event.Frames) != 1 || got[0].Event.Frames[0].File != "/app/newest.js" || got[0].Event.Message != "" {
		t.Errorf("new error = %+v", got[0])
	}
	if other, err := s.ReleaseCauseIssues(ctx, uuid.NewString(), release.ID, before.ID, 10); err != nil || len(other) != 0 {
		t.Errorf("another app's read = %+v, %v", other, err)
	}
	if _, err := s.ReleaseCauseIssues(ctx, app.ID, "nope", before.ID, 10); err == nil {
		t.Error("an invalid deployment ID was accepted")
	}
}
