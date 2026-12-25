package journeys

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

// The subscription testdata/event-worker declares. It is fixed so every run
// deploys the same source; each run publishes its own event ids.
const (
	eventJourneySource = "e2ej.journeys"
	eventJourneyType   = "journey.ping"
	// eventJourneyTypedType has a registered schema. Schemas are immutable
	// and cannot be deleted, so every run registers the same one.
	eventJourneyTypedType = "journey.typed"
)

// TestEventDelivery publishes events to a subscribed function and follows
// them through routing, the handler, idempotent republish, an identity
// conflict, a filtered event, a registered schema, a replay to a subscriber
// that came later, and the dead-letter queue (inventory row 98, the event GA
// gate, ADR-20261029093000, and the beta, ADR-20261225004730). It skips while
// events are not enabled for the account.
func TestEventDelivery(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	requireCapabilities(t, tg, "events", "event-subscriptions")
	slug := tg.app(t, "events")
	prefix := "e2ej-" + tg.runID + "-"
	s := newStory(t)

	// Published before the subscriber exists, for the replay below.
	earlyID := prefix + "early"
	var earlyAcceptedAt time.Time
	s.step("publish_before_subscriber", func(t *testing.T) {
		out := object(t, tg.ok(t, time.Minute, "event", "publish", eventJourneySource, eventJourneyType,
			"--id", earlyID, "--data", `{"deliver":true}`).stdout)
		at, err := time.Parse(time.RFC3339Nano, str(out, "accepted_at"))
		if err != nil {
			t.Fatalf("accepted_at: %v: %s", err, compact(out))
		}
		earlyAcceptedAt = at
	})
	s.step("deploy_subscriber", func(t *testing.T) {
		tg.deployWith(t, slug, false, "--path", fixtureSource(t, "event-worker"))
	})
	var subscriptionID string
	s.check("subscription_listed", func(t *testing.T) {
		res := tg.ok(t, time.Minute, "event", "subscription", "list", slug)
		subs := items(object(t, res.stdout), "subscriptions")
		for _, sub := range subs {
			if str(sub, "source") == eventJourneySource && str(sub, "type") == eventJourneyType && field(sub, "enabled") == true {
				subscriptionID = str(sub, "id")
				return
			}
		}
		t.Fatalf("no enabled %s/%s subscription on %s: %s", eventJourneySource, eventJourneyType, slug, compact(subs))
	})

	deliverID := prefix + "deliver"
	var acceptedAt, invocationID string
	s.step("publish_and_deliver", func(t *testing.T) {
		start := time.Now()
		out := object(t, tg.ok(t, time.Minute, "event", "publish", eventJourneySource, eventJourneyType,
			"--id", deliverID, "--data", `{"deliver":true}`).stdout)
		acceptedAt = str(out, "accepted_at")
		if str(out, "id") != deliverID || acceptedAt == "" {
			t.Fatalf("event publish: %s", compact(out))
		}
		recipient := waitRecipient(t, tg, deliverID, slug, 5*time.Minute, func(r map[string]any) bool {
			return str(r, "routing.state") == "enqueued" && str(r, "execution.state") == "completed"
		})
		invocationID = str(recipient, "execution.invocation_id")
		t.Logf("metric event_publish_to_handler_completed_ms=%d", time.Since(start).Milliseconds())
	})
	s.check("handler_saw_envelope", func(t *testing.T) {
		line := "e2e-event id=" + deliverID
		eventually(t, "handler log line in `gregale logs`", 3*time.Minute, 5*time.Second, func() (bool, string) {
			res := tg.run(t, time.Minute, "logs", slug, "--grep", deliverID, "--since", "30m")
			if res.exit != 0 {
				return false, res.problem()
			}
			return strings.Contains(string(res.stdout), line), "no " + line + " in output: " + tail(string(res.stdout), 300)
		})
	})
	s.check("republish_is_idempotent", func(t *testing.T) {
		out := object(t, tg.ok(t, time.Minute, "event", "publish", eventJourneySource, eventJourneyType,
			"--id", deliverID, "--data", `{"deliver":true}`).stdout)
		if str(out, "accepted_at") != acceptedAt {
			t.Errorf("republish answered accepted_at %q, want the original %q", str(out, "accepted_at"), acceptedAt)
		}
		receipt := eventReceipt(t, tg, deliverID)
		var mine []map[string]any
		for _, r := range items(receipt, "recipients") {
			if str(r, "app_slug") == slug {
				mine = append(mine, r)
			}
		}
		if len(mine) != 1 || str(mine[0], "execution.invocation_id") != invocationID {
			t.Errorf("republish changed the delivery: want one recipient with invocation %s, got %s", invocationID, compact(mine))
		}
	})
	s.check("identity_conflict_refused", func(t *testing.T) {
		res := tg.run(t, time.Minute, "event", "publish", eventJourneySource, eventJourneyType,
			"--id", deliverID, "--data", `{"deliver":true,"changed":true}`)
		if res.exit == 0 || res.problemCode() != "conflict" {
			t.Fatalf("publishing different data under an accepted id: exit %d, %s; want a conflict", res.exit, res.problem())
		}
	})
	s.check("filter_skips_event", func(t *testing.T) {
		id := prefix + "filtered"
		tg.ok(t, time.Minute, "event", "publish", eventJourneySource, eventJourneyType, "--id", id, "--data", `{"deliver":false}`)
		recipient := waitRecipient(t, tg, id, slug, 5*time.Minute, func(r map[string]any) bool {
			return str(r, "routing.state") == "filtered"
		})
		if field(recipient, "execution") != nil {
			t.Errorf("a filtered event reached the handler: %s", compact(recipient))
		}
	})
	s.check("replay_reaches_later_subscriber", func(t *testing.T) {
		requireCapabilities(t, tg, "event-replays")
		if subscriptionID == "" {
			t.Fatal("no subscription id to replay to")
		}
		if got := recipientOf(eventReceipt(t, tg, earlyID), slug); got != nil {
			t.Fatalf("an event published before the subscriber already has it as a recipient: %s", compact(got))
		}
		backfillItem(t, tg, slug, subscriptionID, earlyID, earlyAcceptedAt, func(item map[string]any) bool {
			return str(item, "state") == "enqueued"
		})
		// Items report routing; the receipt reports the handler.
		recipient := waitRecipient(t, tg, earlyID, slug, 5*time.Minute, func(r map[string]any) bool {
			return str(r, "execution.state") == "completed"
		})
		if str(recipient, "origin") != "backfill" {
			t.Errorf("replayed recipient origin %q, want backfill: %s", str(recipient, "origin"), compact(recipient))
		}
		invocationID := str(recipient, "execution.invocation_id")
		// The same range again does not run the handler a second time.
		backfillItem(t, tg, slug, subscriptionID, earlyID, earlyAcceptedAt, func(item map[string]any) bool {
			return str(item, "state") == "skipped_existing"
		})
		if again := recipientOf(eventReceipt(t, tg, earlyID), slug); str(again, "execution.invocation_id") != invocationID {
			t.Errorf("the second backfill changed the delivery: want invocation %s, got %s", invocationID, compact(again))
		}
	})
	s.check("schema_validates_publishes", func(t *testing.T) {
		requireCapabilities(t, tg, "event-schemas")
		key := tg.scopedKey(t, "events", "deploy:write", "apps:read")
		schema := func(amount string) map[string]any {
			return map[string]any{"source": eventJourneySource, "type": eventJourneyTypedType, "version": "v1",
				"schema": map[string]any{"type": "object", "required": []string{"deliver", "amount"},
					"properties": map[string]any{"amount": map[string]any{"type": amount}}}}
		}
		if res := tg.apiCall(http.MethodPost, "/v1/event-schemas", schema("number"), key); res.status != http.StatusCreated && res.status != http.StatusOK {
			t.Fatalf("register schema: %s", res)
		}
		if res := tg.apiCall(http.MethodPost, "/v1/event-schemas", schema("string"), key); res.status != http.StatusConflict {
			t.Errorf("changing a registered version: %s, want 409", res)
		}
		query := url.Values{"source": {eventJourneySource}, "type": {eventJourneyTypedType}}
		if res := tg.apiCall(http.MethodGet, "/v1/event-schemas?"+query.Encode(), nil, key); res.status != http.StatusOK || !strings.Contains(string(res.body), `"v1"`) {
			t.Errorf("list schemas: %s, want v1", res)
		}
		publish := func(id, version string, amount any) httpResult {
			body := map[string]any{"id": id, "source": eventJourneySource, "type": eventJourneyTypedType,
				"data": map[string]any{"deliver": true, "amount": amount}}
			if version != "" {
				body["schemaversion"] = version
			}
			return tg.apiCall(http.MethodPost, "/v1/events:publish", body, key)
		}
		if res := publish(prefix+"typed-unversioned", "", 5); res.status != http.StatusUnprocessableEntity {
			t.Errorf("publish without a schema version: %s, want 422", res)
		}
		if res := publish(prefix+"typed-invalid", "v1", "five"); res.status != http.StatusUnprocessableEntity {
			t.Errorf("publish data the schema refuses: %s, want 422", res)
		}
		id := prefix + "typed"
		if res := publish(id, "v1", 5); res.status != http.StatusAccepted {
			t.Fatalf("publish valid data: %s, want 202", res)
		}
		waitRecipient(t, tg, id, slug, 5*time.Minute, func(r map[string]any) bool {
			return str(r, "execution.state") == "completed"
		})
	})
	s.check("dead_letter_and_replay", func(t *testing.T) {
		requireCapabilities(t, tg, "dead-letter-queues")
		id := prefix + "fail"
		// The handler refuses the event until recovered, standing in for a
		// dependency that is down and comes back.
		recovered := time.Now().Add(time.Minute)
		tg.ok(t, time.Minute, "event", "publish", eventJourneySource, eventJourneyType,
			"--id", id, "--data", `{"deliver":true,"fail_until":"`+recovered.UTC().Format(time.RFC3339)+`"}`)
		// Every attempt fails, so the delivery spends the fixture's
		// retry_policy (two attempts a second apart) and is dead-lettered.
		// The plan's own budget would back off for up to 95 minutes.
		var dead map[string]any
		eventually(t, "failed delivery in `gregale dlq list`", 5*time.Minute, 5*time.Second, func() (bool, string) {
			res := tg.run(t, time.Minute, "dlq", "list", slug, "--source", "invocation", "--limit", "200")
			if res.exit != 0 {
				return false, res.problem()
			}
			for _, event := range items(object(t, res.stdout), "events") {
				if strings.Contains(compact(field(event, "payload")), id) {
					dead = event
					return true, ""
				}
			}
			return false, "receipt: " + compact(recipientOf(eventReceipt(t, tg, id), slug))
		})
		if origin := str(dead, "origin"); origin != "event_subscription" {
			t.Errorf("dead letter origin %q, want event_subscription: %s", origin, compact(dead))
		}
		time.Sleep(time.Until(recovered.Add(5 * time.Second)))
		replayed := object(t, tg.ok(t, time.Minute, "dlq", "replay", slug, str(dead, "id")).stdout)
		if str(replayed, "replayed_at") == "" {
			t.Errorf("dlq replay did not record replayed_at: %s", compact(replayed))
		}
		waitRecipient(t, tg, id, slug, 5*time.Minute, func(r map[string]any) bool {
			return str(r, "execution.state") == "completed"
		})
	})
}

