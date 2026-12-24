package journeys

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Inventory row 167: agents declared in gregale.yaml (ADR-20261223120000).
// The journey releases an agent-only repository twice and rolls back, and
// asks for a run after each step: the run must get the version the live
// release pins. Every run is cancelled at once, so no model is called.

type agentsAsCodeJourney struct {
	agentToolsJourney
	app, dir string
	v1, v2   map[string]any
}

// TestAgentsAsCode is the release and rollback of a declared agent.
func TestAgentsAsCode(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &agentsAsCodeJourney{agentToolsJourney: agentToolsJourney{tg: tg, name: tg.slug("aac"), created: true}, dir: t.TempDir()}
	j.available(t)
	j.released(t, "agents-as-code")
	t.Cleanup(func() { j.deleteAgent(t) }) // after the app, which owns it
	j.app = tg.app(t, "agents-only")
	s := newStory(t)
	s.step("validate", func(t *testing.T) {
		j.write(t, "Say one.")
		tg.ok(t, time.Minute, "agent", "validate", "--path", j.dir)
	})
	s.step("release_v1", func(t *testing.T) { j.v1 = tg.deployWith(t, j.app, false, "--path", j.dir) })
	s.step("runs_use_v1", func(t *testing.T) { j.runs(t, 1) })
	s.check("api_cannot_change_it", func(t *testing.T) {
		if res := tg.apiCall(http.MethodDelete, "/v1/agents/"+j.name, nil, j.key); res.status != http.StatusConflict {
			t.Fatalf("delete an agent an app manages: %s", res)
		}
	})
	s.step("release_v2", func(t *testing.T) {
		j.write(t, "Say two.")
		j.v2 = tg.deployWith(t, j.app, false, "--path", j.dir)
		j.runs(t, 2)
	})
	s.step("rollback_restores_v1", func(t *testing.T) {
		tg.ok(t, 27*time.Minute, "rollback", j.app, "--to", str(j.v1, "id"), "--expected-current", str(j.v2, "id"),
			"--reason", "e2e-journeys run "+tg.runID, "--wait", "--timeout", "25m")
		j.runs(t, 1)
	})
}

func (j *agentsAsCodeJourney) write(t *testing.T, prompt string) {
	t.Helper()
	manifest := fmt.Sprintf("agents_only: true\nagents:\n  - name: %s\n    harness: { preset: codex }\n    prompt: prompt.md\n    timeout: 1m\n", j.name)
	for name, body := range map[string]string{"gregale.yaml": manifest, "prompt.md": prompt} {
		if err := os.WriteFile(filepath.Join(j.dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// runs asks for a run, cancels it, and checks its version.
func (j *agentsAsCodeJourney) runs(t *testing.T, version int) {
	t.Helper()
	res := j.tg.apiCall(http.MethodPost, "/v1/agents/"+j.name+"/runs", map[string]any{}, j.key)
	var run struct {
		ID           string `json:"id"`
		AgentVersion int    `json:"agent_version"`
	}
	if err := json.Unmarshal(res.body, &run); err != nil || res.status/100 != 2 {
		t.Fatalf("start a run: %s", res)
	}
	j.tg.apiCall(http.MethodDelete, "/v1/agent-runs/"+run.ID, nil, j.key)
	if run.AgentVersion != version {
		t.Fatalf("the run got version %d, want %d", run.AgentVersion, version)
	}
}
