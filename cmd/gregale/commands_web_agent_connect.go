package main

// `gregale agent connect` (dispatched as `web-agents connect`;
// ADR-20261223163000 decision 11): the agent a site shows also answers in Slack
// and Discord, and gives other AI apps its knowledge over MCP.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	webAgentConnectUsage = "usage: gregale agent connect <slack|discord|mcp|handoff|questions> [--to WHO] [--from ADDRESS] [--live] [--path DIR]"

	webAgentSlackSecret  = "SLACK_SIGNING_SECRET"
	webAgentSlackToken   = "SLACK_BOT_TOKEN"
	webAgentDiscordKey   = "DISCORD_PUBLIC_KEY"
	webAgentDiscordToken = "DISCORD_BOT_TOKEN"

	webAgentReplyMaxBytes = 1 << 20
)

// webAgentPlaces are the APIs `agent connect` calls. Tests replace them.
var webAgentPlaces = struct {
	Slack, Discord string
	// App maps an agent's address to where it answers.
	App func(string) string
	// Wait is how long a restarted agent may take to answer again.
	Wait, Poll time.Duration
	Terminal   func() bool
}{
	Slack: "https://slack.com/api", Discord: "https://discord.com/api/v10",
	App:  func(appURL string) string { return appURL },
	Wait: 2 * time.Minute, Poll: 2 * time.Second,
	Terminal: func() bool { return !jsonOutput && !nonInteractive && stdinIsTerminal() },
}

var webAgentPlaceHTTP = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// webAgentConnection is the --json shape. It never holds a secret.
type webAgentConnection struct {
	Place     string `json:"place"`
	App       string `json:"app"`
	URL       string `json:"url"`
	Connected bool   `json:"connected"`
	// Name is the Slack workspace or the Discord app.
	Name string `json:"name,omitempty"`
	// SetupURL is the page a person opens next, if any.
	SetupURL string `json:"setup_url,omitempty"`
	// Needs names the environment variables to set before running it again.
	Needs []string `json:"needs,omitempty"`
	// Tools are what other AI apps can call.
	Tools []string `json:"tools,omitempty"`
}

type webAgentConnect struct {
	dir, slug, url string
	// platformURL keeps working when url moves to a custom domain.
	platformURL string
	name        string
	client      *api.Client
	app         api.AppResponse
	to, from    string // handoff only
	live        bool   // handoff only
}

