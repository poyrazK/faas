package main_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
)

const (
	testDiscordKey   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testDiscordToken = "discord-bot-token-discord-bot-token-discord-bot-token"
)

// fakePlaces is the running agent, Slack and Discord on one server.
type fakePlaces struct {
	api *fakeWebAgentAPI
	// old is an agent whose starter predates the feature.
	old bool
	// beforeLive is one that cannot let a person join the chat.
	beforeLive bool
	// stale is an agent that never gets its new secrets.
	stale      bool
	slackError string
	endpoint   string // what the Discord app sends to
	calls      []string
	bodies     map[string]map[string]any
}

func (p *fakePlaces) secret(name string) string {
	p.api.mu.Lock()
	defer p.api.mu.Unlock()
	return p.api.secrets[name]
}

func (p *fakePlaces) handle(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	call := r.Method + " " + r.URL.Path
	p.calls = append(p.calls, call)
	p.bodies[call] = body
	answer := func(status int, value any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(value)
	}
	switch {
	case strings.HasPrefix(r.URL.Path, "/app/") && p.old:
		answer(404, map[string]string{"code": "not_found"})
	case call == "GET /app/config.json":
		config := map[string]any{"name": "Assistant", "handoff": p.secret("AGENT_HANDOFF_TO") != "", "notice": nil}
		if !p.beforeLive {
			config["live"] = p.secret("AGENT_HANDOFF_LIVE") == "on" && p.secret("SLACK_BOT_TOKEN") != ""
		}
		if p.secret("AGENT_SAVE_QUESTIONS") == "on" {
			config["notice"] = "This chat is saved."
		}
		answer(200, config)
	case call == "POST /app/slack/events" && body["type"] == "url_verification":
		answer(200, map[string]any{"challenge": body["challenge"]})
	case call == "POST /app/slack/events":
		answer(map[bool]int{true: 401, false: 503}[p.secret("SLACK_BOT_TOKEN") != "" && !p.stale], nil)
	case call == "POST /app/discord/interactions":
		answer(map[bool]int{true: 401, false: 503}[p.secret("DISCORD_PUBLIC_KEY") != ""], nil)
	case call == "POST /app/mcp":
		config, _ := os.ReadFile("support/agent.json")
		if !strings.Contains(string(config), `"mcp": true`) {
			answer(404, nil)
			return
		}
		answer(200, map[string]any{"result": map[string]any{"tools": []map[string]string{{"name": "search"}, {"name": "fetch"}}}})
	case call == "POST /slack/auth.test":
		answer(200, map[string]any{"ok": p.slackError == "" && r.Header.Get("Authorization") == "Bearer xoxb-1-test", "error": p.slackError, "team": "Acme"})
	case r.Header.Get("Authorization") != "Bot "+testDiscordToken:
		answer(401, map[string]string{"message": "401: Unauthorized"})
	case call == "GET /discord/applications/@me":
		answer(200, map[string]any{"id": "42", "name": "Acme Bot", "verify_key": testDiscordKey, "interactions_endpoint_url": p.endpoint})
	case call == "PATCH /discord/applications/@me":
		if p.secret("DISCORD_PUBLIC_KEY") == "" {
			answer(400, map[string]string{"message": "could not be verified"})
			return
		}
		p.endpoint, _ = body["interactions_endpoint_url"].(string)
		answer(200, nil)
	default:
		answer(201, nil)
	}
}

// connectedAgent creates the agent support and the world around it.
func connectedAgent(t *testing.T) *fakePlaces {
	t.Helper()
	api := &fakeWebAgentAPI{}
	api.serve(t)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")
	for _, name := range []string{"SLACK_SIGNING_SECRET", "SLACK_BOT_TOKEN", "DISCORD_BOT_TOKEN"} {
		t.Setenv(name, "")
	}
	stubWebAgentDeploy(t, 0)
	captureAddDatadogStdout(t)
	if code := main.CmdWebAgents([]string{"create", "support", "--no-learn"}); code != 0 {
		t.Fatalf("agent create = %d", code)
	}
	p := &fakePlaces{api: api, bodies: map[string]map[string]any{}}
	srv := httptest.NewServer(http.HandlerFunc(p.handle))
	t.Cleanup(srv.Close)
	places := *main.WebAgentPlaces
	t.Cleanup(func() { *main.WebAgentPlaces = places })
	main.WebAgentPlaces.Slack, main.WebAgentPlaces.Discord = srv.URL+"/slack", srv.URL+"/discord"
	main.WebAgentPlaces.App = func(string) string { return srv.URL + "/app" }
	main.WebAgentPlaces.Wait, main.WebAgentPlaces.Poll = time.Second, time.Millisecond
	main.WebAgentPlaces.Terminal = func() bool { return false }
	api.calls = nil
	return p
}

func connect(t *testing.T, place string) (int, map[string]any) {
	t.Helper()
	*main.JsonOutput = true
	defer func() { *main.JsonOutput = false }()
	out := captureAddDatadogStdout(t)
	code := main.CmdWebAgents([]string{"connect", place, "--path", "support"})
	for _, secret := range []string{"xoxb-1-test", testDiscordToken, "0123456789abcdef0123456789abcdef"} {
		if strings.Contains(out.String(), secret) {
			t.Fatalf("the output holds a secret:\n%s", out)
		}
	}
	var got map[string]any
	if code == 0 {
		if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
			t.Fatalf("output: %v\n%s", err, out)
		}
	}
	return code, got
}

