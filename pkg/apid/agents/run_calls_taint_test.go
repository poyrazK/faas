package agents_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261027090016 amendment 5 — apid refuses a tainted run's acting call
// that carries no approval, so a caller holding the lease cannot skip the
// gateway's hold. A call that only reads passes the check.
func TestRunCallChecksTaint(t *testing.T) {
	for _, tc := range []struct {
		name, action, taintMode string
		tainted, refused        bool
	}{
		{"untainted exec", "exec", "", false, false},
		{"tainted exec", "exec", "", true, true},
		{"tainted read", "read_file", "", true, false},
		{"tainted exec, deny", "exec", api.AgentCapabilityDeny, true, true},
		{"tainted close, deny", "close", api.AgentCapabilityDeny, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunCallFixture()
			f.runs.tainted = tc.tainted
			f.runs.policy = &api.AgentCapabilityPolicy{TaintMode: tc.taintMode,
				Tools: []api.AgentCapabilityTool{{Name: "gregale_sandbox", Mode: api.AgentCapabilityAllow}}}
			w := f.post(runCallBody(func(req *api.AgentRunToolCallRequest) {
				req.Tool, req.Arguments = "gregale_sandbox", json.RawMessage(`{"action":"`+tc.action+`"}`)
			}))
			// The fixture runs no sandbox, so a call past the check fails later.
			if got := w.Code == http.StatusForbidden && strings.Contains(w.Body.String(), "outside content"); got != tc.refused {
				t.Fatalf("%d %s, want refused=%v", w.Code, w.Body, tc.refused)
			}
		})
	}
}
