package journeys

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// webAgentJourney is the state TestWebAgent's steps share.
type webAgentJourney struct {
	tg                *target
	slug, dir, base   string
	integration       string
	live, liveBase    string
	sharedIntegration string
}

// TestWebAgent is a developer putting an agent on their site
// (ADR-20261223163000): one `gregale agent create` gives them a capped,
// public chat page and a script tag, a token from their backend signs a
// visitor in, `gregale agent update` finds nothing to do, and `gregale agent
// knowledge import` reads pages of a real site into its files. The Anthropic
// key is a stand-in, so the agent answers with its plain error.
//
// With GREGALE_E2E_WEB_AGENT_INTEGRATION, an Anthropic integration with a
// real key, a second agent answers and uses a tool of the visitor's page. The
// provider bills those two calls.
func TestWebAgent(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &webAgentJourney{tg: tg, dir: filepath.Join(t.TempDir(), "agent"), sharedIntegration: os.Getenv("GREGALE_E2E_WEB_AGENT_INTEGRATION")}
	// Apps are made here, not in a step: a step's cleanups run when it ends.
	j.slug = tg.app(t, "web-agent")
	if j.sharedIntegration != "" {
		j.live = tg.app(t, "web-agent-live")
	}
	t.Cleanup(func() {
		if j.integration != "" {
			tg.run(t, time.Minute, "ai", "integrations", "rm", j.integration, "--yes")
		}
	})
	s := newStory(t)
	s.step("ai_gateway_enabled", func(t *testing.T) { featureEnabled(t, tg, "ai-gateway") })
	s.step("create", j.create)
	s.check("only_the_site_may_show_it", j.page)
	s.check("visitor_sees_a_plain_error", j.plainError)
	s.check("signed_in_visitor", j.signedIn)
	s.check("update_finds_nothing", j.update)
	s.check("learns_a_site", j.learn)
	s.check("slack_setup_link", j.slackSetup)
	s.check("other_ai_apps_search_it", j.mcp)
	s.check("hands_over_and_saves_questions", j.inbox)
	s.check("changes_without_a_deploy", j.liveSettings)
	s.check("tests_a_change_first", j.tests)
	s.check("uses_a_service_without_code", j.service)
	s.check("real_model_uses_a_page_tool", j.pageTool)
}

func (j *webAgentJourney) create(t *testing.T) {
	key := "sk-ant-e2e-" + randomHex(t, 24)
	j.tg.addSensitive(key)
	doc := object(t, j.tg.runWithEnvOK(t, []string{"E2E_ANTHROPIC_KEY=" + key}, 12*time.Minute,
		"agent", "create", j.slug, "--path", j.dir, "--site", "https://www.example.com",
		"--daily-cost", "1", "--visitor-daily-tokens", "20000", "--key-env", "E2E_ANTHROPIC_KEY").stdout)
	j.integration, j.base = str(doc, "integration_id"), strings.TrimRight(str(doc, "url"), "/")
	if j.integration == "" || j.base == "" || str(doc, "app") != j.slug {
		t.Fatalf("agent create should report its app, URL and integration: %s", compact(doc))
	}
	if num(doc, "daily_cost_limit_millicents") != 100_000 || num(doc, "visitor_daily_token_limit") != 20_000 {
		t.Fatalf("the agent is live without the caps it was asked for: %s", compact(doc))
	}
	if !strings.Contains(str(doc, "script_tag"), j.base+"/agent.js") {
		t.Fatalf("script_tag does not load the agent: %s", compact(doc))
	}
	if strings.Contains(compact(doc), key) {
		t.Fatal("agent create printed the provider key")
	}
}

func (j *webAgentJourney) page(t *testing.T) {
	r := get(j.base + "/")
	if csp := r.header.Get("Content-Security-Policy"); r.status != http.StatusOK || !strings.Contains(csp, "frame-ancestors 'self' http://localhost:* https://www.example.com") {
		t.Fatalf("the chat page should name its site in frame-ancestors, got %q: %s", csp, r)
	}
	if r := get(j.base + "/agent.js"); r.status != http.StatusOK || !strings.Contains(string(r.body), "gregaleAgent") {
		t.Fatalf("GET /agent.js: %s", r)
	}
}

// webAgentEvent is one Server-Sent Event of an answer.
type webAgentEvent struct {
	name string
	data map[string]any
}

