// adr: 20270101112736
package agentd_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/agentscripts"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// A run with a script runs it in place of the harness, and its end says
// whether and where the script stopped.
func TestRunFollowsItsScript(t *testing.T) {
	const source = "from gregale_run import *\nfinish({'verdict': 'ok'})\n"
	for name, c := range map[string]struct {
		fake              *fakeSchedd
		code, message, at string
	}{
		"finishes": {fake: &fakeSchedd{}},
		"stops": {fake: &fakeSchedd{fails: "\ngregale-script-stopped: {\"step\": \"pay\", \"reason\": \"no total\"}\n"},
			code: api.AgentOutcomeScriptStopped, message: "the script stopped at step pay: no total", at: "pay"},
		"dies":         {fake: &fakeSchedd{fails: "\nkilled\n"}, code: api.AgentOutcomeScriptStopped, message: "without saying why"},
		"wrong result": {fake: &fakeSchedd{result: json.RawMessage(`{"verdict":"bad"}`)}, code: api.AgentOutcomeResultSchema, message: "verdict"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			_, store := openStore(t)
			v := agentstore.VersionSpec{Harness: agentstore.Harness{Preset: "claude-code", Models: map[string]string{"anthropic": "ANTHROPIC_BASE_URL"}},
				PromptTemplate: "Go", RAMMB: 1024, TimeoutSec: 60, ResultSchema: json.RawMessage(verdictSchema), Integrations: nil,
				CapabilityPolicy: &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilityWebFetch, Mode: "allow"}}}}
			if _, _, err := store.CreateAgent(ctx, account, "fixer", "", v, 10); err != nil {
				t.Fatal(err)
			}
			if _, err := store.PutScript(ctx, account, "fixer", "daily", source, 10); err != nil {
				t.Fatal(err)
			}
			run, _, err := store.AdmitRun(ctx, agentstore.Admission{AccountID: account, Agent: "fixer", Trigger: "api", Script: "daily",
				Limits: agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
			if err != nil {
				t.Fatal(err)
			}
			a := newAgentdWith(t, store, c.fake, func(c *agentd.Config) { c.RunResults = true })
			if claimed, err := a.ClaimOnce(ctx); err != nil || !claimed {
				t.Fatalf("claim %v %v", claimed, err)
			}
			req := c.fake.run
			if !slices.Equal(req.Command, agentscripts.Command()) || req.Repair != nil || req.Env[api.AgentCapabilityMCPURLEnv] == "" {
				t.Errorf("request %+v", req)
			}
			if !slices.ContainsFunc(req.Files, func(f agentrunproto.File) bool { return string(f.Content) == source }) {
				t.Error("the run did not get its script")
			}
			got := runState(t, store, run.ID)
			if want := map[bool]string{true: agentstore.StateSucceeded, false: agentstore.StateFailed}[c.code == ""]; got.State != want || got.OutcomeCode != c.code ||
				!strings.Contains(got.OutcomeMessage, c.message) || got.Script == nil || got.Script.StoppedAtStep != c.at || got.Script.Revision != 1 {
				t.Errorf("run %+v script %+v", got, got.Script)
			}
		})
	}
}