// requireCapabilities skips unless every capability is enabled for the
// account, quoting the server's reason.
func requireCapabilities(t *testing.T, tg *target, keys ...string) {
	t.Helper()
	view := object(t, tg.ok(t, time.Minute, "feature", "list").stdout)
	byKey := map[string]map[string]any{}
	for _, capability := range items(view, "capabilities") {
		byKey[str(capability, "key")] = capability
	}
	hidden, _ := field(view, "hidden_capabilities").([]any)
	for _, key := range keys {
		if slices.Contains(hidden, any(key)) {
			t.Skipf("capability %s is not released to this account (`gregale feature list` lists it hidden)", key)
		}
		capability, ok := byKey[key]
		if !ok {
			t.Skipf("capability %s is not in this installation's catalog", key)
		}
		if field(capability, "enabled") != true {
			t.Skipf("capability %s is not enabled for this account (%s): %s", key,
				str(capability, "unavailable_reason"), str(capability, "unavailable_detail"))
		}
	}
}

// eventReceipt reads an event's receipt through `gregale event get`.
func eventReceipt(t *testing.T, tg *target, id string) map[string]any {
	t.Helper()
	return object(t, tg.ok(t, time.Minute, "event", "get", "--source", eventJourneySource, "--id", id).stdout)
}