// chat posts to the agent and returns the events of its answer.
func (j *webAgentJourney) chat(t *testing.T, base string, body map[string]any) (httpResult, []webAgentEvent) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r := send(http.MethodPost, base+"/v1/chat", map[string]string{"Content-Type": "application/json"}, raw)
	var events []webAgentEvent
	for _, block := range strings.Split(string(r.body), "\n\n") {
		name, data, ok := strings.Cut(block, "\ndata: ")
		if !ok || !strings.HasPrefix(name, "event: ") {
			continue
		}
		event := webAgentEvent{name: strings.TrimPrefix(name, "event: ")}
		if err := json.Unmarshal([]byte(data), &event.data); err != nil {
			t.Fatalf("event %s is not JSON: %v", event.name, err)
		}
		events = append(events, event)
	}
	return r, events
}

// plainError — the stand-in key is refused upstream, and the visitor must not
// learn why.
func (j *webAgentJourney) plainError(t *testing.T) {
	r, events := j.chat(t, j.base, map[string]any{"message": "Hello"})
	if r.status != http.StatusOK || len(events) != 1 || events[0].name != "error" || str(events[0].data, "code") != "unavailable" {
		t.Fatalf("a refused key should end in one plain error: %s", r)
	}
}

func (j *webAgentJourney) signedIn(t *testing.T) {
	secret := randomHex(t, 32)
	j.tg.addSensitive(secret)
	j.tg.ok(t, 5*time.Minute, "env", "set", "--app", j.slug, "AGENT_USER_SECRET="+secret, "--restart")
	message := func(key string) map[string]any {
		return map[string]any{"message": "Hello", "user_token": webAgentUserToken(t, key)}
	}
	eventually(t, "the agent accepts its site's token", 3*time.Minute, 5*time.Second, func() (bool, string) {
		r, _ := j.chat(t, j.base, message(secret))
		return r.status == http.StatusOK, r.String()
	})
	if r, _ := j.chat(t, j.base, message(randomHex(t, 32))); r.status != http.StatusUnauthorized || !strings.Contains(string(r.body), `"sign_in_expired"`) {
		t.Fatalf("a token signed with another secret should be refused: %s", r)
	}
}

