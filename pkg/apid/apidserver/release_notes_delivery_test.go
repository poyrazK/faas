package apidserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261229180000
func TestReleaseNotesDeliveryAPI(t *testing.T) {
	e, _, app := notesFixture(t)
	ctx, store, acct := context.Background(), *e.Store(), *e.Acct()
	const path = "/v1/apps/shop-api/release-notes-delivery"
	var got api.ReleaseNotesDelivery
	if rec := guardDo(t, e, http.MethodGet, path, nil, &got); rec.Code != http.StatusOK || got.Enabled || got.NotifyChannels == nil || got.Last != nil {
		t.Fatalf("while off = %d %s", rec.Code, rec.Body)
	}
	for name, req := range map[string]api.SetReleaseNotesDeliveryRequest{"no destination": {}, "unknown channel": {NotifyChannels: []string{"nope"}},
		"twice": {NotifyChannels: []string{"team", "team"}}} {
		if rec := guardDo(t, e, http.MethodPut, path, req, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, rec.Code, rec.Body)
		}
	}
	if _, err := store.CreateNotificationChannel(ctx, state.NotificationChannel{AccountID: acct.ID, Name: "team", Kind: "email", Email: "team@example.com"}, 10); err != nil {
		t.Fatal(err)
	}
	if rec := guardDo(t, e, http.MethodPut, path, api.SetReleaseNotesDeliveryRequest{NotifyChannels: []string{"team"}}, &got); rec.Code != http.StatusOK || !got.Enabled || len(got.NotifyChannels) != 1 || got.EnabledAt == nil {
		t.Fatalf("turning it on = %d %s", rec.Code, rec.Body)
	}

	next, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: imageRef('c'), Status: state.DeployPending,
		CommitSHA: "3333333333333333333333333333333333333333", SourceURL: "github://acme/shop@3333333333333333333333333333333333333333"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, next.ID); err != nil {
		t.Fatal(err)
	}
	var events state.ReleaseApprovalEventStore = store
	apidserver.SetReleaseNotesGitHub(e, func(context.Context, string, string, string, string) (githubd.CommitComparison, error) {
		return githubd.CommitComparison{}, errors.New("down")
	})
	now := time.Now().UTC().Add(time.Second)
	apidserver.SendDueReleaseNotes(ctx, e, now)
	if due, err := events.DueReleaseApprovalEvents(ctx, now.Add(time.Hour), 10); err != nil || len(due) != 0 {
		t.Fatalf("sent %+v, %v while GitHub was down", due, err)
	}
	if rec := guardDo(t, e, http.MethodGet, path, nil, &got); got.Last == nil || got.Last.State != api.ReleaseNotesDeliveryWaiting {
		t.Fatalf("while waiting = %s", rec.Body)
	}
	apidserver.SetReleaseNotesGitHub(e, func(context.Context, string, string, string, string) (githubd.CommitComparison, error) {
		return githubd.CommitComparison{Total: 1, Commits: []githubd.ComparedCommit{{SHA: next.CommitSHA, Message: "Add gift cards (#12)", Author: "ada"}}}, nil
	})
	apidserver.SendDueReleaseNotes(ctx, e, now.Add(2*time.Minute))
	apidserver.SendDueReleaseNotes(ctx, e, now.Add(30*time.Minute))
	due, err := events.DueReleaseApprovalEvents(ctx, now.Add(time.Hour), 10)
	if err != nil || len(due) != 1 || due[0].DeploymentID != next.ID {
		t.Fatalf("queued = %+v, %v; want one notice, for the release after it was turned on", due, err)
	}
	var notice alertchannels.ReleaseNotice
	if err := json.Unmarshal(due[0].Payload, &notice); err != nil || notice.Event != alertchannels.EventReleaseNotes || len(notice.Notes.Items) != 1 || notice.Notes.Items[0] != "#12 Add gift cards (ada)" {
		t.Fatalf("notice = %s, %v", due[0].Payload, err)
	}
	got = api.ReleaseNotesDelivery{}
	if rec := guardDo(t, e, http.MethodGet, path, nil, &got); got.Last == nil || got.Last.State != api.ReleaseNotesDeliverySent || got.Last.ChannelState != "pending" {
		t.Fatalf("after sending = %s", rec.Body)
	}
	for range 2 { // Turning it off twice is not an error.
		if rec := guardDo(t, e, http.MethodDelete, path, nil, nil); rec.Code != http.StatusNoContent {
			t.Fatalf("turning it off = %d %s", rec.Code, rec.Body)
		}
	}
}
