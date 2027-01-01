// adr: 20261223224611
package githubd

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestServerWebhookCheckRerun(t *testing.T) {
	sha := strings.Repeat("a", 40)
	const where = `"installation":{"id":7},"repository":{"id":42,"full_name":"acme/api"}`
	run := func(action, external string) string {
		return `{"action":"` + action + `",` + where + `,"check_run":{"head_sha":"` + sha + `","external_id":"` + external + `"}}`
	}
	suite := func(action string) string {
		return `{"action":"` + action + `",` + where + `,"check_suite":{"head_sha":"` + sha + `"}}`
	}
	ours := sandboxJobCheckExternalID(sandboxCheckRun, 3)
	data := func(rest string) string {
		return `{"installation_id":7,"repository":{"id":42,"full_name":"acme/api","private":false},"head_sha":"` + sha + `"` + rest + `}`
	}
	one := data(`,"run_id":"` + sandboxCheckRun + `","check_number":3`)
	for _, tc := range []struct {
		name, event, body string
		off               bool
		publish           error
		status            int
		want              string
	}{
		{name: "one Check", event: "check_run", body: run("rerequested", ours), status: 202, want: one},
		{name: "all Checks", event: "check_suite", body: suite("rerequested"), status: 202, want: data("")},
		{name: "completed Check", event: "check_run", body: run("completed", ours), status: 202},
		{name: "push", event: "check_suite", body: suite("requested"), status: 202},
		{name: "another feature's Check", event: "check_run", body: run("rerequested", "faas/acme/api"), status: 202},
		{name: "broken external ID", event: "check_run", body: run("rerequested", sandboxJobCheckPrefix+"x:y"), status: 400},
		{name: "broken run ID", event: "check_run", body: run("rerequested", sandboxJobCheckPrefix+"x:1"), status: 400},
		{name: "switched off", event: "check_run", body: run("rerequested", ours), off: true, status: 202},
		{name: "refused", event: "check_run", body: run("rerequested", ours), publish: ErrAutomationEventRejected, status: 202, want: one},
		{name: "apid away", event: "check_run", body: run("rerequested", ours), publish: errors.New("down"), status: 503, want: one},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, publisher := newUnboundService(), &recordingAutomationEvents{err: tc.publish}
			if !tc.off {
				svc.SandboxJobEvents = publisher
			}
			server := newServerUnderTest(t, svc)
			server.WebhookSecret = []byte("secret")
			inbox := &recordingDeliveryStore{}
			server.Deliveries = inbox
			req := httptest.NewRequest(http.MethodPost, "/webhooks/github", strings.NewReader(tc.body))
			req.Header.Set("X-GitHub-Event", tc.event)
			req.Header.Set("X-GitHub-Delivery", "72D3162E-CC78-11E3-81AB-4C9367DC0958")
			req.Header.Set("X-Hub-Signature-256", SignForTest([]byte(tc.body), server.WebhookSecret))
			out := httptest.NewRecorder()
			server.WebhookLoopbackHandler().ServeHTTP(out, req)
			if out.Code != tc.status || len(inbox.deliveries) != 0 {
				t.Fatalf("status %d %s, %d stored", out.Code, out.Body, len(inbox.deliveries))
			}
			if tc.want == "" {
				if len(publisher.events) != 0 {
					t.Fatalf("published %+v", publisher.events)
				}
				return
			}
			if len(publisher.events) != 1 {
				t.Fatalf("published %d events", len(publisher.events))
			}
			got := publisher.events[0]
			if got.DeliveryID != "72d3162e-cc78-11e3-81ab-4c9367dc0958" || got.InstallationID != 7 || got.Type != api.GitHubCheckRerunEventType || string(got.Data) != tc.want {
				t.Fatalf("published %+v with %s", got, got.Data)
			}
		})
	}
}

func TestHandleWebhookDeliveryForwardsPushes(t *testing.T) {
	sha := strings.Repeat("A", 40)
	push := func(ref, rest string) string {
		return `{"ref":"` + ref + `","after":"` + sha + `","installation":{"id":7},"repository":{"id":42,"full_name":"acme/api"}` + rest + `}`
	}
	want := `{"installation_id":7,"repository":{"id":42,"full_name":"acme/api","private":false},"branch":"release/1.x","head_sha":"` + strings.ToLower(sha) + `"}`
	for _, tc := range []struct {
		name, body string
		publish    error
		want       string
		retry      bool
	}{
		{name: "branch", body: push("refs/heads/release/1.x", ""), want: want},
		{name: "tag", body: push("refs/tags/v1", "")},
		{name: "deleted branch", body: push("refs/heads/main", `,"deleted":true`)},
		{name: "refused", body: push("refs/heads/release/1.x", ""), publish: ErrAutomationEventRejected, want: want},
		{name: "apid away", body: push("refs/heads/release/1.x", ""), publish: errors.New("down"), want: want, retry: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, publisher := newUnboundService(), &recordingAutomationEvents{err: tc.publish}
			svc.SandboxJobEvents = publisher
			err := svc.HandleWebhookDelivery(t.Context(), WebhookDelivery{DeliveryID: "72D3162E-CC78-11E3-81AB-4C9367DC0958", EventType: "push", Payload: []byte(tc.body)})
			if retry := err != nil && strings.Contains(err.Error(), "hand push to sandbox jobs"); retry != tc.retry {
				t.Fatalf("HandleWebhookDelivery() = %v", err)
			}
			if tc.want == "" {
				if len(publisher.events) != 0 {
					t.Fatalf("published %+v", publisher.events)
				}
				return
			}
			if len(publisher.events) != 1 || publisher.events[0].Type != api.GitHubPushEventType || publisher.events[0].InstallationID != 7 || string(publisher.events[0].Data) != tc.want {
				t.Fatalf("published %+v", publisher.events)
			}
		})
	}
}
