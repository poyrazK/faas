package journeys

import (
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

// TestQueuePush is the push half of the queues journey (row 99): the
// queue-worker starter deployed as a customer deploys it. Its gregale.yaml
// declares a push binding with three attempts, so a sent message runs the
// handler with nothing listening for it, a batch drains, and a message the
// handler throws on is retried and then dead-lettered with its error.
func TestQueuePush(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	journey := t
	slug := tg.app(t, "queuepush")
	dir := filepath.Join(t.TempDir(), "worker")
	var key string
	s := newStory(t)

	binding := func(t *testing.T) map[string]any {
		t.Helper()
		doc := object(t, tg.ok(t, time.Minute, "queue", "status", slug).stdout)
		for _, b := range items(doc, "bindings") {
			if str(b, "name") == "default" {
				return b
			}
		}
		t.Fatalf("queue status lists no default binding: %s", compact(doc))
		return nil
	}
	invocation := func(t *testing.T, id string) map[string]any {
		t.Helper()
		res := tg.run(t, time.Minute, "invocation", "get", id)
		if res.exit != 0 {
			return map[string]any{"problem": res.problem()}
		}
		return object(t, res.stdout)
	}

	s.step("queues_enabled", func(t *testing.T) {
		featureEnabled(t, tg, "queues", "queue-bindings")
	})
	s.step("deploy_starter", func(t *testing.T) {
		tg.ok(t, 2*time.Minute, "init", "--template", "queue-worker", "--path", dir)
		tg.deployWith(t, slug, false, "--path", dir)
		if b := binding(t); str(b, "mode") != "push" || !truthy(field(b, "enabled")) {
			t.Fatalf("the starter's binding = %s, want an enabled push binding", compact(b))
		}
		key, _ = tg.scopedKeyWithID(t, journey, "queue-push-send", "queues:send")
	})
	s.step("sent_message_runs", func(t *testing.T) {
		sent := object(t, tg.ok(t, time.Minute, "queue", "send", slug, "--queue-name", "default",
			"--payload", `{"job_id":"e2e-`+tg.runID+`"}`).stdout)
		id := str(sent, "id")
		if id == "" {
			t.Fatalf("queue send printed no message id: %s", compact(sent))
		}
		eventually(t, "the handler completes the message", 5*time.Minute, 3*time.Second, func() (bool, string) {
			inv := invocation(t, id)
			if state := str(inv, "state"); state == "failed" || state == "cancelled" || state == "dead_letter" {
				t.Fatalf("the message ended %s: %s", state, compact(inv))
			}
			return str(inv, "state") == "completed", compact(inv)
		})
	})
	s.check("batch_drains", func(t *testing.T) {
		messages := make([]map[string]any, 20)
		for i := range messages {
			messages[i] = map[string]any{"payload": map[string]any{"job_id": fmt.Sprintf("batch-%d", i)}}
		}
		before := num(binding(t), "dead_letter")
		r := tg.apiCall(http.MethodPost, "/v1/apps/"+slug+"/queues/send-batch",
			map[string]any{"queue_name": "default", "messages": messages}, key)
		if r.status != http.StatusOK {
			t.Fatalf("batch send: %s", r)
		}
		results := items(jsonBody(t, r), "results")
		if len(results) != len(messages) {
			t.Fatalf("batch send answered %d results for %d messages", len(results), len(messages))
		}
		start := time.Now()
		for _, result := range results {
			if str(result, "status") != "accepted" {
				t.Fatalf("message not accepted: %s", compact(result))
			}
		}
		eventually(t, "the push binding drains the batch", 5*time.Minute, 3*time.Second, func() (bool, string) {
			b := binding(t)
			return num(b, "depth") == 0 && num(b, "in_flight") == 0, compact(b)
		})
		t.Logf("metric queue_push_drain_seconds=%.0f", time.Since(start).Seconds())
		if after := num(binding(t), "dead_letter"); after != before {
			t.Fatalf("the batch dead-lettered %v messages", after-before)
		}
	})
	s.check("failing_message_is_dead_lettered", func(t *testing.T) {
		// The starter throws on a malformed verification payload.
		sent := object(t, tg.ok(t, time.Minute, "queue", "send", slug, "--queue-name", "default",
			"--payload", `{"gregale_queue_canary":"e2e-`+tg.runID+`"}`).stdout)
		id := str(sent, "id")
		var last map[string]any
		eventually(t, "the failing message is dead-lettered", 5*time.Minute, 5*time.Second, func() (bool, string) {
			last = invocation(t, id)
			return str(last, "state") == "dead_letter", compact(last)
		})
		if got := num(last, "attempts"); got != 3 {
			t.Errorf("dead-lettered after %v attempts, want the binding's 3: %s", got, compact(last))
		}
		requireCapabilities(t, tg, "dead-letter-queues")
		for _, event := range items(object(t, tg.ok(t, time.Minute, "dlq", "list", slug, "--limit", "200").stdout), "events") {
			if compact(field(event, "payload.gregale_queue_canary")) == fmt.Sprintf("%q", "e2e-"+tg.runID) {
				return
			}
		}
		t.Errorf("`gregale dlq list` does not list the failed message %s", id)
	})
}
