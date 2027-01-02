package journeys

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Inventory row 167: an agent written in TypeScript (ADR-20261226200000).

// TestAgentTypeScriptStarter deploys the agent-node starter as its README
// says, with the SDK that npm has, and asks it through the typed client. Its
// test cases gate the release, so a live release means that a real model used
// the tool in the agent's own code. It runs only when
// GREGALE_E2E_AGENT_RUN_INTEGRATION names an Anthropic integration of the
// account, whose key pays for three short runs.
func TestAgentTypeScriptStarter(t *testing.T) {
	integration := os.Getenv("GREGALE_E2E_AGENT_RUN_INTEGRATION")
	if integration == "" {
		t.Skip("set GREGALE_E2E_AGENT_RUN_INTEGRATION to the name of an Anthropic integration")
	}
	if _, err := exec.LookPath("npm"); err != nil {
		t.Skip("npm is not installed")
	}
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &typeScriptAgentJourney{agentToolsJourney: agentToolsJourney{tg: tg, name: tg.slug("support"), created: true}, dir: filepath.Join(t.TempDir(), "starter")}
	j.available(t)
	j.released(t, "agent-sdk")
	t.Cleanup(func() { j.deleteAgent(t) }) // after the app, which owns it
	app := tg.app(t, "agent-ts")
	s := newStory(t)
	s.step("install_and_unit_test", func(t *testing.T) {
		tg.ok(t, time.Minute, "init", "--template", "agent-node", "--path", j.dir)
		j.replace(t, "gregale.yaml", "- name: support", "- name: "+j.name)
		j.replace(t, "ask.ts", "('support')", "('"+j.name+"')")
		j.replace(t, "agents/support.ts", "  tools: [lookupOrder],", "  integration: '"+integration+"',\n  tools: [lookupOrder],")
		j.node(t, "npm", "install", "--no-audit", "--no-fund")
		j.node(t, "npm", "test")
		j.node(t, "npm", "run", "check")
		tg.ok(t, 2*time.Minute, "agent", "validate", "--path", j.dir)
	})
	s.step("a_model_passes_the_test_cases", func(t *testing.T) {
		receipt := tg.deployWith(t, app, false, "--path", j.dir)
		tests := asList(field(object(t, tg.ok(t, time.Minute, "agent", "tests", str(receipt, "id")).stdout), "tests"))
		if len(tests) != 2 {
			t.Fatalf("the release's test cases = %s, want two", compact(tests))
		}
		for _, c := range tests {
			if str(c, "state") != "passed" || num(c, "model_spend_millicents") <= 0 {
				t.Errorf("test case %s, want it passed by a model", compact(c))
			}
		}
	})
	s.step("typed_client_gets_the_answer", func(t *testing.T) {
		// Only the starter's own data says that DHL has this order.
		if out := j.node(t, "node", "ask.ts", "Who delivers order A-1001?"); !strings.Contains(out, "DHL") {
			t.Fatalf("the agent answered %s, want DHL", tail(out, 1000))
		}
	})
	s.check("client_reports_a_refusal", func(t *testing.T) {
		j.replace(t, "ask.ts", "('"+j.name+"')", "('"+j.name+"-none')")
		if out, err := j.command(t, "node", "ask.ts"); err == nil || !strings.Contains(out, "AgentRunError") || !strings.Contains(out, "404") {
			t.Fatalf("asking an agent that does not exist: %v: %s, want an AgentRunError with 404", err, tail(out, 1000))
		}
	})
}

type typeScriptAgentJourney struct {
	agentToolsJourney
	dir string
}

// command runs a program in the starter's folder, as the customer's server
// with its API key.
func (j *typeScriptAgentJourney) command(t *testing.T, name string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), agentToolsRunWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = j.dir
	cmd.Env = append(os.Environ(), "GREGALE_API_KEY="+j.key, "GREGALE_API_URL="+j.tg.api)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (j *typeScriptAgentJourney) node(t *testing.T, name string, args ...string) string {
	t.Helper()
	out, err := j.command(t, name, args...)
	if err != nil {
		t.Fatalf("%s %s: %v: %s", name, strings.Join(args, " "), err, tail(out, 2000))
	}
	return out
}

func (j *typeScriptAgentJourney) replace(t *testing.T, file, from, to string) {
	t.Helper()
	path := filepath.Join(j.dir, filepath.FromSlash(file))
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(raw), from) != 1 {
		t.Fatalf("%s does not have %q once", file, from)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(raw), from, to, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
}