// webAgentUserToken signs the JWT a site's backend would.
func webAgentUserToken(t *testing.T, secret string) string {
	t.Helper()
	claims, err := json.Marshal(map[string]any{"sub": "e2e-user", "name": "Ada", "exp": time.Now().Add(10 * time.Minute).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	body := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`)) + "." + base64.RawURLEncoding.EncodeToString(claims)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (j *webAgentJourney) update(t *testing.T) {
	doc := object(t, j.tg.ok(t, time.Minute, "agent", "update", "--path", j.dir).stdout)
	for _, list := range []string{"updated", "added", "kept", "blocked"} {
		if paths, ok := field(doc, list).([]any); !ok || len(paths) != 0 {
			t.Errorf("%s should be empty for a new agent: %s", list, compact(doc))
		}
	}
}

// learn reads a few pages of the public docs, then refreshes them.
func (j *webAgentJourney) learn(t *testing.T) {
	const docs = "https://gregale.dev/docs"
	first := object(t, j.tg.ok(t, 4*time.Minute, "agent", "knowledge", "import", docs, "--max-pages", "5", "--path", j.dir).stdout)
	sites, _ := field(first, "sites").([]any)
	if len(sites) != 1 {
		t.Fatalf("one site was read: %s", compact(first))
	}
	site, _ := sites[0].(map[string]any)
	added, _ := site["added"].([]any)
	if len(added) != 5 {
		t.Fatalf("five pages should be new: %s", compact(first))
	}
	page, err := os.ReadFile(filepath.Join(j.dir, "knowledge", "site", fmt.Sprint(added[0])))
	if err != nil || !strings.HasPrefix(string(page), "# ") || !strings.Contains(string(page), "\nURL: "+docs) {
		t.Fatalf("a page file holds its title, address and text: %v\n%.300s", err, page)
	}
	again := object(t, j.tg.ok(t, 4*time.Minute, "agent", "knowledge", "import", "--max-pages", "5", "--path", j.dir).stdout)
	if sites, _ = field(again, "sites").([]any); len(sites) != 1 {
		t.Fatalf("a refresh reads the same site: %s", compact(again))
	}
}

// slackSetup needs no Slack account: the running agent confirms the address, and
// the command says what to do next.
func (j *webAgentJourney) slackSetup(t *testing.T) {
	doc := object(t, j.tg.runWithEnvOK(t, []string{"SLACK_SIGNING_SECRET=", "SLACK_BOT_TOKEN="}, 2*time.Minute, "agent", "connect", "slack", "--path", j.dir).stdout)
	if doc["connected"] != false || !strings.Contains(str(doc, "setup_url"), url.QueryEscape(j.base+"/slack/events")) {
		t.Fatalf("connect slack should link to a Slack app that sends to the agent: %s", compact(doc))
	}
}

// mcp turns the MCP address on and searches the pages learned before.
func (j *webAgentJourney) mcp(t *testing.T) {
	doc := object(t, j.tg.ok(t, 12*time.Minute, "agent", "connect", "mcp", "--path", j.dir).stdout)
	if str(doc, "setup_url") != j.base+"/mcp" {
		t.Fatalf("connect mcp should report the address: %s", compact(doc))
	}
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search","arguments":{"query":"deploy an app"}}}`
	res, err := http.Post(j.base+"/mcp", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode != http.StatusOK || !strings.Contains(string(raw), "https://gregale.dev/docs") {
		t.Fatalf("search over MCP found none of the learned pages: %d %.500s", res.StatusCode, raw)
	}
}

// inbox turns on handing over by email and saved questions. The stand-in key
// gives no answers, so the list stays empty and no mail is sent.
func (j *webAgentJourney) inbox(t *testing.T) {
	if before := j.config(t); before["notice"] != nil || before["handoff"] != false {
		t.Fatalf("both should be off for a new agent: %s", compact(before))
	}
	for _, place := range []string{"handoff", "questions"} {
		if doc := object(t, j.tg.ok(t, 6*time.Minute, "agent", "connect", place, "--path", j.dir).stdout); doc["connected"] != true {
			t.Fatalf("connect %s: %s", place, compact(doc))
		}
	}
	if after := j.config(t); str(after, "notice") == "" || after["handoff"] != true {
		t.Fatalf("the chat should say that it is saved, and offer a person: %s", compact(after))
	}
	doc := object(t, j.tg.ok(t, time.Minute, "agent", "questions", "--all", "--path", j.dir).stdout)
	if list, ok := field(doc, "questions").([]any); !ok || len(list) != 0 {
		t.Fatalf("nobody has been answered yet: %s", compact(doc))
	}
}

// config is what the chat page asks the running agent for.
func (j *webAgentJourney) config(t *testing.T) map[string]any {
	t.Helper()
	res, err := http.Get(j.base + "/config.json")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var out map[string]any
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (j *webAgentJourney) released(t *testing.T) {
	t.Helper()
	list, _ := field(object(t, j.tg.ok(t, time.Minute, "feature", "list").stdout), "capabilities").([]any)
	if !slices.ContainsFunc(list, func(c any) bool { return str(c, "key") == "web-agents" && str(c, "enabled") == "true" }) {
		t.Skip("web-agents is not on for this account")
	}
}

// tests asks the agent two questions with a new greeting. Its key is a
// stand-in, so the model refuses: the run says so, and visitors keep what
// they have.
func (j *webAgentJourney) tests(t *testing.T) {
	j.released(t)
	before := str(j.config(t), "greeting")
	j.tg.ok(t, time.Minute, "agent", "checks", "create", "Do you ship abroad?", "--expect", "Yes, to all of Europe", "--path", j.dir)
	j.tg.ok(t, time.Minute, "agent", "checks", "create", "Where are you?", "--path", j.dir)
	r := j.tg.run(t, 5*time.Minute, "agent", "checks", "run", "--greeting", "Never published", "--publish", "--path", j.dir)
	run := object(t, r.stdout)
	results, _ := field(run, "results").([]any)
	if r.exit != 1 || str(run, "state") != "error" || len(results) != 2 {
		t.Fatalf("a run without a working key: exit %d: %s", r.exit, r.stdout)
	}
	for _, result := range results {
		if str(result, "state") != "error" || str(result, "reason") == "" {
			t.Errorf("result = %v; want the reason the model did not answer", result)
		}
	}
	if got := str(j.config(t), "greeting"); got != before {
		t.Errorf("visitors get %q, which was not tested", got)
	}
	j.tg.ok(t, time.Minute, "agent", "checks", "delete", "2", "--path", j.dir)
}

// liveSettings changes the running agent, then takes the change back.
func (j *webAgentJourney) liveSettings(t *testing.T) {
	j.released(t)
	before := str(j.config(t), "greeting")
	shows := func(want string) {
		t.Helper()
		eventually(t, "the chat to greet with "+want, time.Minute, 3*time.Second, func() (bool, string) {
			got := str(j.config(t), "greeting")
			return got == want, got
		})
	}
	const greeting = "Hello from the journey"
	first := object(t, j.tg.ok(t, time.Minute, "agent", "settings", "set", "--color", "#1f6feb", "--path", j.dir).stdout)
	j.tg.ok(t, time.Minute, "agent", "settings", "set", "--greeting", greeting, "--path", j.dir)
	shows(greeting)
	j.tg.ok(t, time.Minute, "agent", "settings", "restore", fmt.Sprint(int64(num(first, "revision"))), "--path", j.dir)
	shows(before)
}

// service connects an MCP server without a deploy: the agent's own address,
// which connect mcp turned on and which needs no key.
func (j *webAgentJourney) service(t *testing.T) {
	j.released(t)
	address := strings.TrimRight(j.url, "/") + "/mcp"
	offer := object(t, j.tg.ok(t, time.Minute, "agent", "tools", "inspect", "--mcp", address, "--path", j.dir).stdout)
	if len(items(offer, "actions")) == 0 {
		t.Fatalf("the MCP server offers nothing: %v", offer)
	}
	uses := func(want float64) {
		t.Helper()
		eventually(t, fmt.Sprintf("the running agent to use %v services", want), time.Minute, 3*time.Second, func() (bool, string) {
			got := num(j.config(t), "services")
			return got == want, fmt.Sprint(got)
		})
	}
	j.tg.ok(t, time.Minute, "agent", "tools", "connect", "self", "--mcp", address, "--allow-reads", "--path", j.dir)
	uses(1)
	j.tg.ok(t, time.Minute, "agent", "tools", "disconnect", "self", "--path", j.dir)
	uses(0)
}

// pageTool plays the visitor's browser: the answer stops for a tool of the
// page, and a second request brings its result.
func (j *webAgentJourney) pageTool(t *testing.T) {
	if j.live == "" {
		t.Skip("set GREGALE_E2E_WEB_AGENT_INTEGRATION to an Anthropic integration with a real key")
	}
	doc := object(t, j.tg.ok(t, 12*time.Minute, "agent", "create", j.live, "--path", filepath.Join(t.TempDir(), "agent"),
		"--integration", j.sharedIntegration, "--prompt", "Use the tools you are given. Answer in one short sentence.").stdout)
	j.liveBase = strings.TrimRight(str(doc, "url"), "/")
	r, events := j.chat(t, j.liveBase, map[string]any{"message": "Read my cart and tell me the SKU that is in it.", "tools": []any{map[string]any{
		"name": "read_cart", "description": "Read what is in the visitor's cart.", "input_schema": map[string]any{"type": "object", "properties": map[string]any{}}}}})
	if len(events) == 0 || events[len(events)-1].name != "page_tools" {
		t.Fatalf("the answer should wait for the page's tool: %s", r)
	}
	waiting := events[len(events)-1].data
	sku := "SKU-" + randomHex(t, 4)
	var results []any
	calls, _ := field(waiting, "calls").([]any)
	for _, call := range calls {
		results = append(results, map[string]any{"id": str(call, "id"), "content": `[{"sku":"` + sku + `"}]`})
	}
	r, events = j.chat(t, j.liveBase, map[string]any{"state": str(waiting, "state"), "results": results})
	var answer strings.Builder
	for _, event := range events {
		if event.name == "text" {
			answer.WriteString(str(event.data, "text"))
		}
	}
	if len(events) == 0 || events[len(events)-1].name != "done" || !strings.Contains(answer.String(), sku) {
		t.Fatalf("the answer should name %s from the page's cart, got %q: %s", sku, answer.String(), r)
	}
}
