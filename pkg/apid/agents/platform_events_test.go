package agents_test

// ADR-20261214074800. Publish through the real bus and claim the receipts
// through apid. Only the last inbox append is replaced by the protocol fake.
import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (f *eventFixture) platformSub(t *testing.T, call, source, event, app string) agentstore.EventSubscription {
	t.Helper()
	args := map[string]string{"source": source, "event": event, "app": app}
	text := f.call(t, "worker", "subscribe_event", call, args)
	var sub agentstore.EventSubscription
	if json.Unmarshal([]byte(text), &sub) != nil || sub.ID == "" || sub.Source != source || sub.Event != event || sub.WebhookID != "" || sub.App == "" {
		t.Fatalf("platform subscription: %s", text)
	}
	return sub
}

func (f *eventFixture) sql(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.pool.Exec(context.Background(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func (f *eventFixture) pass(t *testing.T, want int) {
	t.Helper()
	if now := time.Now().UTC(); f.now.Before(now) {
		f.now = now
	}
	f.now = f.now.Add(time.Second)
	if n, err := f.h.DeliverPlatformEvents(context.Background()); err != nil || n != want {
		t.Fatalf("got %d deliveries, want %d: %v", n, want, err)
	}
}

func TestAgentPlatformDeployment(t *testing.T) {
	f := newEventFixture(t, "")
	sub := f.platformSub(t, "listen", "gregale.deployments", "deployment.failed", "my-api")
	if sub.App != "my-api" || !strings.Contains(string(f.inbox.messages[0].Data), `"subscription":true`) {
		t.Fatal("missing production subscription")
	}
	if again := f.platformSub(t, "listen", sub.Source, sub.Event, sub.App); again.ID != sub.ID || len(f.inbox.messages) != 1 {
		t.Fatal("retry registered twice")
	}
	// Use a temporary copy so this test needs no builder or running app.
	// Both deployment publication and event capture use the real triggers.
	conn, err := f.pool.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	exec := func(s string) {
		t.Helper()
		if _, err := conn.Exec(context.Background(), s); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TEMP TABLE deployments AS SELECT * FROM deployments WITH NO DATA;
 CREATE TRIGGER t AFTER UPDATE OF status, rollout_state ON pg_temp.deployments
 FOR EACH ROW EXECUTE FUNCTION publish_deployment_platform_events();
 INSERT INTO pg_temp.deployments(id,app_id,scope,status) VALUES
 ('33333333-3333-4333-8333-333333333333','55555555-5555-4555-8555-555555555555','default','building');`)
	exec(`BEGIN; UPDATE pg_temp.deployments SET status='failed'; ROLLBACK;`)
	f.pass(t, 0)
	exec(`UPDATE pg_temp.deployments SET status='failed', error_code='build_failed';`)
	f.now = time.Now().UTC().Add(time.Second)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := f.h.DeliverPlatformEvents(context.Background()); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if len(f.inbox.messages) != 2 {
		t.Fatalf("expected one wake, got %d messages", len(f.inbox.messages))
	}
	var msg struct {
		Type, Text string
		Thread     string `json:"group_id"`
		Call       string `json:"tool_call_id"`
	}
	if err := json.Unmarshal(f.inbox.messages[1].Data, &msg); err != nil || msg.Type != "subscription_event" || msg.Thread != "worker" || msg.Call != "listen" ||
		!strings.Contains(msg.Text, "build_failed") || !strings.Contains(msg.Text, sub.Source) || !strings.Contains(msg.Text, sub.Event) {
		t.Fatalf("unexpected wake: %+v", msg)
	}
	args := map[string]string{"subscription_id": sub.ID}
	if text := f.call(t, "worker", "get_events", "history", args); !strings.Contains(text, "deployment.failed") || !strings.Contains(text, `"delivered":true`) {
		t.Fatalf("history: %s", text)
	}
	if text := f.call(t, "other", "get_events", "history", args); !strings.Contains(text, "No such") {
		t.Fatal("cross-thread history")
	}
	if text := f.call(t, "other", "cancel_subscription", "stop", args); !strings.Contains(text, "No such") {
		t.Fatal("cross-thread cancellation")
	}
	f.pass(t, 0)
}

func (f *eventFixture) publishIssue(t *testing.T, app string) {
	t.Helper()
	f.sql(t, `SELECT publish_platform_event($1::uuid, 'gregale.issues', 'issue.resolved',
 jsonb_build_object('app_id',$2::text,'issue_id',gen_random_uuid(),'environment','production',
 'linked_customers', jsonb_build_array('private-customer'),'title','private-title'),NULL,'app:' || $2::text)`, callbackAccount, app)
}

type unconfirmedPlatform struct{ *agentstore.Store }

func (unconfirmedPlatform) MarkPlatformDelivered(context.Context, string, string, time.Time) error {
	return errors.New("lost delivery confirmation")
}

func TestAgentPlatformLeaseRetryAndCancellation(t *testing.T) {
	f := newEventFixture(t, "")
	f.publishIssue(t, eventApp)
	sub := f.platformSub(t, "issues", "gregale.issues", "issue.resolved", "")
	f.publishIssue(t, otherEventApp)
	f.pass(t, 0)
	f.publishIssue(t, eventApp)
	f.h.EventSubscriptions = unconfirmedPlatform{f.store}
	f.now = time.Now().UTC().Add(time.Second)
	if _, err := f.h.DeliverPlatformEvents(context.Background()); err == nil {
		t.Fatal("expected lost confirmation")
	}
	f.h.EventSubscriptions = f.store
	f.pass(t, 0)
	f.now = f.now.Add(time.Minute)
	f.pass(t, 1)
	if len(f.inbox.messages) != 2 || strings.Contains(string(f.inbox.messages[1].Data), "private-") {
		t.Fatal("duplicated or unfiltered receipt")
	}
	if text := f.call(t, "worker", "list_subscriptions", "list", map[string]string{}); !strings.Contains(text, sub.ID) || !strings.Contains(text, "my-api") || strings.Contains(text, "webhook_id") {
		t.Fatalf("list: %s", text)
	}
	f.publishIssue(t, eventApp)
	args := map[string]string{"subscription_id": sub.ID}
	if text := f.call(t, "worker", "cancel_subscription", "cancel", args); !strings.Contains(text, sub.ID) {
		t.Fatal(text)
	}
	f.publishIssue(t, eventApp)
	f.pass(t, 0)
	if text := f.call(t, "worker", "list_subscriptions", "after", map[string]string{}); strings.Contains(text, sub.ID) {
		t.Fatal("cancelled subscription listed")
	}
}

func TestAgentPlatformScopesAndExpiry(t *testing.T) {
	f := newEventFixture(t, "")
	for i, args := range []map[string]string{
		{"source": "gregale.deployments", "event": "deployment.failed", "app": "other-app"},
		{"source": "gregale.builds", "event": "deployment.failed"},
		{"source": "gregale.apps", "event": "app.parked"},
		{"source": "gregale.deployments", "event": "deployment.*"},
		{"source": "gregale.deployments", "event": "deployment.live", "webhook_id": watchID},
		{"source": "gregale.alerts", "event": "alert.opened", "watch_id": watchID},
		{"source": "gregale.email", "event": "email.delivered"},
		{"source": "gregale.product", "event": "product.customer.created"},
		{"source": "gregale.issues", "event": "issue.created", "until": f.now.Add(31 * 24 * time.Hour).Format(time.RFC3339)},
	} {
		if text := f.call(t, "worker", "subscribe_event", string(rune('a'+i)), args); strings.Contains(text, "subscription_id") {
			t.Fatalf("accepted %+v", args)
		}
	}
	f.caller = keyCaller(callbackAccount)
	f.caller.ResolveEventApp = func(_ context.Context, slug string) (string, *api.Problem) {
		if slug != "other-app" {
			t.Fatal(slug)
		}
		return otherEventApp, nil
	}
	sub := f.platformSub(t, "cross", "gregale.issues", "issue.resolved", "other-app")
	f.publishIssue(t, eventApp)
	f.pass(t, 0)
	f.publishIssue(t, otherEventApp)
	f.pass(t, 1)
	f.publishIssue(t, otherEventApp)
	f.now = sub.ExpiresAt
	f.pass(t, 0)
	f.now = f.now.Add(25 * time.Hour)
	if err := f.store.SweepAgentEvents(context.Background(), f.now); err != nil {
		t.Fatal(err)
	}
	if text := f.call(t, "worker", "get_events", "expired", map[string]string{"subscription_id": sub.ID}); !strings.Contains(text, "No such") {
		t.Fatal(text)
	}
}

func TestAgentPlatformProductionScopeAndMixedList(t *testing.T) {
	f := newEventFixture(t, "external")
	f.now = time.Now().UTC()
	hook := f.subscribe(t, "build.failed", "")
	sub := f.platformSub(t, "platform", "gregale.builds", "build.failed", "my-api")
	list := f.call(t, "worker", "list_subscriptions", "both", map[string]string{})
	if !strings.Contains(list, hook) || !strings.Contains(list, sub.ID) {
		t.Fatalf("missing webhook or native subscription: %s", list)
	}
	// Same type and app, but a real project environment ID. The build
	// payload itself has no environment field.
	f.sql(t, `INSERT INTO orgs(slug,name,personal_org,personal_owner_account_id) VALUES ('test-owner','Owner',true,'11111111-1111-1111-1111-111111111111');
INSERT INTO projects(id,account_id,org_id,slug)
SELECT 'aaaaaaaa-2222-4333-8444-555555555555',account_id,org_id,'test-proj' FROM apps WHERE slug='my-api';
INSERT INTO project_environments(id,account_id,project_id,slug)
 VALUES('aaaaaaaa-1111-4333-8444-555555555555','11111111-1111-1111-1111-111111111111','aaaaaaaa-2222-4333-8444-555555555555','stage');
SELECT publish_platform_event(account_id,'gregale.builds','build.failed',jsonb_build_object('app_id',id),'aaaaaaaa-1111-4333-8444-555555555555','app:'||id::text) FROM apps WHERE slug='my-api';`)
	f.pass(t, 0)
	f.sql(t, `SELECT publish_platform_event(account_id, 'gregale.builds', 'build.failed',
 jsonb_build_object('app_id', id, 'build_id', gen_random_uuid()), NULL, 'app:' || id::text)
 FROM apps WHERE slug='my-api'`)
	f.pass(t, 1)
	if text := f.call(t, "worker", "get_events", "webhook", map[string]string{"subscription_id": hook}); !strings.Contains(text, `"events":[]`) {
		t.Fatalf("platform event reached webhook history: %s", text)
	}
}

func TestAgentPlatformStorageIdentityAndRevocation(t *testing.T) {
	f := newEventFixture(t, "")
	f.h.Revocations = f.store
	f.platformSub(t, "objects", "gregale.storage", "object.created", "my-api")
	appendObject := func(actor, id, extra string) {
		t.Helper()
		f.sql(t, `INSERT INTO events(actor,kind,subject,data)
 VALUES ($1,'event.published',$2::uuid,jsonb_build_object('source','gregale.storage','id',$3::text,'type','object.created',
 'accountid',$2::uuid,'producer','app:'||$4::text,'time',now(),'data',jsonb_build_object('app_id',$4::text,'key','file.pdf')) || $5::jsonb)`,
			actor, callbackAccount, id, eventApp, extra)
	}
	appendObject("platform", "wrong-actor", "{}")
	appendObject("objectstorage", "wrong-producer", `{"producer":"personal"}`)
	appendObject("objectstorage", "staging", `{"data":{"app_id":"55555555-5555-4555-8555-555555555555","environment":"test"}}`)
	f.pass(t, 0)
	appendObject("objectstorage", "upload.1", "{}")
	appendObject("objectstorage", "upload.1", "{}")
	f.pass(t, 1)
	if !strings.Contains(string(f.inbox.messages[1].Data), "file.pdf") {
		t.Fatal("lost object key")
	}
	appendObject("objectstorage", "upload.2", "{}")
	if _, err := f.store.RevokeCallbacks(context.Background(), callbackAccount, eventEndpoint, "worker"); err != nil {
		t.Fatal(err)
	}
	f.pass(t, 0)
}
