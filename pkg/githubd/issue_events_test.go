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

func gitHubIssueDelivery(action, association, extra string) []byte {
	return []byte(fmt.Sprintf(`{"action":%q,%s"installation":{"id":7},"sender":{"login":"grace"},
		"repository":{"id":42,"full_name":"octo/api","default_branch":"main","private":false},
		"issue":{"number":9,"title":"Broken","body":%q,"state":"open","html_url":"https://github.com/octo/api/issues/9",
		"user":{"login":"ada"},"author_association":%q,"labels":[{"name":"bug"},{"name":"agent"}]}}`,
		action, extra, strings.Repeat("é", api.GitHubEventRequestMaxBytes), association))
}

// Only someone with a role in the repository counts as a member, and an added
// label is told apart from the ones the issue already had.
func TestIssueAutomationEvent(t *testing.T) {
	for _, tc := range []struct {
		action, association, extra string
		member                     bool
		labels                     []string
	}{
		{"opened", "MEMBER", "", true, []string{"bug", "agent"}},
		{"opened", "NONE", "", false, []string{"bug", "agent"}},
		{"opened", "CONTRIBUTOR", "", false, []string{"bug", "agent"}},
		{"reopened", "NONE", "", false, []string{"bug", "agent"}},
		{"labeled", "NONE", `"label":{"name":"agent"},`, true, []string{"agent"}},
	} {
		event, ok, err := IssueAutomationEvent(gitHubIssueDelivery(tc.action, tc.association, tc.extra))
		if err != nil || !ok || event.Validate() != nil {
			t.Fatalf("%s: %v %v %v", tc.action, ok, err, event.Validate())
		}
		if event.ByMember != tc.member || !slices.Equal(event.NewLabels, tc.labels) || event.Type() != "issues."+tc.action || event.Issue.Number != 9 ||
			len(event.Issue.Body) > api.GitHubEventRequestMaxBytes || event.Repository.DefaultBranch != "main" {
			t.Errorf("%s by %s: member %v labels %v", tc.action, tc.association, event.ByMember, event.NewLabels)
		}
	}
	if _, ok, err := IssueAutomationEvent(gitHubIssueDelivery("assigned", "OWNER", "")); ok || err != nil {
		t.Errorf("assigned: %v %v", ok, err)
	}
}

func TestIssuesAndPushesAreForwarded(t *testing.T) {
	push := `{"ref":"refs/heads/main","after":"` + strings.Repeat("a", 40) + `","installation":{"id":7},"repository":{"id":42,"full_name":"octo/api","default_branch":"main"},"commits":[]}`
	for _, tc := range []struct {
		name, event, body, forwarded string
		err                          error
	}{
		{"issue", "issues", string(gitHubIssueDelivery("opened", "OWNER", "")), "issues.opened", nil},
		{"other action", "issues", string(gitHubIssueDelivery("closed", "OWNER", "")), "", nil},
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
