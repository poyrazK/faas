package journeys

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestSandboxEvents follows one sandbox's lifecycle events to a customer
// (ADR-20261210083328): a function subscribed to gregale.sandboxes and an
// account webhook receiver that points at the same function. A labelled
// session becomes ready and is closed; sandbox.ready and sandbox.ended must
// reach the function from the event bus, sandbox.ended must also arrive as
// a signed webhook, and both must carry the session's label. It skips where
// events, account webhooks or sandbox sessions are not offered.
func TestSandboxEvents(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	requireCapabilities(t, tg, "events", "event-subscriptions")
	slug := tg.app(t, "sbxevents")
	j := &sandboxJourney{tg: tg, label: tg.slug("sbxev"), top: t}
	s := newStory(t)

	if !s.step("deploy_subscriber", func(t *testing.T) {
		tg.deployWith(t, slug, false, "--path", fixtureSource(t, "sandbox-event-worker"))
	}) {
		return
	}
	// The receiver and its key must outlive this step's subtest: later steps
	// create the session it reports on. hooks stays false when the account
	// cannot create account webhooks, and the webhook check then skips.
	top, hooks := t, false
	if !s.step("account_receiver", func(t *testing.T) {
		sandboxEventWebhook(t, top, tg, slug, "sbxev-hooks")
		hooks = true
	}) {
		return
	}
	if !s.step("create_session", j.create) {
		return
	}
	if !s.step("session_ready", func(t *testing.T) { j.token = j.waitReady(t, j.id) }) {
		return
	}
	s.step("close_session", j.close)

	for _, want := range []string{"via=bus type=sandbox.ready", "via=bus type=sandbox.ended", "via=webhook type=sandbox.ended"} {
		s.check(strings.NewReplacer("via=", "", " type=", "_", ".", "_").Replace(want), func(t *testing.T) {
			if strings.HasPrefix(want, "via=webhook") && !hooks {
				t.Skip("no account receiver: this account cannot create account webhooks")
			}
			waitSandboxEventLog(t, tg, slug, j.id, "e2e-sandbox-event "+want+" sandbox="+j.id+" label="+j.label)
		})
	}
}

// sandboxEventWebhook points an account webhook for sandbox.ended, in
// CloudEvents format, at the sandbox-event-worker app slug. It is deleted
// when top ends. It skips when the account cannot create account webhooks.
func sandboxEventWebhook(t, top *testing.T, tg *target, slug, keyName string) {
	t.Helper()
	key, _ := tg.scopedKeyWithID(t, top, keyName)
	res := tg.apiCall(http.MethodPost, "/v1/account/release-webhooks", map[string]any{
		"target_url":      tg.appURL(slug) + "/",
		"webhook_secret":  "e2e-" + tg.runID + "-sandbox-events",
		"event_filter":    []string{"sandbox.ended"},
		"delivery_format": "cloudevents",
	}, key)
	if res.status == http.StatusPaymentRequired || res.status == http.StatusForbidden {
		t.Skipf("this account cannot create account webhooks: %s", tg.redact(res.String()))
	}
	var hook struct {
		ID string `json:"id"`
	}
	if res.err != nil || res.status/100 != 2 || json.Unmarshal(res.body, &hook) != nil || hook.ID == "" {
		t.Fatalf("create account receiver: %s", tg.redact(res.String()))
	}
	top.Cleanup(func() { tg.apiCall(http.MethodDelete, "/v1/account/release-webhooks/"+hook.ID, nil, key) })
}

// waitSandboxEventLog waits up to 5 minutes for the sandbox-event-worker
// app slug to log line about sandboxID.
func waitSandboxEventLog(t *testing.T, tg *target, slug, sandboxID, line string) {
	t.Helper()
	eventually(t, line, 5*time.Minute, 5*time.Second, func() (bool, string) {
		res := tg.run(t, time.Minute, "logs", slug, "--grep", sandboxID, "--since", "30m")
		if res.exit != 0 {
			return false, res.problem()
		}
		return strings.Contains(string(res.stdout), line), "not yet in `gregale logs`: " + tail(string(res.stdout), 400)
	})
}