func cmdWebAgentConnect(args []string) int {
	places := map[string]func(*webAgentConnect, context.Context) int{
		"slack": (*webAgentConnect).slack, "discord": (*webAgentConnect).discord, "mcp": (*webAgentConnect).mcp,
		"handoff": (*webAgentConnect).handoff, "questions": (*webAgentConnect).questions}
	if len(args) == 0 {
		PrintUsage(os.Stderr, webAgentConnectUsage, "web-agents")
		return 1
	}
	fs := newFlagSet("web-agents connect", flag.ContinueOnError)
	dir := fs.String("path", ".", "the agent's directory")
	to := fs.String("to", "", "handoff: an email address or a Slack channel (default: your account's address)")
	from := fs.String("from", "", "handoff: the sender, on a domain you verified for email")
	live := fs.Bool("live", false, "handoff: your team answers in the visitor's chat by replying in Slack")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 || places[fs.Arg(0)] == nil || fs.Arg(0) != "handoff" && (*to+*from != "" || *live) {
		return printErr("Invalid agent connect arguments", errors.New(webAgentConnectUsage))
	}
	place := fs.Arg(0)
	c := &webAgentConnect{dir: *dir, to: strings.TrimSpace(*to), from: strings.TrimSpace(*from), live: *live}
	if err := c.checkFiles(place); err != nil {
		return printErr("Cannot connect this agent yet", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	c.client = client
	ctx := context.Background()
	app, err := client.GetApp(ctx, c.slug)
	if err != nil {
		return printErr("Could not read the agent's app", err)
	}
	c.app = app
	c.url = strings.TrimRight(canonicalAppURL(app), "/")
	c.platformURL = strings.TrimRight(app.URL, "/")
	return places[place](c, ctx)
}

// checkFiles reads the agent in the directory without the network.
func (c *webAgentConnect) checkFiles(place string) error {
	if !webAgentProject(c.dir) {
		return fmt.Errorf("%s was not made by gregale agent create; name its directory with --path", c.dir)
	}
	if _, err := os.Stat(filepath.Join(c.dir, place+".js")); err != nil {
		return errors.New("its files are from an older version; bring them up to date and deploy: gregale agent update, then gregale deploy --rollout immediate")
	}
	linked, contextPath, err := findProjectContext(c.dir)
	if errors.Is(err, errProjectContextNotFound) || err == nil && contextPath != projectContextPath(absoluteOr(c.dir)) {
		return errors.New("it is not deployed yet: run gregale agent create first")
	}
	if err != nil {
		return err
	}
	config, err := readWebAgentConfig(filepath.Join(c.dir, "agent.json"))
	if err != nil {
		return err
	}
	c.slug = linked.App
	if c.name, _ = config["name"].(string); strings.TrimSpace(c.name) == "" {
		c.name = webAgentDefaultName
	}
	return nil
}

func absoluteOr(dir string) string {
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return dir
}

// post sends JSON to the running agent and reports its status and answer.
func (c *webAgentConnect) post(ctx context.Context, path string, body any, headers map[string]string) (int, map[string]any, error) {
	return webAgentPlaceCall(ctx, http.MethodPost, webAgentPlaces.App(c.url)+path, body, headers)
}

func webAgentPlaceCall(ctx context.Context, method, target string, body any, headers map[string]string) (int, map[string]any, error) {
	var payload io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		payload = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, payload)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "DiscordBot (https://gregale.dev, 1)") // the form Discord asks for
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	res, err := webAgentPlaceHTTP.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, webAgentReplyMaxBytes))
	if err != nil {
		return res.StatusCode, nil, err
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out) // not every answer is JSON; the status says enough
	return res.StatusCode, out, nil
}

var errWebAgentOld = errors.New("the running agent is from an older version; deploy the directory first: gregale deploy --rollout immediate")

// secrets reads the values from their environment variables, or asks a person
// for them. It returns nil when there is nobody to ask.
func (c *webAgentConnect) secrets(steps string, names, labels []string, check []*regexp.Regexp) ([]string, error) {
	values := make([]string, len(names))
	set := 0
	for i, name := range names {
		if values[i] = strings.TrimSpace(os.Getenv(name)); values[i] != "" {
			set++
		}
	}
	if set == 0 {
		if !webAgentPlaces.Terminal() {
			return nil, nil
		}
		_, _ = fmt.Fprintln(osStdout, steps)
		for i := range names {
			_, _ = fmt.Fprintf(osStderr, "%s (not shown as you paste it): ", labels[i])
			raw, err := term.ReadPassword(int(os.Stdin.Fd()))
			_, _ = fmt.Fprintln(osStderr)
			if err != nil {
				return nil, err
			}
			values[i] = strings.TrimSpace(string(raw))
		}
	}
	for i := range names {
		if !check[i].MatchString(values[i]) {
			return nil, fmt.Errorf("%s does not look right; copy the %s again", names[i], labels[i])
		}
	}
	return values, nil
}

// store seals the secrets in the app and waits until it runs with them.
func (c *webAgentConnect) store(ctx context.Context, names, values []string) error {
	for i, name := range names {
		if err := c.client.SetSecretWithScope(ctx, c.slug, name, values[i], ""); err != nil {
			return fmt.Errorf("store %s: %w", name, err)
		}
	}
	wakeID, parked, err := restartAfterSecretChange(ctx, c.client, c.slug, "")
	if err == nil && !parked { // a parked app reads them when it next wakes
		err = waitSecretRestart(ctx, c.client, c.slug, wakeID)
	}
	if err != nil {
		return fmt.Errorf("restart the agent: %w", err)
	}
	return nil
}

