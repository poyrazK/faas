package receivers

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
	"github.com/onebox-faas/faas/pkg/api"
)

// A gateway 5xx record waits until the grace after its request has passed,
// so the app's exception report for that request is stored first and the
// response joins it (Issues prod hunt r119). A record already past the grace,
// or one that would overfill the hold, is recorded at once.
func TestHTTPIssueRecordWaitsForTheAppsExceptionReport(t *testing.T) {
	newReq := func(app string, received time.Time) *apidpb.IncrementAppErrorRequest {
		return &apidpb.IncrementAppErrorRequest{AccountId: uuid.NewString(), AppId: app, DeploymentId: uuid.NewString(), RequestId: uuid.NewString(), IssueEventId: uuid.NewString(), RouteTemplate: "GET /orders", HttpStatus: 500, ErrorClass: "unhandled", Fingerprint: strings.Repeat("a", 64), ReceivedAtUnixMs: received.UnixMilli()}
	}
	newReceiver := func() (*appErrorsReceiver, *issueCaptureStore) {
		store := &issueCaptureStore{countingAppErrorsStore: &countingAppErrorsStore{plan: api.PlanHobby}, events: make(chan struct{}, 4)}
		receiver := NewAppErrorsReceiver(store, nil, true)
		receiver.issueGrace = 300 * time.Millisecond
		return receiver, store
	}
	recorded := func(t *testing.T, store *issueCaptureStore, within time.Duration) bool {
		t.Helper()
		select {
		case <-store.events:
			return true
		case <-time.After(within):
			return false
		}
	}

	t.Run("fresh record is held", func(t *testing.T) {
		receiver, store := newReceiver()
		if got := receiver.enqueueHTTPIssue(newReq(uuid.NewString(), time.Now())); got != "queued" {
			t.Fatalf("handoff = %q", got)
		}
		if recorded(t, store, 100*time.Millisecond) {
			t.Fatal("recorded before the app's exception report could arrive")
		}
		if !recorded(t, store, 2*time.Second) {
			t.Fatal("held record was never recorded")
		}
	})
	t.Run("record past the grace is not held", func(t *testing.T) {
		receiver, store := newReceiver()
		receiver.enqueueHTTPIssue(newReq(uuid.NewString(), time.Now().Add(-time.Minute)))
		if !recorded(t, store, 200*time.Millisecond) {
			t.Fatal("an old record waited")
		}
	})
	t.Run("full hold records at once", func(t *testing.T) {
		receiver, store := newReceiver()
		app := uuid.NewString()
		receiver.issueHeldApps = map[string]int{app: issueHeldPerApp}
		receiver.issueHeldCount = issueHeldPerApp
		receiver.enqueueHTTPIssue(newReq(app, time.Now()))
		if !recorded(t, store, 200*time.Millisecond) {
			t.Fatal("a record past the hold bound was delayed instead of recorded")
		}
	})
	t.Run("tests and the retry RPC record at once", func(t *testing.T) {
		store := &issueCaptureStore{countingAppErrorsStore: &countingAppErrorsStore{plan: api.PlanHobby}, events: make(chan struct{}, 1)}
		receiver := NewAppErrorsReceiver(store, nil, true) // no grace unless registered
		receiver.enqueueHTTPIssue(newReq(uuid.NewString(), time.Now()))
		if !recorded(t, store, 200*time.Millisecond) {
			t.Fatal("a receiver without a grace held the record")
		}
	})
}
