package agentapproval

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// An agent's delete of a missing issue is the handler's 404, not an approval
// request (Issues hunt r127): the rule names the issue as its target.
func TestIssueDeleteTargetsTheIssue(t *testing.T) {
	rule, ok := Classify("DELETE /v1/apps/{slug}/issues/{issue_id}")
	if !ok || rule.Category != api.AgentApprovalDelete || rule.Target != TargetIssue {
		t.Fatalf("issue delete = %+v %v", rule, ok)
	}
}
