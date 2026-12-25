// adr: 20261224190100
package agentharness_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentharness"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestDeliveriesNote(t *testing.T) {
	if got := agentharness.DeliveriesNote([]agentharness.Delivery{{Type: api.AgentDeliveryBucket}, {Type: api.AgentDeliveryEmail}, {Type: api.AgentDeliveryGitHubComment}}); got != "" {
		t.Fatalf("a note for deliveries without a shape: %q", got)
	}
	got := agentharness.DeliveriesNote([]agentharness.Delivery{{Type: api.AgentDeliveryGitHubReview}, {Type: api.AgentDeliveryGitHubCheck, Field: "gate"},
		{Type: api.AgentDeliveryGitHubPullRequest}})
	for _, want := range []string{`- "review": an object`, `- "gate": an object`, `- "pull_request": an object`, "/work/output/result.json"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
}
