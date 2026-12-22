package agents

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/agenttools"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// agenttools names an object import by a constant of its own, as it cannot
// import the store: the two must stay equal, or an object import's result
// is labelled an artifact import.
func TestObjectImportAccessMatchesTheStore(t *testing.T) {
	if agenttools.ObjectImportAccess != agentstore.ObjectImportAccess {
		t.Fatalf("agenttools.ObjectImportAccess = %q, the store's is %q", agenttools.ObjectImportAccess, agentstore.ObjectImportAccess)
	}
}
