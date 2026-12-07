package apidserver_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/state"
)

// An event published while handling an async delivery is one hop past it on
// every publish route, so the drain's loop guard sees a handler that
// republishes the event it handles. A retry from another hop stays a
// duplicate: acceptance compares type, schema version and data only.
func TestEventPublishRoutesStampAsyncHop(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store := *e.Store()
	apidserver.MustSeedApp(t, e, "hop-app")
	hops := map[string]int{}
	hopOf := func(id string) int {
		t.Helper()
		for {
			work, err := store.ClaimDuePublishedEvent(t.Context(), time.Now().Add(time.Hour))
			if errors.Is(err, state.ErrNotFound) {
				break
			}
			var envelope events.Envelope
			if err != nil || json.Unmarshal(work.Payload, &envelope) != nil {
				t.Fatal(work, err)
			}
			hops[envelope.ID] = envelope.AsyncHop
		}
		hop, ok := hops[id]
		if !ok && id != "" {
			t.Fatalf("event %s was not recorded (have %v)", id, hops)
		}
		return hop
	}
	at := func(hop string) map[string]string { return map[string]string{api.AsyncHopHeader: hop} }

	appEvent := api.AppPublishEventRequest{Key: "hop-k-1", Type: "order.created", Data: json.RawMessage(`{"n":1}`)}
	if rec := e.Do(t, http.MethodPost, "/v1/apps/hop-app/events:publish", appEvent, at("4")); rec.Code != http.StatusAccepted {
		t.Fatalf("app publish = %d %s", rec.Code, rec.Body)
	}
	// The app's event id is derived from its key; it is the only event so far.
	hopOf("")
	if len(hops) != 1 {
		t.Fatalf("after the app publish recorded %v, want one event", hops)
	}
	for id, got := range hops {
		if got != 5 {
			t.Fatalf("app publish %s hop = %d, want 5", id, got)
		}
	}
	if retry := e.Do(t, http.MethodPost, "/v1/apps/hop-app/events:publish", appEvent, at("9")); retry.Code != http.StatusAccepted {
		t.Fatalf("app publish retry from another hop = %d %s, want a 202 duplicate", retry.Code, retry.Body)
	}

	batch := map[string]any{"events": []api.PublishEventRequest{
		{ID: "hop-b-1", Source: "orders", Type: "order.created", Data: json.RawMessage(`{}`)},
		{ID: "hop-b-2", Source: "orders", Type: "order.paid", Data: json.RawMessage(`{}`)},
	}}
	if rec := e.Do(t, http.MethodPost, "/v1/events:publish-batch", batch, at("7")); rec.Code != http.StatusOK {
		t.Fatalf("batch publish = %d %s", rec.Code, rec.Body)
	}
	for _, id := range []string{"hop-b-1", "hop-b-2"} {
		if got := hopOf(id); got != 8 {
			t.Fatalf("batch event %s hop = %d, want 8", id, got)
		}
	}

	plain := api.PublishEventRequest{ID: "hop-plain", Source: "orders", Type: "order.created", Data: json.RawMessage(`{}`)}
	if rec := e.Do(t, http.MethodPost, "/v1/events:publish", plain, nil); rec.Code != http.StatusAccepted {
		t.Fatalf("publish without a hop = %d %s", rec.Code, rec.Body)
	}
	if got := hopOf("hop-plain"); got != 1 {
		t.Fatalf("publish without a hop = hop %d, want 1", got)
	}
}