// waitFor asks until ready says yes. A restart leaves the old instance
// answering for a moment.
func (c *webAgentConnect) waitFor(ctx context.Context, ready func() bool) error {
	ctx, cancel := context.WithTimeout(ctx, webAgentPlaces.Wait)
	defer cancel()
	for !ready() {
		select {
		case <-ctx.Done():
			return errors.New("the agent did not come back in time; see gregale logs " + c.slug + ", then run this again")
		case <-time.After(webAgentPlaces.Poll):
		}
	}
	return nil
}

func (c *webAgentConnect) done(result webAgentConnection, print func(out io.Writer)) int {
	result.App, result.URL = c.slug, c.url
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	print(osStdout)
	return 0
}

// again tells someone without a terminal what to do.
func (c *webAgentConnect) again(place, setupURL, steps string, needs []string) int {
	return c.done(webAgentConnection{Place: place, SetupURL: setupURL, Needs: needs}, func(out io.Writer) {
		_, _ = fmt.Fprintf(out, "%s\nThen set %s and run this command again.\n", steps, strings.Join(needs, " and "))
	})
}

// slackManifestURL opens Slack's page for a new app with everything filled in.
func slackManifestURL(name, appURL string) (string, error) {
	manifest, err := json.Marshal(map[string]any{
		"display_information": map[string]any{"name": firstRunes(name, 35)},
		"features": map[string]any{
			"app_home": map[string]any{"home_tab_enabled": false, "messages_tab_enabled": true, "messages_tab_read_only_enabled": false},
			"bot_user": map[string]any{"display_name": firstRunes(name, 80), "always_online": true},
		},
		"oauth_config": map[string]any{"scopes": map[string]any{"bot": []string{"app_mentions:read", "channels:history", "chat:write", "groups:history", "im:history"}}},
		"settings": map[string]any{
			"event_subscriptions": map[string]any{"request_url": appURL + "/slack/events", "bot_events": []string{"app_mention", "message.im"}},
			"org_deploy_enabled":  false, "socket_mode_enabled": false, "token_rotation_enabled": false,
		},
	})
	if err != nil {
		return "", err
	}
	return "https://api.slack.com/apps?" + url.Values{"new_app": {"1"}, "manifest_json": {string(manifest)}}.Encode(), nil
}

func firstRunes(text string, limit int) string {
	if runes := []rune(text); len(runes) > limit {
		return string(runes[:limit])
	}
	return text
}

