//go:build !no_pg

package state_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/state"
)

// TestPg_SandboxEventTriggersPublish drives every branch of the sandbox event
// triggers (ADR-20261210083328) on constraint-free temporary copies of the
// four sandbox tables, carrying the real trigger functions. Each published
// event must reach the bus and, for an account receiver naming its type, one
// webhook delivery keyed by the event's id. No message, command or label
// outside the session's own labels may leak.
func TestPg_SandboxEventTriggersPublish(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	acct, err := s.CreateAccount(ctx, "sandbox-triggers@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "sandbox-triggers", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 1, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = state.Store(s).(state.EventSubscriptionStore).UpsertEventSubscription(ctx, acct.ID, app.ID, api.SandboxEventSource, "sandbox.*", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	limits, _ := api.LimitsFor(api.PlanPro)
	hook, err := s.CreateAccountReleaseWebhookIfUnderQuota(ctx, state.AppWebhook{AccountID: acct.ID, TargetURL: "https://example.com/sandboxes",
		SecretSealed: []byte("sealed"), Enabled: true, EventFilter: []string{api.SandboxEventEnded, api.SandboxEventJobFinished, api.SandboxEventRunFinished}}, limits)
	if err != nil {
		t.Fatal(err)
	}

	// ADR-20261226103000: a telemetry destination gets every event but an
	// action's, one for metrics alone gets the starts it counts, a disabled one
	// nothing.
	if _, err := pool.Exec(ctx, `INSERT INTO sandbox_telemetry_destinations (account_id, name, endpoint, signals, enabled) VALUES
		($1, 'logs', 'https://otel.example.com', '{logs}', true), ($1, 'metrics', 'https://otel.example.com', '{metrics}', true),
		($1, 'off', 'https://otel.example.com', '{metrics,logs}', false)`, acct.ID); err != nil {
		t.Fatal(err)
	}

	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	shadow := func(table, fn string) {
		t.Helper()
		exec(`CREATE TEMP TABLE ` + table + ` AS SELECT * FROM public.` + table + ` WITH NO DATA`)
		exec(`CREATE TRIGGER t AFTER UPDATE OF state ON pg_temp.` + table + ` FOR EACH ROW EXECUTE FUNCTION ` + fn + `()`)
	}
	shadow("sandbox_sessions", "publish_sandbox_session_events")
	shadow("sandbox_jobs", "publish_sandbox_job_events")
	shadow("sandbox_actions", "publish_sandbox_action_events")
	shadow("sandbox_browser_recordings", "publish_sandbox_recording_events")
	shadow("sandbox_desktop_runs", "publish_sandbox_run_events")

	box, bare, job, action, recording := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	session := func(id uuid.UUID, labels string) {
		exec(`INSERT INTO pg_temp.sandbox_sessions (id, account_id, kind, preset, state, labels, outcome_message)
			VALUES ($1, $2, 'persistent', 'base', 'queued', $3::jsonb, 'secret outcome')`, id, acct.ID, labels)
	}
	session(box, `{"team":"search"}`)
	setState := func(table string, id uuid.UUID, to string) {
		exec(`UPDATE pg_temp.`+table+` SET state = $2 WHERE id = $1`, id, to)
	}
	setState("sandbox_sessions", box, "starting") // nothing
	setState("sandbox_sessions", box, "ready")    // sandbox.ready
	setState("sandbox_sessions", box, "frozen")   // idle bookkeeping: nothing
	setState("sandbox_sessions", box, "ready")    // thaw: nothing
	setState("sandbox_sessions", box, "pausing")  // nothing
	setState("sandbox_sessions", box, "paused")   // sandbox.paused
	setState("sandbox_sessions", box, "resuming") // nothing
	setState("sandbox_sessions", box, "paused")   // a resume whose lease ran out: still the same pause, nothing
	setState("sandbox_sessions", box, "resuming") // nothing
	setState("sandbox_sessions", box, "ready")    // sandbox.resumed
	// sandbox.ended
	exec(`UPDATE pg_temp.sandbox_sessions SET state = 'expired', outcome_code = 'ttl_elapsed' WHERE id = $1`, box)
	setState("sandbox_sessions", box, "closed") // already ended: nothing
	// A session without labels publishes no labels key.
	session(bare, `{}`)
	setState("sandbox_sessions", bare, "ready")

	// ADR-20261224200000 §2: a new end to warn about publishes once; the same
	// end again, or clearing it, publishes nothing.
	exec(`CREATE TRIGGER expiring AFTER UPDATE OF expiring_at ON pg_temp.sandbox_sessions FOR EACH ROW
		WHEN (NEW.expiring_at IS NOT NULL AND NEW.expiring_at IS DISTINCT FROM OLD.expiring_at) EXECUTE FUNCTION publish_sandbox_expiring_event()`)
	warn := func(at any) {
		exec(`UPDATE pg_temp.sandbox_sessions SET name = 'reviewer', expiring_at = $2, expiring_reason = 'lifetime' WHERE id = $1`, box, at)
	}
	ends := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	warn(ends) // sandbox.expiring
	warn(ends) // nothing
	warn(nil)  // nothing

	exec(`INSERT INTO pg_temp.sandbox_jobs (id, account_id, sandbox_id, state, progress) VALUES ($1, $2, $3, 'running',
		'{"exit_code": 3, "failure": {"phase": "run", "code": "exit_nonzero", "message": "secret failure"}, "logs": {"tail": "secret log"}}')`, job, acct.ID, box)
	setState("sandbox_jobs", job, "failed")    // sandbox.job.finished
	setState("sandbox_jobs", job, "cancelled") // already terminal: nothing

	exec(`INSERT INTO pg_temp.sandbox_actions (id, session_id, account_id, kind, state, exit_code) VALUES ($1, $2, $3, 'exec', 'pending', 0)`, action, box, acct.ID)
	setState("sandbox_actions", action, "running") // nothing
	setState("sandbox_actions", action, "done")    // sandbox.action.finished
	// An action ended while still pending (its session ended) never ran.
	abandoned := uuid.New()
	exec(`INSERT INTO pg_temp.sandbox_actions (id, session_id, account_id, kind, state) VALUES ($1, $2, $3, 'click', 'pending')`, abandoned, box, acct.ID)
	setState("sandbox_actions", abandoned, "done") // nothing

	exec(`INSERT INTO pg_temp.sandbox_browser_recordings (id, account_id, sandbox_id, state) VALUES ($1, $2, $3, 'recording')`, recording, acct.ID, box)
	setState("sandbox_browser_recordings", recording, "finished") // sandbox.recording.finished

	run := uuid.New()
	exec(`INSERT INTO pg_temp.sandbox_desktop_runs (id, session_id, account_id, state, goal, steps) VALUES ($1, $2, $3, 'queued', 'secret goal', 4)`,
		run, box, acct.ID)
	setState("sandbox_desktop_runs", run, "thinking")           // nothing
	setState("sandbox_desktop_runs", run, "waiting_for_person") // nothing
	exec(`UPDATE pg_temp.sandbox_desktop_runs SET state = 'failed', error_code = 'sandbox_desktop_run_step_limit',
		error_detail = 'secret detail', answer = 'secret answer' WHERE id = $1`, run) // sandbox.run.finished
	setState("sandbox_desktop_runs", run, "cancelled") // already ended: nothing
	// The other ends publish too, without an error code.
	runEnds := map[string]string{run.String(): "failed"}
	for _, end := range []string{"succeeded", "cancelled"} {
		id := uuid.New()
		runEnds[id.String()] = end
		exec(`INSERT INTO pg_temp.sandbox_desktop_runs (id, session_id, account_id, state, goal, steps) VALUES ($1, $2, $3, 'thinking', 'secret goal', 4)`,
			id, box, acct.ID)
		if end == "succeeded" { // ADR-20261215080439 amendment 12
			exec(`UPDATE pg_temp.sandbox_desktop_runs SET goal_reached = false, goal_problem = 'secret reason' WHERE id = $1`, id)
		}
		setState("sandbox_desktop_runs", id, end)
	}

	works := state.Store(s).(state.PublishedEventWorkStore)
	var types []string
	ids := map[string]string{} // event id to type
	for {
		work, err := works.ClaimDuePublishedEvent(ctx, time.Now().Add(24*time.Hour))
		if errors.Is(err, state.ErrNotFound) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		var envelope events.Envelope
		if err = json.Unmarshal(work.Payload, &envelope); err != nil {
			t.Fatal(err)
		}
		if err = envelope.Validate(); err != nil {
			t.Fatalf("invalid envelope %s: %v", work.Payload, err)
		}
		if envelope.Source != api.SandboxEventSource || strings.Contains(string(work.Payload), "secret") {
			t.Fatalf("unexpected sandbox event: %s", work.Payload)
		}
		if err = works.FinishPublishedEvent(ctx, work.ID, work.ClaimToken, nil); err != nil {
			t.Fatal(err)
		}
		var data map[string]any
		if err = json.Unmarshal(envelope.Data, &data); err != nil {
			t.Fatal(err)
		}
		_, labelled := data["labels"]
		if labelled != (data["sandbox_id"] == box.String()) {
			t.Fatalf("labels must follow the session's own labels: %s", work.Payload)
		}
		switch envelope.Type {
		case api.SandboxEventJobFinished:
			if data["exit_code"] != float64(3) || data["failure_code"] != "exit_nonzero" || data["failure_phase"] != "run" || data["state"] != "failed" {
				t.Fatalf("job event facts: %s", work.Payload)
			}
			if _, ok := data["signal"]; ok {
				t.Fatalf("job event carries a signal it never had: %s", work.Payload)
			}
		case api.SandboxEventExpiring:
			at, parseErr := time.Parse(time.RFC3339, fmt.Sprint(data["expires_at"]))
			if data["name"] != "reviewer" || data["reason"] != "lifetime" || parseErr != nil || !at.Equal(ends) {
				t.Fatalf("expiring event facts: %s", work.Payload)
			}
		case api.SandboxEventRunFinished:
			id, _ := data["run_id"].(string)
			end, ok := runEnds[id]
			if !ok || data["state"] != end || data["steps"] != float64(4) || data["result_url"] != "/v1/sandboxes/"+box.String()+"/runs/"+id {
				t.Fatalf("run event facts: %s", work.Payload)
			}
			delete(runEnds, id) // Each run publishes once.
			if code, has := data["error_code"]; has != (end == "failed") || (has && code != "sandbox_desktop_run_step_limit") {
				t.Fatalf("run event error code: %s", work.Payload)
			}
			if reached, has := data["goal_reached"]; has != (end == "succeeded") || has && reached != false {
				t.Fatalf("run event goal: %s", work.Payload)
			}
		case api.SandboxEventEnded:
			if data["state"] != "expired" || data["outcome_code"] != "ttl_elapsed" {
				t.Fatalf("ended event facts: %s", work.Payload)
			}
		}
		types = append(types, envelope.Type)
		ids[envelope.ID] = envelope.Type
	}
	sort.Strings(types)
	want := []string{
		"sandbox.action.finished", "sandbox.ended", "sandbox.expiring", "sandbox.job.finished", "sandbox.paused",
		"sandbox.ready", "sandbox.ready", "sandbox.recording.finished", "sandbox.resumed",
		"sandbox.run.finished", "sandbox.run.finished", "sandbox.run.finished",
	}
	if strings.Join(types, ",") != strings.Join(want, ",") {
		t.Fatalf("sandbox events =\n%s\nwant\n%s", strings.Join(types, ","), strings.Join(want, ","))
	}

	rows, err := conn.Query(ctx, `SELECT event, source_event_id::text, payload::text FROM app_webhook_deliveries WHERE webhook_id = $1 ORDER BY event`, hook.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var delivered []string
	for rows.Next() {
		var event, source, payload string
		if err = rows.Scan(&event, &source, &payload); err != nil {
			t.Fatal(err)
		}
		// The payload's event_id is the bus event's id, so a receiver on both
		// paths can match them (ADR-20261210083328 amendment 1).
		var body struct {
			EventID   string `json:"event_id"`
			SandboxID string `json:"sandbox_id"`
		}
		if err = json.Unmarshal([]byte(payload), &body); err != nil {
			t.Fatalf("delivery %s payload %s: %v", event, payload, err)
		}
		if ids[source] != event || body.EventID != source || body.SandboxID == "" || strings.Contains(payload, "secret") {
			t.Fatalf("delivery %s: source_event_id %s, payload event_id %s, bus type %q, payload %s", event, source, body.EventID, ids[source], payload)
		}
		delivered = append(delivered, event)
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(delivered, ",") != "sandbox.ended,sandbox.job.finished,sandbox.run.finished,sandbox.run.finished,sandbox.run.finished" {
		t.Fatalf("deliveries = %v, want one for each event of the receiver's three types", delivered)
	}

	for name, want := range map[string]string{
		"logs":    "sandbox.ready,sandbox.paused,sandbox.resumed,sandbox.ended,sandbox.ready,sandbox.expiring,sandbox.job.finished,sandbox.recording.finished,sandbox.run.finished,sandbox.run.finished,sandbox.run.finished",
		"metrics": "start,start",
		"off":     "",
	} {
		var queued string
		if err := conn.QueryRow(ctx, `SELECT coalesce(string_agg(CASE WHEN o.kind = 'event' THEN o.payload->>'type' ELSE o.kind END, ',' ORDER BY o.id), '')
			FROM sandbox_telemetry_outbox o JOIN sandbox_telemetry_destinations d ON d.id = o.destination_id
			WHERE d.account_id = $1 AND d.name = $2 AND (o.kind = 'start' OR o.payload->>'event_id' IS NOT NULL)`, acct.ID, name).Scan(&queued); err != nil {
			t.Fatal(err)
		}
		if queued != want {
			t.Errorf("destination %s was queued %q, want %q", name, queued, want)
		}
	}
}
