// adr: 20261231160000
package githubd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func gitHubIssueDelivery(action, association, sender, extra string) []byte {
	kind := "User"
	if strings.HasSuffix(sender, "[bot]") {
		kind = "Bot"
	}
	return []byte(fmt.Sprintf(`{"action":%q,%s"installation":{"id":7},"sender":{"login":%q,"type":%q},
		"repository":{"id":42,"full_name":"octo/api","default_branch":"main","private":false},
		"issue":{"number":9,"title":"Broken","body":%q,"state":"open","html_url":"https://github.com/octo/api/issues/9",
		"user":{"login":"ada"},"author_association":%q,"labels":[{"name":"bug"},{"name":"agent"}]}}`,
		action, extra, sender, kind, strings.Repeat("é", api.GitHubEventRequestMaxBytes), association))
}

// Only someone with a role in the repository counts as a member, and an added
// label is told apart from the ones the issue already had. A label that a
// template or an app added does not vouch for an outsider.
func TestIssueAutomationEvent(t *testing.T) {
	for _, tc := range []struct {
		action, association, sender, extra string
		member                             bool
		labels                             []string
	}{
		{"opened", "MEMBER", "ada", "", true, []string{"bug", "agent"}},
		{"opened", "NONE", "ada", "", false, []string{"bug", "agent"}},
		{"opened", "CONTRIBUTOR", "ada", "", false, []string{"bug", "agent"}},
		{"reopened", "NONE", "ada", "", false, []string{"bug", "agent"}},
		{"labeled", "NONE", "grace", `"label":{"name":"agent"},`, true, []string{"agent"}},
		{"labeled", "NONE", "Ada", `"label":{"name":"agent"},`, false, []string{"agent"}},
		{"labeled", "NONE", "triage[bot]", `"label":{"name":"agent"},`, false, []string{"agent"}},
		{"labeled", "OWNER", "ada", `"label":{"name":"agent"},`, true, []string{"agent"}},
	} {
		event, ok, err := IssueAutomationEvent(gitHubIssueDelivery(tc.action, tc.association, tc.sender, tc.extra))
		if err != nil || !ok || event.Validate() != nil {
			t.Fatalf("%s: %v %v %v", tc.action, ok, err, event.Validate())
		}
		if event.ByMember != tc.member || !slices.Equal(event.NewLabels, tc.labels) || event.Type() != "issues."+tc.action || event.Issue.Number != 9 ||
			len(event.Issue.Body) > api.GitHubEventRequestMaxBytes || event.Repository.DefaultBranch != "main" {
			t.Errorf("%s by %s, author %s: member %v labels %v", tc.action, tc.sender, tc.association, event.ByMember, event.NewLabels)
		}
	}
	if _, ok, err := IssueAutomationEvent(gitHubIssueDelivery("assigned", "OWNER", "ada", "")); ok || err != nil {
		t.Errorf("assigned: %v %v", ok, err)
	}
}

func TestIssuesAndPushesAreForwarded(t *testing.T) {
	push := `{"ref":"refs/heads/main","after":"` + strings.Repeat("a", 40) + `","installation":{"id":7},"repository":{"id":42,"full_name":"octo/api","default_branch":"main"},"commits":[]}`
	for _, tc := range []struct {
		name, event, body, forwarded string
		err                          error
	}{
		{"issue", "issues", string(gitHubIssueDelivery("opened", "OWNER", "ada", "")), "issues.opened", nil},
		{"other action", "issues", string(gitHubIssueDelivery("closed", "OWNER", "ada", "")), "", nil},
		{"push", "push", push, api.GitHubPushAutomationEventType, nil},
		{"tag", "push", strings.Replace(push, "refs/heads/main", "refs/tags/v1", 1), "", nil},
		{"rejected", "push", push, api.GitHubPushAutomationEventType, ErrAutomationEventRejected},
		{"unavailable", "push", push, api.GitHubPushAutomationEventType, errors.New("bridge down")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, publisher := newUnboundService(), &recordingAutomationEvents{err: tc.err}
			svc.AutomationEvents, svc.IssueCallbacks = publisher, &issueCallbackStoreFake{}
			err := svc.HandleWebhookDelivery(context.Background(), WebhookDelivery{DeliveryID: "72d3162e-cc78-11e3-81ab-4c9367dc0958", EventType: tc.event, Payload: []byte(tc.body)})
			if retry := err != nil && strings.Contains(err.Error(), "to automations"); retry != (tc.name == "unavailable") {
				t.Fatalf("HandleWebhookDelivery() = %v", err)
			}
			if tc.forwarded == "" {
				if len(publisher.events) != 0 {
					t.Fatalf("forwarded %+v", publisher.events)
				}
				return
			}
			if len(publisher.events) != 1 || publisher.events[0].Type != tc.forwarded || publisher.events[0].InstallationID != 7 || !json.Valid(publisher.events[0].Data) {
				t.Fatalf("forwarded %+v", publisher.events)
			}
		})
	}
}