func (c *webAgentConnect) slack(ctx context.Context) int {
	const challenge = "gregale"
	status, answer, err := c.post(ctx, "/slack/events", map[string]string{"type": "url_verification", "challenge": challenge}, nil)
	if err != nil {
		return printErr("Could not reach the agent", err)
	}
	if status != http.StatusOK || answer["challenge"] != challenge {
		return printErr("Cannot connect this agent yet", errWebAgentOld)
	}
	setupURL, err := slackManifestURL(c.name, c.url)
	if err != nil {
		return printErr("Could not prepare the Slack app", err)
	}
	steps := "1. Open this link, choose your workspace and press Create. Everything is filled in:\n\n" + setupURL + "\n\n" +
		"2. Press Install to Workspace.\n" +
		"3. Copy two values: the Signing Secret under Basic Information, and the\n   Bot User OAuth Token (xoxb-...) under OAuth & Permissions.\n"
	names := []string{webAgentSlackSecret, webAgentSlackToken}
	values, err := c.secrets(steps, names, []string{"Signing Secret", "Bot User OAuth Token"},
		[]*regexp.Regexp{regexp.MustCompile(`^[0-9a-zA-Z]{16,128}$`), regexp.MustCompile(`^xoxb-[0-9A-Za-z-]+$`)})
	if err != nil {
		return printErr("Slack is not connected; nothing was changed", err)
	}
	if values == nil {
		return c.again("slack", setupURL, steps, names)
	}
	_, who, err := webAgentPlaceCall(ctx, http.MethodPost, webAgentPlaces.Slack+"/auth.test", nil, map[string]string{"Authorization": "Bearer " + values[1]})
	if err != nil {
		return printErr("Could not reach Slack; nothing was changed", err)
	}
	if who["ok"] != true {
		return printErr("Slack is not connected; nothing was changed", fmt.Errorf("slack refused the bot token: %v", who["error"]))
	}
	if err := c.store(ctx, names, values); err != nil {
		return printErr("Slack is not connected", err)
	}
	// With the secrets it refuses an unsigned event; without them it says 503.
	if err := c.waitFor(ctx, func() bool {
		status, _, err := c.post(ctx, "/slack/events", map[string]string{"type": "event_callback"}, nil)
		return err == nil && status == http.StatusUnauthorized
	}); err != nil {
		return printErr("Slack is not connected", err)
	}
	team, _ := who["team"].(string)
	return c.done(webAgentConnection{Place: "slack", Connected: true, Name: team}, func(out io.Writer) {
		PrintOK(out, "%s is in Slack: %s", c.name, team)
		_, _ = fmt.Fprintf(out, "In a channel, type /invite @%s, then ask: @%s what do you know?\nOr write to it directly, under Apps.\n", c.name, c.name)
		_, _ = fmt.Fprintln(out, "If it stays silent, open Event Subscriptions in the Slack app and press Verify or Retry next to the Request URL.")
	})
}

func (c *webAgentConnect) discord(ctx context.Context) int {
	const setupURL = "https://discord.com/developers/applications?new_application=true"
	status, _, err := c.post(ctx, "/discord/interactions", map[string]int{"type": 1}, nil)
	if err != nil {
		return printErr("Could not reach the agent", err)
	}
	if status != http.StatusServiceUnavailable && status != http.StatusUnauthorized {
		return printErr("Cannot connect this agent yet", errWebAgentOld)
	}
	steps := "1. Create a Discord app here, named as people should see it:\n   " + setupURL + "\n" +
		"2. Open Bot, press Reset Token and copy the token. It is used once, now, and not stored.\n"
	values, err := c.secrets(steps, []string{webAgentDiscordToken}, []string{"Bot token"}, []*regexp.Regexp{regexp.MustCompile(`^[0-9A-Za-z_.-]{50,200}$`)})
	if err != nil {
		return printErr("Discord is not connected; nothing was changed", err)
	}
	if values == nil {
		return c.again("discord", setupURL, steps, []string{webAgentDiscordToken})
	}
	call := func(method, path string, body any) (map[string]any, error) {
		status, out, err := webAgentPlaceCall(ctx, method, webAgentPlaces.Discord+path, body, map[string]string{"Authorization": "Bot " + values[0]})
		if err == nil && status/100 != 2 {
			err = fmt.Errorf("discord answered %d: %v", status, out["message"])
		}
		return out, err
	}
	app, err := call(http.MethodGet, "/applications/@me", nil)
	if err != nil {
		return printErr("Discord is not connected; nothing was changed", err)
	}
	id, _ := app["id"].(string)
	key, _ := app["verify_key"].(string)
	name, _ := app["name"].(string)
	endpoint := c.url + "/discord/interactions"
	if old, _ := app["interactions_endpoint_url"].(string); old != "" && old != endpoint && old != c.platformURL+"/discord/interactions" {
		return printErr("Discord is not connected; nothing was changed", fmt.Errorf("the Discord app %s already sends its commands to %s; create another app for this agent", name, old))
	}
	if err := c.store(ctx, []string{webAgentDiscordKey}, []string{key}); err != nil {
		return printErr("Discord is not connected", err)
	}
	// Discord tests the address when it is set, so the agent must have the key.
	var refused error
	if err := c.waitFor(ctx, func() bool {
		if status, _, err := c.post(ctx, "/discord/interactions", map[string]int{"type": 1}, nil); err != nil || status != http.StatusUnauthorized {
			return false
		}
		_, refused = call(http.MethodPatch, "/applications/@me", map[string]string{"interactions_endpoint_url": endpoint})
		return refused == nil
	}); err != nil {
		return printErr("Discord is not connected", errors.Join(err, refused))
	}
	if _, err := call(http.MethodPost, "/applications/"+url.PathEscape(id)+"/commands", map[string]any{
		"name": "ask", "type": 1, "description": firstRunes("Ask "+c.name+" a question", 100), "integration_types": []int{0}, "contexts": []int{0, 1},
		"options": []map[string]any{{"type": 3, "name": "question", "description": "What you want to know", "required": true, "max_length": 4000}},
	}); err != nil {
		return printErr("Could not add the /ask command; run this again", err)
	}
	install := "https://discord.com/oauth2/authorize?" + url.Values{"client_id": {id}, "scope": {"applications.commands"}}.Encode()
	return c.done(webAgentConnection{Place: "discord", Connected: true, Name: name, SetupURL: install}, func(out io.Writer) {
		PrintOK(out, "%s is ready for Discord", name)
		_, _ = fmt.Fprintf(out, "Add it to your server: %s\nThen ask in any channel: /ask what do you know?\n", install)
	})
}

