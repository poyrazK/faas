//go:build !no_pg

package apidserver_test

import (
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
)

// A running instance reports exceptions with its own gregale:issues workload
// token (ADR-20261206183000): the event is filed under the deployment the
// instance runs, with no stored token to inject, rotate or expire. Other
// audiences and parked instances are refused.
func TestIssueIngestAcceptsWorkloadToken(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanHobby)
	store, acct, ctx := *e.Store(), *e.Acct(), t.Context()
	app := apidserver.SeedPGApp(t, e, "issues-workload")
	// Postgres admission takes a node id, not the default node's name.
	node, err := store.ComputeNodeByName(ctx, state.DefaultLocalNodeName)
	if err != nil {
		t.Fatal(err)
	}
	instance := func(scope, st string) (state.Deployment, state.Instance) {
		t.Helper()
		dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: scope, Kind: state.DeploymentKindImage,
			ImageDigest: "sha256:" + uuid.NewString(), Status: state.DeployLive, CreatedAt: time.Now().UTC()})
		if err != nil {
			t.Fatalf("deployment: %v", err)
		}
		in, err := store.CreateInstance(ctx, app.ID, dep.ID, st, app.RAMMB, node.ID, "")
		if err != nil {
			t.Fatal(err)
		}
		return dep, in
	}
	// As in the event-ack workload test: a stage instance runs, the
	// production one is parked.
	liveDep, live := instance("staging", string(state.StateRunning))
	_, parked := instance("", string(state.StateParked))

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := workloadidentity.NewSigner(key, workloadidentity.DefaultIssuer, "issues-test", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if *(*e.S()).WorkloadVerifier(), err = workloadidentity.NewVerifier(signer.JWKS(), workloadidentity.DefaultIssuer); err != nil {
		t.Fatal(err)
	}
	bearer := func(in state.Instance, audience string) map[string]string {
		t.Helper()
		token, err := signer.MintEnvironment(time.Now(), acct.ID, app.ID, in.ID, "", audience)
		if err != nil {
			t.Fatal(err)
		}
		return map[string]string{"Authorization": "Bearer " + token.AccessToken}
	}
	event := func() api.IssueEvent {
		return api.IssueEvent{EventID: uuid.NewString(), OccurredAt: time.Now().UTC(), ExceptionType: "WorkloadError", Message: "boom", SourceKind: "exception"}
	}
	path := "/v1/apps/" + app.Slug + "/issue-events"
	for name, auth := range map[string]map[string]string{
		"queues audience": bearer(live, workloadidentity.QueuesAudience),
		"parked instance": bearer(parked, workloadidentity.IssuesAudience),
	} {
		if r := e.Do(t, http.MethodPost, path, event(), auth); r.Code != http.StatusUnauthorized {
			t.Fatalf("%s: %d %s", name, r.Code, r.Body)
		}
	}
	ev := event()
	r := e.Do(t, http.MethodPost, path, ev, bearer(live, workloadidentity.IssuesAudience))
	if r.Code != http.StatusAccepted {
		t.Fatalf("workload ingest: %d %s", r.Code, r.Body)
	}
	var deploymentID string
	if err := (*e.Pool()).QueryRow(ctx, `SELECT deployment_id::text FROM issue_events WHERE event_id = $1`, ev.EventID).Scan(&deploymentID); err != nil {
		t.Fatal(err)
	}
	if deploymentID != liveDep.ID {
		t.Fatalf("event filed under %s, want the instance's deployment %s", deploymentID, liveDep.ID)
	}
}

// A manual ingest token keeps working through the app's old slug after a
// rename (r142): the token names the app, the slug only has to name it too.
func TestIssueIngestTokenSurvivesRename(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanHobby)
	app := apidserver.SeedPGApp(t, e, "issues-before-rename")
	dep := apidserver.IssueSeedDeployment(t, e, app, 1)
	token := apidserver.IssueCreateToken(t, e, app.Slug, dep)
	if r := e.Do(t, http.MethodPost, "/v1/apps/"+app.Slug+"/rename", api.RenameAppRequest{NewSlug: "issues-after-rename"}, nil); r.Code/100 != 2 {
		t.Fatalf("rename: %d %s", r.Code, r.Body)
	}
	for _, slug := range []string{"issues-before-rename", "issues-after-rename"} {
		event := api.IssueEvent{EventID: uuid.NewString(), OccurredAt: time.Now().UTC(), ExceptionType: "RenameError", Message: "boom", SourceKind: "exception"}
		if r := apidserver.IssueSend(t, e, slug, token, event); r.Code != http.StatusAccepted {
			t.Fatalf("ingest via %s: %d %s", slug, r.Code, r.Body)
		}
	}
	other := apidserver.SeedPGApp(t, e, "issues-other")
	event := api.IssueEvent{EventID: uuid.NewString(), OccurredAt: time.Now().UTC(), ExceptionType: "RenameError", Message: "boom", SourceKind: "exception"}
	if r := apidserver.IssueSend(t, e, other.Slug, token, event); r.Code != http.StatusUnauthorized && r.Code != http.StatusNotFound {
		t.Fatalf("token accepted for another app: %d %s", r.Code, r.Body)
	}
}
