package main_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func suppliedModels() []api.GregaleAIModel {
	return []api.GregaleAIModel{
		{Name: "embed", Kind: "embeddings", InputMillicentsPerMTok: 1_000},
		// $0.10 in and $0.50 out per million tokens.
		{Name: "open-small", Kind: "chat", InputMillicentsPerMTok: 10_000, OutputMillicentsPerMTok: 50_000, MaxOutputTokens: 8_192},
	}
}

func TestCmdWebAgentCreateWithAGregaleModel(t *testing.T) {
	f := &fakeWebAgentAPI{models: suppliedModels(), credit: 100_000}
	f.serve(t)
	stubWebAgentDeploy(t, 0)
	out := captureAddDatadogStdout(t)
	if code := main.CmdWebAgents([]string{"create", "support", "--model", "open-small"}); code != 0 {
		t.Fatalf("agent create = %d; want 0 without any key\n%s", code, out)
	}
	var config struct {
		Provider, Model string
		Limits          map[string]int64
	}
	if err := json.Unmarshal([]byte(readAgentFile(t, "support", "agent.json")), &config); err != nil || config.Provider != "gregale" ||
		config.Model != "open-small" || config.Limits["outputTokensPerCall"] != 8_192 {
		t.Fatalf("agent.json: %+v, %v", config, err)
	}
	if f.secrets["OPENAI_BASE_URL"] == "" || f.secrets["ANTHROPIC_API_KEY"] != "" {
		t.Fatalf("app settings: %v", f.secrets)
	}
	// $5 at $0.50 per million tokens.
	if f.appCap == nil || *f.appCap != 10_000_000 {
		t.Fatalf("the agent's cap = %v; want 10000000 tokens", f.appCap)
	}
	if f.policy == nil || *f.policy.UserDailyTokenLimit != 200_000 || f.policy.DailyCostLimitMillicents != nil {
		t.Fatalf("policy = %+v; want the visitor cap only, as other apps share the integration", f.policy)
	}
	for _, want := range []string{"10000000 tokens a day", "$5.00 at most", "gregale ai credit get"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	// A rerun finds the model in agent.json and leaves the caps alone.
	mine := int64(77)
	f.appCap, f.policy = &mine, nil
	if code := main.CmdWebAgents([]string{"create", "support"}); code != 0 || *f.appCap != 77 || f.policy != nil {
		t.Fatalf("second agent create = %d, cap %d, policy %+v", code, *f.appCap, f.policy)
	}
}

func TestCmdWebAgentCreateKeepsOtherAppsSettings(t *testing.T) {
	f := &fakeWebAgentAPI{models: suppliedModels(), credit: 1,
		offers: []api.OutboundIntegrationOffer{{ID: "int-g", AIProvider: "openai", CredentialSource: "gregale", CredentialConfigured: true}}}
	f.serve(t)
	stubWebAgentDeploy(t, 0)
	_ = captureAddDatadogStdout(t)
	if code := main.CmdWebAgents([]string{"create", "support", "--model", "open-small"}); code != 0 || f.policy != nil || f.appCap == nil {
		t.Fatalf("agent create = %d, policy %+v, cap %v; want only the agent's own cap", code, f.policy, f.appCap)
	}
}

func TestCmdWebAgentCreateRefusesAModel(t *testing.T) {
	for name, tc := range map[string]struct {
		credit int64
		args   []string
	}{
		"unknown":       {1, []string{"--model", "nope"}},
		"embeddings":    {1, []string{"--model", "embed"}},
		"no credit":     {0, []string{"--model", "open-small"}},
		"key":           {1, []string{"--model", "open-small", "--key-stdin"}},
		"integration":   {1, []string{"--model", "open-small", "--integration", "int-1"}},
		"claude no key": {1, []string{"--model", "claude-opus-5-6"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeWebAgentAPI{models: suppliedModels(), credit: tc.credit}
			f.serve(t)
			_ = captureAddDatadogStdout(t)
			if code := main.CmdWebAgents(append([]string{"create", "support"}, tc.args...)); code == 0 || len(f.calls) != 0 {
				t.Fatalf("agent create = %d after %v; want a refusal before any change", code, f.calls)
			}
		})
	}
}