// backfillItem replays the second of events accepted from acceptedAt on to a
// subscription and waits until the job's item for the event satisfies done.
func backfillItem(t *testing.T, tg *target, slug, subscriptionID, id string, acceptedAt time.Time, done func(map[string]any) bool) {
	t.Helper()
	job := object(t, tg.ok(t, time.Minute, "event", "backfill", "create", slug, "--subscription-id", subscriptionID,
		"--from", acceptedAt.Format(time.RFC3339Nano), "--until", acceptedAt.Add(time.Second).Format(time.RFC3339Nano), "--yes").stdout)
	jobID := str(job, "id")
	eventually(t, "event "+id+" in backfill "+jobID, 5*time.Minute, 3*time.Second, func() (bool, string) {
		page := object(t, tg.ok(t, time.Minute, "event", "backfill", "items", jobID, "--limit", "100").stdout)
		for _, item := range items(page, "items") {
			if str(item, "event_id") == id {
				return done(item), "item: " + compact(item)
			}
		}
		return false, "items: " + compact(page)
	})
}

// waitRecipient waits until the receipt's recipient for slug satisfies done.
func waitRecipient(t *testing.T, tg *target, id, slug string, timeout time.Duration, done func(map[string]any) bool) map[string]any {
	t.Helper()
	var recipient map[string]any
	eventually(t, "event "+id+" recipient "+slug, timeout, 3*time.Second, func() (bool, string) {
		recipient = recipientOf(eventReceipt(t, tg, id), slug)
		return recipient != nil && done(recipient), "recipient: " + compact(recipient)
	})
	return recipient
}

func recipientOf(receipt map[string]any, slug string) map[string]any {
	for _, r := range items(receipt, "recipients") {
		if str(r, "app_slug") == slug {
			return r
		}
	}
	return nil
}

// items reads a JSON array of objects at path.
func items(v any, path string) []map[string]any {
	list, _ := field(v, path).([]any)
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		if doc, ok := item.(map[string]any); ok {
			out = append(out, doc)
		}
	}
	return out
}