// mcp turns the address on in agent.json and deploys.
func (c *webAgentConnect) mcp(ctx context.Context) int {
	path := filepath.Join(c.dir, "agent.json")
	changed := false
	if err := editWebAgentConfig(path, func(config map[string]any) bool {
		changed = config["mcp"] != true
		config["mcp"] = true
		return changed
	}); err != nil {
		return printErr("Could not change agent.json", err)
	}
	tools, live := c.mcpTools(ctx)
	if changed || !live {
		if code := deployWebAgent(c.dir, c.slug); code != 0 {
			return code
		}
		if err := c.waitFor(ctx, func() bool {
			tools, live = c.mcpTools(ctx)
			return live
		}); err != nil {
			return printErr("The MCP address does not answer", err)
		}
	}
	endpoint := c.url + "/mcp"
	return c.done(webAgentConnection{Place: "mcp", Connected: true, SetupURL: endpoint, Tools: tools}, func(out io.Writer) {
		PrintOK(out, "Other AI apps can use %s: %s", c.name, endpoint)
		_, _ = fmt.Fprintf(out, "They get these tools: %s\n\n", strings.Join(tools, ", "))
		_, _ = fmt.Fprintf(out, "Claude and ChatGPT: add a custom connector with that address and no sign-in.\nClaude Code: claude mcp add --transport http %s %s\nCursor and others: {\"mcpServers\": {%q: {\"url\": %q}}}\n", c.slug, endpoint, c.slug, endpoint)
		_, _ = fmt.Fprintln(out, "\nAnyone with the address can read everything in knowledge/. It never calls your model.\nTurn it off: set \"mcp\" to false in agent.json and deploy.")
	})
}

// mcpTools asks the running agent what it offers, as an AI app would.
func (c *webAgentConnect) mcpTools(ctx context.Context) (tools []string, live bool) {
	status, answer, err := c.post(ctx, "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, nil)
	result, _ := answer["result"].(map[string]any)
	list, ok := result["tools"].([]any)
	if err != nil || status != http.StatusOK || !ok {
		return nil, false
	}
	for _, item := range list {
		tool, _ := item.(map[string]any)
		name, _ := tool["name"].(string)
		tools = append(tools, name)
	}
	return tools, true
}
