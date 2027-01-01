package main_test

// adr: 20261223163000

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/webagent"
)

// webAgentSettingsAPI answers every call with one agent and keeps the calls.
func webAgentSettingsAPI(t *testing.T, status int, body string) *[]string {
	t.Helper()
	calls := &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		*calls = append(*calls, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(raw)))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	t.Chdir(t.TempDir())
	return calls
}

func TestCmdWebAgentSettingsSet(t *testing.T) {
	const agent = `{"app":"support","revision":4,"seen_revision":3,"seen_at":"2026-12-29T10:00:00Z","settings":{"greeting":"Ahoy!","answers":[{"question":"q","answer":"a"}]}}`
	calls := webAgentSettingsAPI(t, http.StatusOK, agent)
	out := captureAddDatadogStdout(t)
	for path, text := range map[string]string{"answers.json": `[{"question":"Ship abroad?","answer":"Yes."}]`, "me.md": "Help.\n"} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"settings", "set", "--app", "support", "--greeting", "Ahoy!", "--instructions-file", "me.md", "--answers-file", "answers.json",
		"--site", "https://a.test", "--site", "https://b.test", "--clear", "color"}
	if code := main.CmdWebAgents(args); code != 0 {
		t.Fatalf("set = %d\n%s", code, out)
	}
	method, body, _ := strings.Cut((*calls)[0], " {")
	var got map[string]any
	if err := json.Unmarshal([]byte("{"+body), &got); err != nil || method != "PATCH /v1/apps/support/web-agent" {
		t.Fatalf("call = %s: %v", (*calls)[0], err)
	}
	if keys := slices.Sorted(maps.Keys(got)); !slices.Equal(keys, []string{"allowed_origins", "answers", "color", "greeting", "instructions"}) || got["color"] != "" || got["instructions"] != "Help.\n" {
		t.Fatalf("change = %v; want only what was named", got)
	}
	for _, want := range []string{"without a deploy", "Ahoy!", "from its files", "within seconds"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestCmdWebAgentSettingsCalls(t *testing.T) {
	for want, args := range map[string][]string{
		"GET /v1/apps/support/web-agent":                                       {"get"},
		"GET /v1/apps/support/web-agent/versions":                              {"history"},
		"POST /v1/apps/support/web-agent/versions/3/restore":                   {"restore", "3"},
		"DELETE /v1/apps/support/web-agent/site":                               {"import", "--forget"},
		`POST /v1/apps/support/web-agent/site {"url":"https://www.acme.test"}`: {"import", "https://www.acme.test"},
	} {
		t.Run(args[0], func(t *testing.T) {
			calls := webAgentSettingsAPI(t, http.StatusOK, `{"settings":{}}`)
			_ = captureAddDatadogStdout(t)
			if code := main.CmdWebAgents(append(append([]string{"settings"}, args...), "--app", "support")); code != 0 || (*calls)[0] != want {
				t.Fatalf("%v = %d, calls = %v; want %s", args, code, *calls, want)
			}
		})
	}
}

func TestCmdWebAgentSettingsRefusesBeforeCalling(t *testing.T) {
	for name, args := range map[string][]string{
		"no subcommand":        {},
		"unknown subcommand":   {"paint"},
		"nothing to change":    {"set", "--app", "support"},
		"set and cleared":      {"set", "--app", "support", "--name", "Ada", "--clear", "name"},
		"unknown setting":      {"set", "--app", "support", "--clear", "limits"},
		"instructions twice":   {"set", "--app", "support", "--instructions", "a", "--instructions-file", "b"},
		"missing answers file": {"set", "--app", "support", "--answers-file", "none.json"},
		"no revision":          {"restore", "--app", "support"},
		"bad revision":         {"restore", "latest", "--app", "support"},
		"url and forget":       {"import", "https://a.test", "--forget", "--app", "support"},
		"no app":               {"get"},
	} {
		t.Run(name, func(t *testing.T) {
			calls := webAgentSettingsAPI(t, http.StatusOK, `{}`)
			if code := main.CmdWebAgents(append([]string{"settings"}, args...)); code == 0 || len(*calls) != 0 {
				t.Fatalf("code = %d, calls = %v; want a refusal before any call", code, *calls)
			}
		})
	}
}

// Agents made by the CLI and by the API reach their gateway the same way.
func TestWebAgentEnvMatchesAddAI(t *testing.T) {
	if cli, server := main.AddAIEnv("anthropic", "int-1"), webagent.AnthropicEnv("int-1"); !maps.Equal(cli, server) {
		t.Fatalf("cli = %v, server = %v", cli, server)
	}
}