func TestCmdWebAgentConnectSlack(t *testing.T) {
	p := connectedAgent(t)

	// Without the secrets it says what to do, and changes nothing.
	code, got := connect(t, "slack")
	if code != 0 || got["connected"] != false || len(got["needs"].([]any)) != 2 || len(p.api.calls) != 0 {
		t.Fatalf("connect slack without secrets = %d %v, calls %v", code, got, p.api.calls)
	}
	link, err := url.Parse(got["setup_url"].(string))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Settings struct {
			Events struct {
				URL    string   `json:"request_url"`
				Events []string `json:"bot_events"`
			} `json:"event_subscriptions"`
		} `json:"settings"`
	}
	if err := json.Unmarshal([]byte(link.Query().Get("manifest_json")), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Settings.Events.URL != "https://support.example.test/slack/events" || len(manifest.Settings.Events.Events) != 2 {
		t.Fatalf("manifest = %+v", manifest)
	}

	t.Setenv("SLACK_SIGNING_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("SLACK_BOT_TOKEN", "xoxp-not-a-bot")
	if code, _ := connect(t, "slack"); code == 0 || len(p.api.calls) != 0 {
		t.Fatalf("a user token was accepted: %d, calls %v", code, p.api.calls)
	}
	t.Setenv("SLACK_BOT_TOKEN", "xoxb-1-test")
	p.slackError = "account_inactive"
	if code, _ := connect(t, "slack"); code == 0 || len(p.api.calls) != 0 {
		t.Fatalf("a token Slack refuses was stored: %d, calls %v", code, p.api.calls)
	}
	p.slackError = ""
	code, got = connect(t, "slack")
	if code != 0 || got["connected"] != true || got["name"] != "Acme" {
		t.Fatalf("connect slack = %d %v", code, got)
	}
	if p.secret("SLACK_BOT_TOKEN") != "xoxb-1-test" || p.secret("SLACK_SIGNING_SECRET") == "" || !slices.Contains(p.api.calls, "POST /v1/apps/support/restart") {
		t.Fatalf("calls = %v; want both secrets stored and a restart", p.api.calls)
	}

	p.api.restart = "failed"
	if code, _ := connect(t, "slack"); code == 0 {
		t.Error("connected although the restart failed")
	}
	p.api.restart, p.stale = "", true
	main.WebAgentPlaces.Wait = 20 * time.Millisecond
	if code, _ := connect(t, "slack"); code == 0 {
		t.Error("connected although the agent runs without the secrets")
	}
}

func TestCmdWebAgentConnectTakesFlagsFirst(t *testing.T) {
	connectedAgent(t)
	if code := main.CmdWebAgents([]string{"connect", "--path", "support", "slack"}); code != 0 {
		t.Errorf("connect --path support slack = %d", code)
	}
	for _, args := range [][]string{{"connect", "--path", "support"}, {"connect", "slack", "mcp", "--path", "support"}} {
		if code := main.CmdWebAgents(args); code == 0 {
			t.Errorf("%v was accepted", args)
		}
	}
}

func TestCmdWebAgentConnectDiscord(t *testing.T) {
	p := connectedAgent(t)
	t.Setenv("DISCORD_BOT_TOKEN", testDiscordToken)

	p.endpoint = "https://other.example/bot"
	if code, _ := connect(t, "discord"); code == 0 || len(p.api.calls) != 0 || p.endpoint != "https://other.example/bot" {
		t.Fatalf("took over another bot: %d, calls %v", code, p.api.calls)
	}
	p.endpoint = ""
	code, got := connect(t, "discord")
	if code != 0 || got["connected"] != true || p.endpoint != "https://support.example.test/discord/interactions" {
		t.Fatalf("connect discord = %d %v, endpoint %q", code, got, p.endpoint)
	}
	if command := p.bodies["POST /discord/applications/42/commands"]; command["name"] != "ask" {
		t.Fatalf("command = %v", command)
	}
	if p.secret("DISCORD_PUBLIC_KEY") != testDiscordKey || p.secret("DISCORD_BOT_TOKEN") != "" {
		t.Fatal("want the public key stored, and never the bot token")
	}
	if code, _ := connect(t, "discord"); code != 0 {
		t.Fatalf("a second run = %d", code)
	}
	p.api.canonical = "https://help.acme.test"
	if code, _ := connect(t, "discord"); code != 0 || p.endpoint != "https://help.acme.test/discord/interactions" {
		t.Fatalf("with a custom domain = %d, endpoint %q", code, p.endpoint)
	}
}

func TestCmdWebAgentConnectMCP(t *testing.T) {
	connectedAgent(t)
	deploys := stubWebAgentDeploy(t, 0)
	code, got := connect(t, "mcp")
	if code != 0 || got["setup_url"] != "https://support.example.test/mcp" || len(got["tools"].([]any)) != 2 || len(*deploys) != 1 {
		t.Fatalf("connect mcp = %d %v, deploys %v", code, got, *deploys)
	}
	if code, _ := connect(t, "mcp"); code != 0 || len(*deploys) != 1 {
		t.Fatalf("a second run = %d, deploys %v; want no deploy", code, *deploys)
	}
}

func TestCmdWebAgentConnectNeedsACurrentAgent(t *testing.T) {
	p := connectedAgent(t)
	p.old = true
	for _, place := range []string{"slack", "discord"} {
		if code, _ := connect(t, place); code == 0 {
			t.Errorf("connected %s to an agent that cannot answer it", place)
		}
	}
	p.old = false
	if err := os.Remove("support/slack.js"); err != nil {
		t.Fatal(err)
	}
	if code, _ := connect(t, "slack"); code == 0 || len(p.api.calls) != 0 {
		t.Errorf("connected files without slack.js: calls %v", p.api.calls)
	}
	if code, _ := connect(t, "fax"); code == 0 {
		t.Error("connected a fax")
	}
}
