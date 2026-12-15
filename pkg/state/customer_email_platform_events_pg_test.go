//go:build !no_pg

package state_test

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261209094951 — customer email recipient events publish
// gregale.email on the platform event bus with IDs, the sending domain and
// machine codes only; platform mail and out-of-order reports publish nothing.
func TestPg_CustomerEmailPlatformEvents(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	acct, err := s.CreateAccount(ctx, "customer-email-events@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "customer-email-events", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 1, IdleTimeoutS: 60})
	if err != nil {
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
	// The migrated schema is the test's own, not necessarily public.
	var schema string
	var attached bool
	if err = conn.QueryRow(ctx, `SELECT current_schema(), EXISTS(SELECT 1 FROM pg_trigger WHERE tgname = 'internal_mail_events_platform_events'
		AND tgrelid = 'internal_mail_events'::regclass)`).Scan(&schema, &attached); err != nil || !attached {
		t.Fatalf("trigger on internal_mail_events = %v, %v", attached, err)
	}
	for _, table := range []string{"internal_mail_domains", "internal_mail_messages", "internal_mail_recipients", "internal_mail_events"} {
		exec(`CREATE TEMP TABLE ` + table + ` AS SELECT * FROM ` + pgx.Identifier{schema, table}.Sanitize() + ` WITH NO DATA`)
	}
	exec(`CREATE TRIGGER t AFTER INSERT ON pg_temp.internal_mail_events FOR EACH ROW WHEN (NEW.namespace LIKE 't-%')
		EXECUTE FUNCTION publish_customer_email_platform_events()`)

	ns := "t-" + strings.ReplaceAll(acct.ID, "-", "")
	domain, message := uuid.New(), uuid.New()
	exec(`INSERT INTO pg_temp.internal_mail_domains (id, namespace, name) VALUES ($1, $2, 'customer.test'), (gen_random_uuid(), 'platform', 'gregale.test')`, domain, ns)
	exec(`INSERT INTO pg_temp.internal_mail_messages (id, namespace, domain_id) VALUES ($1, $2, $3)`, message, ns, domain)
	recipient := func(status string) uuid.UUID {
		id := uuid.New()
		exec(`INSERT INTO pg_temp.internal_mail_recipients (id, namespace, message_id, address, status) VALUES ($1, $2, $3, 'secret@example.net', $4)`, id, ns, message, status)
		return id
	}
	event := func(namespace string, r uuid.UUID, kind, code string) {
		exec(`INSERT INTO pg_temp.internal_mail_events (id, namespace, recipient_id, kind, code) VALUES (gen_random_uuid()::text, $1, $2, $3, $4)`, namespace, r, kind, code)
	}

	// maild inserts a report's event row before it changes the recipient's
	// status, so the trigger sees the status before the report; settle moves
	// the recipient on afterwards.
	settle := func(r uuid.UUID, status string) {
		exec(`UPDATE pg_temp.internal_mail_recipients SET status = $2 WHERE id = $1`, r, status)
	}
	// Nothing subscribed: an event is not kept.
	delivered := recipient("submitted")
	event(ns, delivered, "accepted", "smtp_250")
	if got := takeEmailEvents(t, s); len(got) != 0 {
		t.Fatalf("unreceived email events kept: %v", got)
	}
	subs := state.Store(s).(state.EventSubscriptionStore)
	if _, _, err = subs.UpsertEventSubscription(ctx, acct.ID, app.ID, api.EmailEventSource, "email.*", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	delivered = recipient("submitted")
	event(ns, delivered, "accepted", "smtp_250")
	settle(delivered, "accepted")
	event(ns, delivered, "accepted", "smtp_250") // a repeat acceptance under a new event ID
	bounced := recipient("accepted")
	event(ns, bounced, "bounced", "dsn_5.1.1")
	settle(bounced, "bounced")
	event(ns, bounced, "accepted", "smtp_250") // late acceptance after a bounce
	complained := recipient("accepted")
	event(ns, complained, "complained", "feedback_loop")
	settle(complained, "complained")
	event(ns, complained, "complained", "feedback_loop") // a repeat complaint
	event(ns, complained, "bounced", "dsn_5.1.1")        // late bounce after a complaint
	deferred := recipient("deferred")
	event(ns, deferred, "deferred", "smtp_450")
	event(ns, deferred, "deferred", "private diagnostic from secret.example.net") // free text is dropped
	event(ns, recipient("expired"), "expired", "message_expired")
	event(ns, recipient("suppressed"), "suppressed", "recipient_suppressed")
	// Not customer-facing kinds, and platform mail, publish nothing.
	event(ns, deferred, "retry", "confirmed_not_accepted")
	event(ns, recipient("submitted"), "submitted", "relay_accepted")
	event("platform", delivered, "accepted", "smtp_250")

	got := takeEmailEvents(t, s)
	var types []string
	for _, e := range got {
		types = append(types, e.Type)
		if e.Source != api.EmailEventSource || e.AccountID != acct.ID || e.Producer != "" {
			t.Fatalf("email event envelope = %+v", e)
		}
		var data map[string]string
		if err = json.Unmarshal(e.Data, &data); err != nil {
			t.Fatal(err)
		}
		if data["message_id"] != message.String() || data["domain"] != "customer.test" || data["recipient_id"] == "" {
			t.Fatalf("email event data = %s", e.Data)
		}
		if e.Type == api.EmailEventBounced && (data["recipient_id"] != bounced.String() || data["code"] != "dsn_5.1.1") {
			t.Fatalf("bounce data = %s", e.Data)
		}
	}
	sort.Strings(types)
	want := []string{api.EmailEventBounced, api.EmailEventComplained, api.EmailEventDeferred, api.EmailEventDeferred,
		api.EmailEventDelivered, api.EmailEventExpired, api.EmailEventSuppressed}
	sort.Strings(want)
	if strings.Join(types, ",") != strings.Join(want, ",") {
		t.Fatalf("email events =\n%s\nwant\n%s", strings.Join(types, ","), strings.Join(want, ","))
	}
	codes := 0
	for _, e := range got {
		if e.Type == api.EmailEventDeferred && strings.Contains(string(e.Data), `"code"`) {
			codes++
		}
	}
	if codes != 1 {
		t.Fatalf("deferred events with a code = %d, want 1 (free text dropped)", codes)
	}
}

// takeEmailEvents claims every due published event, failing on one that
// carries an address or free text.
func takeEmailEvents(t *testing.T, s state.Store) []events.Envelope {
	t.Helper()
	works := s.(state.PublishedEventWorkStore)
	var out []events.Envelope
	for {
		work, err := works.ClaimDuePublishedEvent(t.Context(), time.Now().Add(24*time.Hour))
		if errors.Is(err, state.ErrNotFound) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(work.Payload), "secret") {
			t.Fatalf("address or free text in an email event: %s", work.Payload)
		}
		var envelope events.Envelope
		if err = json.Unmarshal(work.Payload, &envelope); err != nil {
			t.Fatal(err)
		}
		if err = envelope.Validate(); err != nil {
			t.Fatalf("invalid envelope %s: %v", work.Payload, err)
		}
		if err = works.FinishPublishedEvent(t.Context(), work.ID, work.ClaimToken, nil); err != nil {
			t.Fatal(err)
		}
		out = append(out, envelope)
	}
}
